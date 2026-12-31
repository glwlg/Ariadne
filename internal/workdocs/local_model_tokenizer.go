package workdocs

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// -----------------------------------------------------------------------------
// XLM-R SentencePiece Unigram Tokenizer (Compatible with QuantumNous/astrlink-guard)
// -----------------------------------------------------------------------------

type unigramEntry struct {
	id    int32
	score float64
}

type precompiledNormalizer struct {
	trie []uint32
	pool []byte
}

func newPrecompiledNormalizer(b64 string) (*precompiledNormalizer, error) {
	if strings.TrimSpace(b64) == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("decode precompiled_charsmap: %w", err)
	}
	if len(raw) < 4 {
		return nil, errors.New("precompiled_charsmap too short")
	}
	trieSize := int(binary.LittleEndian.Uint32(raw[:4]))
	if trieSize < 0 || trieSize%4 != 0 || 4+trieSize > len(raw) {
		return nil, errors.New("invalid precompiled_charsmap trie size")
	}
	trie := make([]uint32, trieSize/4)
	for i := range trie {
		trie[i] = binary.LittleEndian.Uint32(raw[4+i*4 : 8+i*4])
	}
	pool := append([]byte(nil), raw[4+trieSize:]...)
	return &precompiledNormalizer{trie: trie, pool: pool}, nil
}

// lookupPrefix runs a Darts double-array trie prefix match against s[0:].
func (p *precompiledNormalizer) lookupPrefix(s string) (consumedBytes int, replacement string, ok bool) {
	if p == nil || len(p.trie) == 0 || len(s) == 0 {
		return 0, "", false
	}
	node := uint32(0)
	maxScan := len(s)
	if maxScan > 24 {
		maxScan = 24
	}
	for i := 0; i < maxScan; i++ {
		if int(node) >= len(p.trie) {
			break
		}
		unit := p.trie[node]
		offset := (unit >> 10) << ((unit & (1 << 9)) >> 6)
		b := uint32(s[i])
		nxt := node ^ offset ^ b
		if int(nxt) >= len(p.trie) {
			break
		}
		if (p.trie[nxt] & 0xFF) != b {
			break
		}
		node = nxt
		if ((p.trie[node] >> 8) & 1) != 0 {
			leafOff := (p.trie[node] >> 10) << ((p.trie[node] & (1 << 9)) >> 6)
			leafIdx := node ^ leafOff
			if int(leafIdx) >= len(p.trie) {
				break
			}
			val := int(p.trie[leafIdx] & 0x7FFFFFFF)
			if val >= 0 && val < len(p.pool) {
				end := val
				for end < len(p.pool) && p.pool[end] != 0 {
					end++
				}
				consumedBytes = i + 1
				replacement = string(p.pool[val:end])
				ok = true
			}
		}
	}
	return consumedBytes, replacement, ok
}

type byteSpan struct {
	start int
	end   int
}

// normalize transforms text using SentencePiece's precompiled_charsmap while keeping
// an exact per-byte map back to original UTF-8 byte offsets.
func (p *precompiledNormalizer) normalize(input string) (string, []byteSpan) {
	if p == nil || len(p.trie) == 0 {
		spans := make([]byteSpan, len(input))
		for i := 0; i < len(input); {
			_, sz := utf8.DecodeRuneInString(input[i:])
			if sz <= 0 {
				sz = 1
			}
			for k := 0; k < sz && i+k < len(input); k++ {
				spans[i+k] = byteSpan{start: i, end: i + sz}
			}
			i += sz
		}
		return input, spans
	}

	var out strings.Builder
	out.Grow(len(input))
	spans := make([]byteSpan, 0, len(input))

	for i := 0; i < len(input); {
		if consumed, repl, ok := p.lookupPrefix(input[i:]); ok && consumed > 0 {
			origSpan := byteSpan{start: i, end: i + consumed}
			out.WriteString(repl)
			for k := 0; k < len(repl); k++ {
				spans = append(spans, origSpan)
			}
			i += consumed
			continue
		}
		_, sz := utf8.DecodeRuneInString(input[i:])
		if sz <= 0 {
			sz = 1
		}
		origSpan := byteSpan{start: i, end: i + sz}
		out.WriteString(input[i : i+sz])
		for k := 0; k < sz; k++ {
			spans = append(spans, origSpan)
		}
		i += sz
	}
	return out.String(), spans
}

type unigramTokenizer struct {
	normalizer    *precompiledNormalizer
	vocab         map[string]unigramEntry
	maxPieceBytes int
	minScore      float64
	bosID         int32
	eosID         int32
	padID         int32
	unkID         int32
}

type hfTokenizerJSON struct {
	Normalizer struct {
		Type        string `json:"type"`
		Normalizers []struct {
			Type                string `json:"type"`
			PrecompiledCharsmap string `json:"precompiled_charsmap"`
		} `json:"normalizers"`
		PrecompiledCharsmap string `json:"precompiled_charsmap"`
	} `json:"normalizer"`
	AddedTokens []struct {
		ID      int32  `json:"id"`
		Content string `json:"content"`
		Special bool   `json:"special"`
	} `json:"added_tokens"`
	Model struct {
		Type  string            `json:"type"`
		UnkID int32             `json:"unk_id"`
		Vocab []json.RawMessage `json:"vocab"`
	} `json:"model"`
}

func loadUnigramTokenizerFile(path string) (*unigramTokenizer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseUnigramTokenizerJSON(raw)
}

func parseUnigramTokenizerJSON(raw []byte) (*unigramTokenizer, error) {
	var parsed hfTokenizerJSON
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse tokenizer.json: %w", err)
	}
	if len(parsed.Model.Vocab) == 0 {
		return nil, errors.New("tokenizer.json contains empty vocab")
	}

	b64Map := parsed.Normalizer.PrecompiledCharsmap
	if b64Map == "" {
		for _, n := range parsed.Normalizer.Normalizers {
			if n.PrecompiledCharsmap != "" {
				b64Map = n.PrecompiledCharsmap
				break
			}
		}
	}
	norm, err := newPrecompiledNormalizer(b64Map)
	if err != nil {
		return nil, err
	}

	t := &unigramTokenizer{
		normalizer: norm,
		vocab:      make(map[string]unigramEntry, len(parsed.Model.Vocab)),
		minScore:   0,
		bosID:      0,
		padID:      1,
		eosID:      2,
		unkID:      parsed.Model.UnkID,
	}

	specialSet := make(map[int32]bool)
	for _, at := range parsed.AddedTokens {
		if at.Special {
			specialSet[at.ID] = true
		}
		switch at.Content {
		case "<s>", "[CLS]":
			t.bosID = at.ID
		case "</s>", "[SEP]":
			t.eosID = at.ID
		case "<pad>", "[PAD]":
			t.padID = at.ID
		case "<unk>", "[UNK]":
			t.unkID = at.ID
		}
	}

	for idx, entryRaw := range parsed.Model.Vocab {
		var pair [2]json.RawMessage
		if err := json.Unmarshal(entryRaw, &pair); err != nil {
			continue
		}
		var piece string
		var score float64
		if err := json.Unmarshal(pair[0], &piece); err != nil {
			continue
		}
		if err := json.Unmarshal(pair[1], &score); err != nil {
			continue
		}
		id := int32(idx)
		if specialSet[id] || piece == "" {
			continue
		}
		if score < t.minScore {
			t.minScore = score
		}
		if len(piece) > t.maxPieceBytes {
			t.maxPieceBytes = len(piece)
		}
		if prev, exists := t.vocab[piece]; !exists || score > prev.score {
			t.vocab[piece] = unigramEntry{id: id, score: score}
		}
	}
	if t.maxPieceBytes == 0 {
		t.maxPieceBytes = 18
	}
	if t.minScore == 0 {
		t.minScore = -20.0
	}
	return t, nil
}

type encodedToken struct {
	id        int32
	origStart int
	origEnd   int
}

const metaspace = "▁" // U+2581

// encode converts input UTF-8 text into content tokens (excluding <s> and </s>)
// with exact byte offsets pointing back into the original input string.
func (t *unigramTokenizer) encode(input string) []encodedToken {
	if input == "" || t == nil {
		return nil
	}
	normStr, normSpans := t.normalizer.normalize(input)
	if normStr == "" {
		return nil
	}

	// Pre-tokenizer matching tokenizer.json:
	// 1) Split(Removed, "(?<![0-9\s])\s+|^\s+")
	// 2) Split(Isolated, "\s")
	// 3) Metaspace(replacement="▁", prepend_scheme="always", split=true)
	type prePiece struct {
		text      string
		byteSpans []byteSpan // exact original byte span for each byte in text
	}
	var pieces []prePiece

	n := len(normStr)
	i := 0
	// Skip leading whitespace (^\s+)
	for i < n {
		r, sz := utf8.DecodeRuneInString(normStr[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += sz
	}

	for i < n {
		r, _ := utf8.DecodeRuneInString(normStr[i:])
		if unicode.IsSpace(r) {
			// Check whether the immediately preceding rune in normStr was an ASCII digit [0-9].
			prevIsDigit := i > 0 && normStr[i-1] >= '0' && normStr[i-1] <= '9'
			wsStart := i
			for i < n {
				rr, rsz := utf8.DecodeRuneInString(normStr[i:])
				if !unicode.IsSpace(rr) {
					break
				}
				i += rsz
			}
			if prevIsDigit {
				// Isolated \s -> each whitespace rune becomes standalone "▁"
				for k := wsStart; k < i; {
					_, ksz := utf8.DecodeRuneInString(normStr[k:])
					sp := normSpans[k]
					pieces = append(pieces, prePiece{
						text:      metaspace,
						byteSpans: []byteSpan{sp, sp, sp},
					})
					k += ksz
				}
			}
			continue
		}

		// Collect non-whitespace chunk
		wordStart := i
		for i < n {
			rr, rsz := utf8.DecodeRuneInString(normStr[i:])
			if unicode.IsSpace(rr) {
				break
			}
			i += rsz
		}
		wordEnd := i
		if wordEnd <= wordStart {
			continue
		}

		// Prepend virtual metaspace "▁" (zero-width span anchored at wordStart's original start)
		anchor := normSpans[wordStart].start
		virtSpan := byteSpan{start: anchor, end: anchor}
		word := metaspace + normStr[wordStart:wordEnd]
		sp := make([]byteSpan, 0, len(word))
		sp = append(sp, virtSpan, virtSpan, virtSpan)
		sp = append(sp, normSpans[wordStart:wordEnd]...)
		pieces = append(pieces, prePiece{text: word, byteSpans: sp})
	}

	out := make([]encodedToken, 0, len(pieces)*2)
	for _, pc := range pieces {
		out = append(out, t.viterbiEncodePiece(pc.text, pc.byteSpans)...)
	}
	return out
}

func (t *unigramTokenizer) viterbiEncodePiece(s string, spans []byteSpan) []encodedToken {
	n := len(s)
	if n == 0 {
		return nil
	}
	const negInf = -1e30
	bestScore := make([]float64, n+1)
	bestPrev := make([]int, n+1)
	bestID := make([]int32, n+1)
	for i := 1; i <= n; i++ {
		bestScore[i] = negInf
	}
	unkPenalty := t.minScore - 10.0

	for i := 0; i < n; {
		_, firstSz := utf8.DecodeRuneInString(s[i:])
		if firstSz <= 0 {
			firstSz = 1
		}
		if bestScore[i] <= negInf/2 {
			i += firstSz
			continue
		}
		hasSingle := false
		maxEnd := i + t.maxPieceBytes
		if maxEnd > n {
			maxEnd = n
		}
		for j := i + firstSz; j <= maxEnd; {
			if entry, ok := t.vocab[s[i:j]]; ok {
				if j == i+firstSz {
					hasSingle = true
				}
				cand := bestScore[i] + entry.score
				if cand > bestScore[j] {
					bestScore[j] = cand
					bestPrev[j] = i
					bestID[j] = entry.id
				}
			}
			if j == n {
				break
			}
			_, rsz := utf8.DecodeRuneInString(s[j:])
			if rsz <= 0 {
				rsz = 1
			}
			j += rsz
		}
		if !hasSingle {
			next := i + firstSz
			cand := bestScore[i] + unkPenalty
			if cand > bestScore[next] {
				bestScore[next] = cand
				bestPrev[next] = i
				bestID[next] = t.unkID
			}
		}
		i += firstSz
	}

	// Backtrack token boundaries
	type seg struct {
		start int
		end   int
		id    int32
	}
	var rev []seg
	for pos := n; pos > 0; {
		prev := bestPrev[pos]
		if prev >= pos {
			break
		}
		rev = append(rev, seg{start: prev, end: pos, id: bestID[pos]})
		pos = prev
	}

	out := make([]encodedToken, 0, len(rev))
	for k := len(rev) - 1; k >= 0; k-- {
		sg := rev[k]
		origS, origE := resolveSliceOrigSpan(spans[sg.start:sg.end])
		// SentencePiece merges consecutive <unk> pieces
		if sg.id == t.unkID && len(out) > 0 && out[len(out)-1].id == t.unkID {
			if origE > out[len(out)-1].origEnd {
				out[len(out)-1].origEnd = origE
			}
			continue
		}
		out = append(out, encodedToken{
			id:        sg.id,
			origStart: origS,
			origEnd:   origE,
		})
	}
	return out
}

func resolveSliceOrigSpan(slice []byteSpan) (int, int) {
	if len(slice) == 0 {
		return 0, 0
	}
	start := -1
	end := -1
	for _, sp := range slice {
		if sp.end > sp.start {
			if start < 0 || sp.start < start {
				start = sp.start
			}
			if sp.end > end {
				end = sp.end
			}
		}
	}
	if start < 0 {
		// Pure zero-width virtual prefix (standalone "▁")
		return slice[0].start, slice[0].end
	}
	return start, end
}

type tokenWindow struct {
	inputIDs      []int64
	attentionMask []int64
	tokenTypeIDs  []int64
	tokens        []encodedToken // aligns with positions [1 .. len-2]; index 0 is <s>, last is </s>
	keepStart     int            // inclusive index into tokens[] kept after overlap dedup
	keepEnd       int            // exclusive index into tokens[]
}

// buildWindows slices encoded content tokens into overlapping windows of maxLen
// (default 512, stride 128) with <s> and </s> bookends matching astrlink-model.json.
func (t *unigramTokenizer) buildWindows(tokens []encodedToken, maxLen, stride, maxWindows int) []tokenWindow {
	if len(tokens) == 0 {
		return nil
	}
	if maxLen < 16 {
		maxLen = 512
	}
	if stride <= 0 || stride >= maxLen-2 {
		stride = 128
	}
	contentCap := maxLen - 2 // reserve <s> and </s>
	step := contentCap - stride
	if step < 1 {
		step = contentCap
	}

	var windows []tokenWindow
	for start := 0; start < len(tokens); start += step {
		end := start + contentCap
		if end > len(tokens) {
			end = len(tokens)
		}
		chunk := tokens[start:end]
		seqLen := len(chunk) + 2
		ids := make([]int64, seqLen)
		mask := make([]int64, seqLen)
		ttypes := make([]int64, seqLen)

		ids[0] = int64(t.bosID)
		mask[0] = 1
		for i, tok := range chunk {
			ids[i+1] = int64(tok.id)
			mask[i+1] = 1
		}
		ids[seqLen-1] = int64(t.eosID)
		mask[seqLen-1] = 1

		keepStart := 0
		if start > 0 {
			keepStart = stride / 2
		}
		keepEnd := len(chunk)
		if end < len(tokens) {
			keepEnd = len(chunk) - stride/2
		}
		if keepEnd < keepStart {
			keepStart = 0
			keepEnd = len(chunk)
		}

		windows = append(windows, tokenWindow{
			inputIDs:      ids,
			attentionMask: mask,
			tokenTypeIDs:  ttypes,
			tokens:        chunk,
			keepStart:     keepStart,
			keepEnd:       keepEnd,
		})
		if end >= len(tokens) || (maxWindows > 0 && len(windows) >= maxWindows) {
			break
		}
	}
	return windows
}

// -----------------------------------------------------------------------------
// BIO Label Table & Logit Decoder
// -----------------------------------------------------------------------------

type bioLabel struct {
	prefix string // "O" | "B" | "I"
	entity string // "private_person", "common_secret", etc.
}

type labelTable struct {
	labels []bioLabel
}

func loadLabelTableFile(path string) (*labelTable, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseLabelTableJSON(raw)
}

func parseLabelTableJSON(raw []byte) (*labelTable, error) {
	var doc struct {
		ID2Label map[string]string `json:"id2label"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse labels.json: %w", err)
	}
	if len(doc.ID2Label) == 0 {
		return nil, errors.New("labels.json has empty id2label")
	}
	maxID := -1
	for k := range doc.ID2Label {
		if id, err := strconv.Atoi(k); err == nil && id > maxID {
			maxID = id
		}
	}
	if maxID < 0 || maxID > 512 {
		return nil, errors.New("invalid id2label indices")
	}
	labels := make([]bioLabel, maxID+1)
	for k, v := range doc.ID2Label {
		id, err := strconv.Atoi(k)
		if err != nil || id < 0 || id > maxID {
			continue
		}
		if strings.HasPrefix(v, "B-") {
			labels[id] = bioLabel{prefix: "B", entity: strings.TrimPrefix(v, "B-")}
		} else if strings.HasPrefix(v, "I-") {
			labels[id] = bioLabel{prefix: "I", entity: strings.TrimPrefix(v, "I-")}
		} else {
			labels[id] = bioLabel{prefix: "O"}
		}
	}
	return &labelTable{labels: labels}, nil
}

// LocalModelSpan represents one detected entity span in the original UTF-8 text.
type LocalModelSpan struct {
	Start        int               `json:"start"`
	End          int               `json:"end"`
	Text         string            `json:"text"`
	Label        string            `json:"label"`
	LabelCN      string            `json:"labelCn"`
	Category     RedactionCategory `json:"category"`
	Rehydratable bool              `json:"rehydratable"`
	Score        float64           `json:"score"`
}

// MapAstrLinkLabel maps AstrLink Guard's 10 entity labels onto Fancun's categories,
// Chinese display names, and rehydration safety defaults.
func MapAstrLinkLabel(label string) (cat RedactionCategory, labelCN string, rehydratable bool) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "private_person":
		return CatPerson, "人名", true
	case "common_secret":
		return CatSecret, "口令/密钥", false
	case "payment_card":
		return CatSecret, "银行卡号", false
	case "account":
		return CatTerm, "账号/工号", true
	case "private_address":
		return CatTerm, "物理地址", true
	case "private_date":
		return CatTerm, "敏感日期", true
	case "phone":
		return CatPhone, "手机号", true
	case "email":
		return CatEmail, "邮箱", true
	case "ip_address":
		return CatIP, "IP 地址", true
	case "url":
		return CatHost, "敏感链接", true
	default:
		return CatTerm, label, true
	}
}

func softmaxArgmax(row []float32) (bestIdx int, bestProb float64) {
	if len(row) == 0 {
		return 0, 0
	}
	maxV := float64(row[0])
	bestIdx = 0
	for i := 1; i < len(row); i++ {
		v := float64(row[i])
		if v > maxV {
			maxV = v
			bestIdx = i
		}
	}
	sum := 0.0
	for _, x := range row {
		sum += math.Exp(float64(x) - maxV)
	}
	if sum <= 0 {
		return bestIdx, 0
	}
	return bestIdx, 1.0 / sum
}

// decodeWindowBIO decodes [seqLen, numLabels] float32 logits for one window into
// raw entity spans aligned to the original UTF-8 text.
func decodeWindowBIO(
	input string,
	win tokenWindow,
	logits []float32,
	numLabels int,
	table *labelTable,
	threshold float64,
) []LocalModelSpan {
	if table == nil || numLabels <= 0 || len(win.tokens) == 0 {
		return nil
	}
	seqLen := len(win.tokens) + 2
	if len(logits) < seqLen*numLabels {
		return nil
	}

	var spans []LocalModelSpan
	curEntity := ""
	curStart := -1
	curEnd := -1
	curScoreSum := 0.0
	curTokCount := 0
	curHasKeep := false

	flush := func() {
		if curEntity == "" || curTokCount == 0 || !curHasKeep || curStart < 0 || curEnd <= curStart || curEnd > len(input) {
			curEntity = ""
			curStart, curEnd = -1, -1
			curScoreSum = 0
			curTokCount = 0
			curHasKeep = false
			return
		}
		avgScore := curScoreSum / float64(curTokCount)
		if avgScore >= threshold {
			if sp, ok := finalizeLocalModelSpan(input, curStart, curEnd, curEntity, avgScore); ok {
				spans = append(spans, sp)
			}
		}
		curEntity = ""
		curStart, curEnd = -1, -1
		curScoreSum = 0
		curTokCount = 0
		curHasKeep = false
	}

	for ti, tok := range win.tokens {
		pos := ti + 1 // skip <s> at index 0
		row := logits[pos*numLabels : (pos+1)*numLabels]
		labelID, prob := softmaxArgmax(row)
		if labelID < 0 || labelID >= len(table.labels) {
			flush()
			continue
		}
		lbl := table.labels[labelID]
		inKeep := ti >= win.keepStart && ti < win.keepEnd

		if lbl.prefix == "O" || lbl.entity == "" {
			flush()
			continue
		}

		if lbl.prefix == "B" || (lbl.prefix == "I" && curEntity != lbl.entity) {
			flush()
			curEntity = lbl.entity
			curStart = tok.origStart
			curEnd = tok.origEnd
			curScoreSum = prob
			curTokCount = 1
			curHasKeep = inKeep
			continue
		}

		// Continuation I-X for current entity
		if curStart < 0 || (tok.origStart < curStart && tok.origEnd > tok.origStart) {
			curStart = tok.origStart
		}
		if tok.origEnd > curEnd {
			curEnd = tok.origEnd
		}
		curScoreSum += prob
		curTokCount++
		if inKeep {
			curHasKeep = true
		}
	}
	flush()
	return spans
}

var (
	reModelDate      = regexp.MustCompile(`(?:19|20)\d{2}[-/.年]\s*\d{1,2}(?:[-/.月]\s*\d{1,2}日?)?`)
	reModelURL       = regexp.MustCompile(`(?i)^(?:https?://|ftp://|[a-z0-9][a-z0-9\-]*(?:\.[a-z0-9\-]+)+(?:/[^\s]*)?)$`)
	reModelHexSecret = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
)

// Common Chinese enterprise/IT/report words that NER models occasionally mis-tag as person names.
var nonPersonChineseWords = map[string]bool{
	"智慧": true, "数字": true, "智能": true, "信息": true, "科技": true, "数据": true,
	"平台": true, "系统": true, "中心": true, "集团": true, "公司": true, "管理": true,
	"服务": true, "运营": true, "业务": true, "安全": true, "技术": true, "网络": true,
	"架构": true, "方案": true, "报告": true, "应用": true, "接口": true, "模型": true,
	"集群": true, "节点": true, "容器": true, "任务": true, "项目": true, "产品": true,
	"客户": true, "用户": true, "部门": true, "团队": true, "人员": true, "财务": true,
	"人事": true, "行政": true, "研发": true, "测试": true, "运维": true, "开发": true,
	"设计": true, "建设": true, "治理": true, "分析": true, "统计": true, "监控": true,
	"告警": true, "备份": true, "恢复": true, "权限": true, "账号": true, "密码": true,
	"密钥": true, "文档": true, "文件": true, "目录": true, "表格": true, "汇总": true,
	"明细": true, "总计": true, "合计": true, "小计": true, "备注": true, "说明": true,
	"概述": true, "总结": true, "计划": true, "进度": true, "验收": true, "自查": true,
	"自检": true, "合规": true, "等保": true, "密评": true, "信创": true, "国产": true,
	"开源": true, "企业": true, "机构": true, "单位": true, "政府": true, "银行": true,
	"证券": true, "期货": true, "信托": true, "人寿": true, "担保": true, "物资": true,
	"物业": true, "资产": true, "人才": true, "健康": true, "纺织": true, "环能": true,
	"创投": true, "主机": true, "存储": true, "计算": true, "云端": true, "本地": true,
	"内网": true, "外网": true, "公网": true, "专线": true, "网关": true, "代理": true,
	"镜像": true, "仓库": true, "日志": true, "审计": true, "脱敏": true, "加密": true,
	"还原": true, "覆盖": true, "快照": true, "回滚": true, "同步": true, "实时": true,
	"离线": true, "批量": true, "定时": true, "调度": true, "共用": true, "租户": true,
	"自建": true, "统建": true, "核心": true, "承保": true, "理赔": true, "保全": true,
	"回访": true, "投诉": true, "基础": true, "控股": true, "中台": true, "条线": true,
	"领导": true, "主任": true, "经理": true, "专家": true, "电子": true, "软件": true,
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func passesLuhn(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		c := digits[i]
		if c < '0' || c > '9' {
			return false
		}
		n := int(c - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// isPlausibleModelEntity enforces strict per-label structural sanity checks to prevent
// false positives like "35", "20", "RocketMQ", "Kyverno", or "智慧".
func isPlausibleModelEntity(input string, start, end int, label, val string) bool {
	runes := []rune(val)
	if len(runes) < 2 {
		return false
	}

	// Never slice an ASCII token out of the middle of a larger ASCII word or number (e.g. "20" inside "202" or "4.20").
	if isASCIIAlphaNum(val[0]) && start > 0 && isASCIIAlphaNum(input[start-1]) {
		return false
	}
	if isASCIIAlphaNum(val[len(val)-1]) && end < len(input) && isASCIIAlphaNum(input[end]) {
		return false
	}

	switch label {
	case "common_secret":
		// Real passwords/keys never contain Chinese characters or whitespace, and aren't tiny numbers or plain tech names.
		if len(val) < 6 {
			return false
		}
		for _, r := range runes {
			if unicode.IsSpace(r) || unicode.Is(unicode.Han, r) {
				return false
			}
		}
		for _, re := range reSecretPatterns {
			if re.MatchString(val) {
				return true
			}
		}
		if reModelHexSecret.MatchString(val) {
			return true
		}
		var hasUpper, hasLower, hasDigit, hasSym bool
		for _, r := range runes {
			switch {
			case r >= 'A' && r <= 'Z':
				hasUpper = true
			case r >= 'a' && r <= 'z':
				hasLower = true
			case r >= '0' && r <= '9':
				hasDigit = true
			default:
				hasSym = true
			}
		}
		// Reject pure numbers < 12 digits (like "35", "10086") and pure ASCII letters (like "RocketMQ", "Kyverno").
		if !hasDigit && !hasSym {
			return false
		}
		if isAllDigits(val) && len(val) < 12 {
			return false
		}
		classes := 0
		for _, ok := range []bool{hasUpper, hasLower, hasDigit, hasSym} {
			if ok {
				classes++
			}
		}
		return (len(val) >= 8 && classes >= 2) || (len(val) >= 6 && hasSym && (hasDigit || hasUpper || hasLower))

	case "payment_card":
		var digits strings.Builder
		for _, r := range runes {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			} else if r != ' ' && r != '-' {
				return false
			}
		}
		return passesLuhn(digits.String())

	case "phone":
		digits := 0
		for _, r := range runes {
			if r >= '0' && r <= '9' {
				digits++
			} else if !strings.ContainsRune("+-() ", r) {
				return false
			}
		}
		return digits >= 7 && digits <= 15

	case "email":
		return reEmail.MatchString(val)

	case "ip_address":
		if val == "0.0.0.0" || val == "127.0.0.1" {
			return false
		}
		return reIPv4.MatchString(val) || (strings.Count(val, ":") >= 2 && len(val) >= 6)

	case "private_date":
		// Reject bare numbers like "20" or "35"; require an explicit calendar date with 4-digit year.
		return reModelDate.MatchString(val)

	case "account":
		// Reject tiny numbers ("20", "35"), Chinese prose, and plain tech identifiers ("Kyverno", "qiankun", "RocketMQ").
		if len(val) < 5 {
			return false
		}
		for _, r := range runes {
			if unicode.IsSpace(r) || unicode.Is(unicode.Han, r) {
				return false
			}
		}
		hasDigit := false
		hasSep := false
		for _, r := range runes {
			if r >= '0' && r <= '9' {
				hasDigit = true
			} else if r == '_' || r == '-' || r == '.' || r == '@' {
				hasSep = true
			}
		}
		// Require either digits or identifier separator (`emp_01`, `wxid_abc`, `u.1023`), avoiding pure alphabetic names like Kyverno/qiankun.
		if isAllDigits(val) {
			return len(val) >= 6
		}
		return hasDigit || hasSep

	case "private_address":
		hasHan := false
		for _, r := range runes {
			if unicode.Is(unicode.Han, r) {
				hasHan = true
				break
			}
		}
		if hasHan {
			if len(runes) < 5 {
				return false
			}
			for _, kw := range []string{"省", "市", "区", "县", "镇", "乡", "村", "路", "街", "道", "巷", "号", "大厦", "广场", "园区", "工业园", "栋", "楼", "室"} {
				if strings.Contains(val, kw) {
					return true
				}
			}
			return false
		}
		return len(val) >= 10 && strings.Contains(val, " ")

	case "private_person":
		if nonPersonChineseWords[val] {
			return false
		}
		hasHan := false
		hasLatin := false
		for _, r := range runes {
			if unicode.Is(unicode.Han, r) {
				hasHan = true
			} else if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				hasLatin = true
			} else if r >= '0' && r <= '9' {
				return false
			}
		}
		if hasHan {
			if len(runes) < 2 || len(runes) > 4 || hasLatin {
				return false
			}
			for _, r := range runes {
				if !unicode.Is(unicode.Han, r) && r != '·' {
					return false
				}
			}
			return true
		}
		// English full name should contain space ("John Doe") to avoid tagging single tech terms.
		return hasLatin && strings.Contains(val, " ") && len(runes) >= 5

	case "url":
		low := strings.ToLower(val)
		if !reModelURL.MatchString(low) {
			return false
		}
		if strings.Contains(low, "schemas.openxmlformats.org") ||
			strings.Contains(low, "schemas.microsoft.com") ||
			strings.Contains(low, "www.w3.org/") ||
			strings.Contains(low, "purl.org/") ||
			strings.Contains(low, "example.com") {
			return false
		}
		return true
	}
	return true
}

func isCredBoundaryStop(r rune, isLeft bool) bool {
	if unicode.IsSpace(r) || unicode.Is(unicode.Han, r) {
		return true
	}
	if strings.ContainsRune(`"'`+"`"+`‘’“”|，。；：、！？（）【】《》`, r) {
		return true
	}
	if isLeft && (r == '=' || r == ':') {
		return true
	}
	return false
}

// expandCredentialTokenSpan widens a partial subword NER span (e.g. `qweasdf@` inside
// `qweasdf@23412` or `1as#68asfga` inside `1as#68asfga!`) to the full contiguous
// non-whitespace credential token so trailing digits or symbols never leak outside.
func expandCredentialTokenSpan(input string, start, end int) (int, int) {
	if start < 0 || end <= start || end > len(input) {
		return start, end
	}
	// Expand left
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(input[:start])
		if sz <= 0 || isCredBoundaryStop(r, true) {
			break
		}
		// Stop before `/` when preceded by a clean username/path segment (`admin/pass` or URL)
		if r == '/' {
			break
		}
		start -= sz
	}
	// Expand right
	for end < len(input) {
		r, sz := utf8.DecodeRuneInString(input[end:])
		if sz <= 0 || isCredBoundaryStop(r, false) {
			break
		}
		// Don't swallow an adjacent placeholder token
		if r == '⟪' || r == '⟫' {
			break
		}
		end += sz
	}
	// Strip symmetric outer quotes/parens/brackets ONLY if both sides match (e.g. `(Abc!123)`)
	for end-start >= 2 {
		a, b := input[start], input[end-1]
		if (a == '(' && b == ')') || (a == '[' && b == ']') || (a == '{' && b == '}') ||
			(a == '<' && b == '>') || (a == '"' && b == '"') || (a == '\'' && b == '\'') {
			// For passwords whose interior uses brackets/parens too, only strip if inner is still balanced
			inner := input[start+1 : end-1]
			if !strings.ContainsRune(inner, rune(a)) && !strings.ContainsRune(inner, rune(b)) {
				start++
				end--
				continue
			}
		}
		break
	}
	return start, end
}

func finalizeLocalModelSpan(input string, start, end int, label string, score float64) (LocalModelSpan, bool) {
	if start < 0 || end <= start || end > len(input) {
		return LocalModelSpan{}, false
	}

	isCredLabel := label == "common_secret" || label == "account"
	if isCredLabel {
		// Expand subword credential spans to full contiguous token boundaries first;
		// NEVER strip ASCII password symbols like `!`, `?`, `<>`, `[]`, `()`, `{}`, `~`, `^`!
		start, end = expandCredentialTokenSpan(input, start, end)
	} else {
		// Trim outer whitespace and dangling wrapper punctuation for prose entities (names/addresses/dates).
		raw := input[start:end]
		trimLeft := 0
		for trimLeft < len(raw) {
			r, sz := utf8.DecodeRuneInString(raw[trimLeft:])
			if unicode.IsSpace(r) || strings.ContainsRune(`"'‘’“”()（）[]【】{}<>《》,，;；:：、。！？`, r) {
				trimLeft += sz
				continue
			}
			break
		}
		trimRight := len(raw)
		for trimRight > trimLeft {
			r, sz := utf8.DecodeLastRuneInString(raw[:trimRight])
			if unicode.IsSpace(r) || strings.ContainsRune(`"'‘’“”()（）[]【】{}<>《》,，;；:：、。！？`, r) {
				trimRight -= sz
				continue
			}
			break
		}
		start += trimLeft
		end = start + (trimRight - trimLeft)
	}
	if end <= start {
		return LocalModelSpan{}, false
	}
	val := input[start:end]
	if strings.Contains(val, "⟪") || strings.Contains(val, "⟫") {
		return LocalModelSpan{}, false
	}
	// If NER tagged a password-like token as `account` (e.g. `qweasdf@23412`), promote it to `common_secret`
	// so it receives non-rehydratable `⟪SECRET_*⟫` protection instead of `⟪TERM_*⟫`.
	if label == "account" && !reEmail.MatchString(val) && looksLikeStandaloneComplexPassword(val) {
		label = "common_secret"
	}
	if !isPlausibleModelEntity(input, start, end, label, val) {
		return LocalModelSpan{}, false
	}
	cat, labelCN, rehyd := MapAstrLinkLabel(label)
	return LocalModelSpan{
		Start:        start,
		End:          end,
		Text:         val,
		Label:        label,
		LabelCN:      labelCN,
		Category:     cat,
		Rehydratable: rehyd,
		Score:        score,
	}, true
}

// mergeOverlappingModelSpans resolves spans across overlapping sliding windows,
// preferring higher-confidence and longer spans.
func mergeOverlappingModelSpans(spans []LocalModelSpan) []LocalModelSpan {
	if len(spans) <= 1 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Score != spans[j].Score {
			return spans[i].Score > spans[j].Score
		}
		li, lj := spans[i].End-spans[i].Start, spans[j].End-spans[j].Start
		if li != lj {
			return li > lj
		}
		return spans[i].Start < spans[j].Start
	})
	var kept []LocalModelSpan
	for _, cand := range spans {
		over := false
		for _, k := range kept {
			if cand.Start < k.End && k.Start < cand.End {
				over = true
				break
			}
		}
		if !over {
			kept = append(kept, cand)
		}
	}
	sort.Slice(kept, func(i, j int) bool {
		return kept[i].Start < kept[j].Start
	})
	return kept
}
