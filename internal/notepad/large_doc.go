package notepad

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

const (
	// LargeFileThresholdBytes switches files above 2 MB onto the zero-copy mmap engine.
	LargeFileThresholdBytes int64 = 2 * 1024 * 1024

	// lineIndexStride stores 1 uint64 byte offset every 64 lines (~375 KB for 3 million lines).
	lineIndexStride = 64

	// initialSyncIndexBytes indexes the first 4 MB synchronously (< 1 ms) so the window opens immediately.
	initialSyncIndexBytes = 4 * 1024 * 1024

	// bgIndexChunkBytes scans the remainder in 16 MB chunks on a background goroutine.
	bgIndexChunkBytes = 16 * 1024 * 1024

	// maxLineDisplayBytes guards against single-line minified 50 MB blobs freezing layout.
	maxLineDisplayBytes = 16 * 1024

	// maxLargeSearchMatches caps match storage to keep memory tiny even on repetitive patterns.
	maxLargeSearchMatches = 10000
)

type LargeSearchMatch struct {
	Line       int // 0-based line index
	ByteOffset int64
	StartRune  int // rune start within decoded line
	EndRune    int // rune end within decoded line
}

// LargeDoc provides zero-copy mmap access, sparse O(1) line indexing, fast chunked
// search, on-the-fly encoding decoding, and streaming line edits for 10MB-500MB+ files.
type LargeDoc struct {
	mu           sync.RWMutex
	path         string
	mf           *mappedFile
	size         int64
	bomLen       int
	encoding     Encoding
	eol          EOL
	utf16        bool
	utf16BE      bool
	checkpoints  []int64 // byte offset of line 0, 64, 128, ...
	indexedLines int     // number of indexed lines so far (>= 1)
	indexedBytes int64
	indexingDone bool
	closed       bool

	// Per-line sparse edits overlay (0-based line -> replacement LF-free text)
	edits map[int]string

	cancelBg context.CancelFunc
	bgDone   chan struct{}
	onUpdate func()

	lineCountAtomic atomic.Int64
	indexDoneAtomic atomic.Bool
}

// OpenLargeDoc maps path read-only, sniffs encoding/EOL from the first 64 KB,
// indexes the initial window synchronously (< 1 ms), and finishes indexing in background.
func OpenLargeDoc(path string, onUpdate func()) (*LargeDoc, error) {
	mf, err := openMappedFile(path)
	if err != nil {
		return nil, err
	}
	raw := mf.Bytes()
	enc, eol, bomLen := sniffEncodingAndEOL(raw)

	doc := &LargeDoc{
		path:     path,
		mf:       mf,
		size:     int64(len(raw)),
		bomLen:   bomLen,
		encoding: enc,
		eol:      eol,
		utf16:    enc == EncodingUTF16LE || enc == EncodingUTF16BE,
		utf16BE:  enc == EncodingUTF16BE,
		edits:    make(map[int]string),
		onUpdate: onUpdate,
	}
	doc.startIndexingLocked()
	return doc, nil
}

func sniffEncodingAndEOL(raw []byte) (Encoding, EOL, int) {
	if len(raw) == 0 {
		return EncodingUTF8, EOLCRLF, 0
	}
	sampleLen := len(raw)
	if sampleLen > 64*1024 {
		sampleLen = 64 * 1024
	}
	sample := raw[:sampleLen]

	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		return EncodingUTF8BOM, detectEOLBytes(sample[3:]), 3
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return EncodingUTF16LE, detectEOLUTF16(sample[2:], false), 2
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		return EncodingUTF16BE, detectEOLUTF16(sample[2:], true), 2
	}

	// Trim potential truncated trailing UTF-8 sequence at the 64 KB sample boundary.
	checkSample := sample
	if sampleLen < len(raw) {
		for trim := 0; trim < 4 && len(checkSample) > 0; trim++ {
			if utf8.Valid(checkSample) {
				break
			}
			checkSample = checkSample[:len(checkSample)-1]
		}
	}
	if utf8.Valid(checkSample) {
		return EncodingUTF8, detectEOLBytes(sample), 0
	}
	return EncodingGBK, detectEOLBytes(sample), 0
}

func detectEOLBytes(b []byte) EOL {
	idx := bytes.IndexByte(b, '\n')
	if idx < 0 {
		return EOLCRLF
	}
	if idx > 0 && b[idx-1] == '\r' {
		return EOLCRLF
	}
	return EOLLF
}

func detectEOLUTF16(b []byte, bigEndian bool) EOL {
	for i := 0; i+1 < len(b); i += 2 {
		var code uint16
		if bigEndian {
			code = uint16(b[i])<<8 | uint16(b[i+1])
		} else {
			code = uint16(b[i+1])<<8 | uint16(b[i])
		}
		if code == '\n' {
			if i >= 2 {
				var prev uint16
				if bigEndian {
					prev = uint16(b[i-2])<<8 | uint16(b[i-1])
				} else {
					prev = uint16(b[i-1])<<8 | uint16(b[i-2])
				}
				if prev == '\r' {
					return EOLCRLF
				}
			}
			return EOLLF
		}
	}
	return EOLCRLF
}

func (d *LargeDoc) startIndexingLocked() {
	if d.cancelBg != nil {
		d.cancelBg()
		done := d.bgDone
		d.mu.Unlock()
		if done != nil {
			<-done
		}
		d.mu.Lock()
	}

	startOff := int64(d.bomLen)
	if startOff > d.size {
		startOff = d.size
	}
	d.checkpoints = []int64{startOff}
	d.indexedLines = 1
	d.indexedBytes = startOff
	d.indexingDone = false
	d.indexDoneAtomic.Store(false)

	if d.mf == nil || len(d.mf.Bytes()) == 0 {
		d.indexingDone = true
		d.lineCountAtomic.Store(1)
		d.indexDoneAtomic.Store(true)
		return
	}

	raw := d.mf.Bytes()
	syncEnd := startOff + initialSyncIndexBytes
	if syncEnd > int64(len(raw)) {
		syncEnd = int64(len(raw))
	}
	d.indexRangeLocked(raw, startOff, syncEnd)
	d.lineCountAtomic.Store(int64(d.indexedLines))

	if d.indexedBytes >= int64(len(raw)) {
		d.indexingDone = true
		d.indexDoneAtomic.Store(true)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	d.cancelBg = cancel
	d.bgDone = done

	go d.runBackgroundIndex(ctx, done)
}

func (d *LargeDoc) runBackgroundIndex(ctx context.Context, done chan struct{}) {
	defer close(done)
	for {
		if ctx.Err() != nil {
			return
		}
		d.mu.RLock()
		if d.closed || d.mf == nil {
			d.mu.RUnlock()
			return
		}
		raw := d.mf.Bytes()
		pos := d.indexedBytes
		utf16 := d.utf16
		utf16BE := d.utf16BE
		curLines := d.indexedLines
		d.mu.RUnlock()

		if pos >= int64(len(raw)) {
			d.mu.Lock()
			d.indexingDone = true
			d.indexDoneAtomic.Store(true)
			cb := d.onUpdate
			d.mu.Unlock()
			if cb != nil {
				cb()
			}
			return
		}

		end := pos + bgIndexChunkBytes
		if end > int64(len(raw)) {
			end = int64(len(raw))
		}
		if utf16 && (end-pos)%2 != 0 && end < int64(len(raw)) {
			end++
		}

		// Scan outside the lock so UI scrolling stays 100% unblocked!
		var newCheckpoints []int64
		addedLines := 0
		if utf16 {
			newCheckpoints, addedLines = scanCheckpointsUTF16(raw, pos, end, curLines, utf16BE)
		} else {
			newCheckpoints, addedLines = scanCheckpointsByte(raw, pos, end, curLines)
		}

		if ctx.Err() != nil {
			return
		}

		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return
		}
		d.checkpoints = append(d.checkpoints, newCheckpoints...)
		d.indexedLines += addedLines
		d.indexedBytes = end
		d.lineCountAtomic.Store(int64(d.indexedLines))
		if d.indexedBytes >= int64(len(raw)) {
			d.indexingDone = true
			d.indexDoneAtomic.Store(true)
		}
		cb := d.onUpdate
		d.mu.Unlock()

		if cb != nil {
			cb()
		}
	}
}

func (d *LargeDoc) indexRangeLocked(raw []byte, start, end int64) {
	if d.utf16 && (end-start)%2 != 0 && end < int64(len(raw)) {
		end++
	}
	var cps []int64
	var added int
	if d.utf16 {
		cps, added = scanCheckpointsUTF16(raw, start, end, d.indexedLines, d.utf16BE)
	} else {
		cps, added = scanCheckpointsByte(raw, start, end, d.indexedLines)
	}
	d.checkpoints = append(d.checkpoints, cps...)
	d.indexedLines += added
	d.indexedBytes = end
}

// scanCheckpointsByte uses stdlib AVX2 bytes.IndexByte to index newlines at memory bandwidth speed.
func scanCheckpointsByte(raw []byte, start, end int64, currentLineCount int) ([]int64, int) {
	var cps []int64
	lineIdx := currentLineCount - 1 // 0-based index of the current open line
	added := 0
	pos := start
	for pos < end {
		idx := bytes.IndexByte(raw[pos:end], '\n')
		if idx < 0 {
			break
		}
		nextLineStart := pos + int64(idx) + 1
		lineIdx++
		added++
		if lineIdx%lineIndexStride == 0 {
			cps = append(cps, nextLineStart)
		}
		pos = nextLineStart
	}
	return cps, added
}

func scanCheckpointsUTF16(raw []byte, start, end int64, currentLineCount int, bigEndian bool) ([]int64, int) {
	var cps []int64
	lineIdx := currentLineCount - 1
	added := 0
	for pos := start; pos+1 < end; pos += 2 {
		var code uint16
		if bigEndian {
			code = uint16(raw[pos])<<8 | uint16(raw[pos+1])
		} else {
			code = uint16(raw[pos+1])<<8 | uint16(raw[pos])
		}
		if code == '\n' {
			nextLineStart := pos + 2
			lineIdx++
			added++
			if lineIdx%lineIndexStride == 0 {
				cps = append(cps, nextLineStart)
			}
		}
	}
	return cps, added
}

// WaitIndex blocks until background line indexing completes (useful for tests & exact save/search).
func (d *LargeDoc) WaitIndex() {
	d.mu.RLock()
	done := d.bgDone
	d.mu.RUnlock()
	if done != nil {
		<-done
	}
}

func (d *LargeDoc) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	cancel := d.cancelBg
	done := d.bgDone
	d.cancelBg = nil
	d.bgDone = nil
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	d.mu.Lock()
	mf := d.mf
	d.mf = nil
	d.mu.Unlock()
	if mf != nil {
		return mf.Close()
	}
	return nil
}

func (d *LargeDoc) Path() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.path
}

func (d *LargeDoc) SizeBytes() int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.size
}

// SampleHead decodes up to maxBytes from the beginning of the mapped file for content-based language detection.
func (d *LargeDoc) SampleHead(maxBytes int) string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.mf == nil {
		return ""
	}
	raw := d.mf.Bytes()
	start := d.bomLen
	if start >= len(raw) {
		return ""
	}
	end := start + maxBytes
	if end > len(raw) {
		end = len(raw)
	}
	if d.utf16 && (end-start)%2 != 0 && end > start {
		end--
	}
	return NormalizeNewlinesToLF(d.decodeLineSliceLocked(raw[start:end]))
}

func (d *LargeDoc) LineCount() int {
	n := int(d.lineCountAtomic.Load())
	if n < 1 {
		return 1
	}
	return n
}

func (d *LargeDoc) IndexingDone() bool {
	return d.indexDoneAtomic.Load()
}

func (d *LargeDoc) Encoding() Encoding {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.encoding
}

func (d *LargeDoc) EOL() EOL {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.eol
}

func (d *LargeDoc) SetEOL(eol EOL) {
	d.mu.Lock()
	d.eol = NormalizeEOL(eol)
	d.mu.Unlock()
}

func (d *LargeDoc) Dirty() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.edits) > 0
}

func (d *LargeDoc) EditedLineCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.edits)
}

// SetEncoding switches the active encoding. Switching between UTF-8 / UTF-8-BOM / GBK
// is instant (0 ms); switching into/out of UTF-16 re-indexes line boundaries cleanly.
func (d *LargeDoc) SetEncoding(enc Encoding) {
	enc = NormalizeEncoding(enc)
	d.mu.Lock()
	defer d.mu.Unlock()
	prevUTF16 := d.utf16
	prevBE := d.utf16BE
	d.encoding = enc
	d.utf16 = enc == EncodingUTF16LE || enc == EncodingUTF16BE
	d.utf16BE = enc == EncodingUTF16BE
	if d.utf16 != prevUTF16 || (d.utf16 && d.utf16BE != prevBE) {
		d.startIndexingLocked()
	}
}

// SetLineEdit records a sparse in-memory edit for a 0-based line index.
func (d *LargeDoc) SetLineEdit(lineIdx int, text string) {
	text = strings.ReplaceAll(NormalizeNewlinesToLF(text), "\n", " ")
	d.mu.Lock()
	if d.edits == nil {
		d.edits = make(map[int]string)
	}
	d.edits[lineIdx] = text
	d.mu.Unlock()
}

// LineText returns the decoded text of 0-based lineIdx in O(1) time (max 63 newline hops).
// Very long single lines are safely clipped for display when displayCap is true.
func (d *LargeDoc) LineText(lineIdx int, displayCap bool) (string, bool) {
	if lineIdx < 0 {
		return "", false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()

	if edited, ok := d.edits[lineIdx]; ok {
		if displayCap && len(edited) > maxLineDisplayBytes {
			return clipUTF8(edited, maxLineDisplayBytes) + " …", true
		}
		return edited, false
	}

	if d.closed || d.mf == nil || lineIdx >= d.indexedLines {
		return "", false
	}
	raw := d.mf.Bytes()
	start, end, ok := d.lineByteRangeLocked(raw, lineIdx)
	if !ok {
		return "", false
	}

	truncated := false
	slice := raw[start:end]
	if displayCap && len(slice) > maxLineDisplayBytes {
		slice = slice[:maxLineDisplayBytes]
		truncated = true
	}

	decoded := d.decodeLineSliceLocked(slice)
	if truncated {
		return decoded + " …", true
	}
	return decoded, false
}

func (d *LargeDoc) lineByteRangeLocked(raw []byte, lineIdx int) (int64, int64, bool) {
	cpIdx := lineIdx / lineIndexStride
	if cpIdx < 0 || cpIdx >= len(d.checkpoints) {
		return 0, 0, false
	}
	pos := d.checkpoints[cpIdx]
	rem := lineIdx % lineIndexStride
	n := int64(len(raw))

	if d.utf16 {
		for rem > 0 && pos+1 < n {
			next := findUTF16Newline(raw, pos, n, d.utf16BE)
			if next < 0 {
				return 0, 0, false
			}
			pos = next + 2
			rem--
		}
		end := findUTF16Newline(raw, pos, n, d.utf16BE)
		if end < 0 {
			end = n
		}
		// Strip trailing UTF-16 '\r'
		if end-pos >= 2 {
			var prev uint16
			if d.utf16BE {
				prev = uint16(raw[end-2])<<8 | uint16(raw[end-1])
			} else {
				prev = uint16(raw[end-1])<<8 | uint16(raw[end-2])
			}
			if prev == '\r' {
				end -= 2
			}
		}
		return pos, end, true
	}

	for rem > 0 && pos < n {
		idx := bytes.IndexByte(raw[pos:n], '\n')
		if idx < 0 {
			return 0, 0, false
		}
		pos += int64(idx) + 1
		rem--
	}
	end := n
	if idx := bytes.IndexByte(raw[pos:n], '\n'); idx >= 0 {
		end = pos + int64(idx)
	}
	if end > pos && raw[end-1] == '\r' {
		end--
	}
	return pos, end, true
}

func findUTF16Newline(raw []byte, start, end int64, bigEndian bool) int64 {
	for pos := start; pos+1 < end; pos += 2 {
		var code uint16
		if bigEndian {
			code = uint16(raw[pos])<<8 | uint16(raw[pos+1])
		} else {
			code = uint16(raw[pos+1])<<8 | uint16(raw[pos])
		}
		if code == '\n' {
			return pos
		}
	}
	return -1
}

func (d *LargeDoc) decodeLineSliceLocked(slice []byte) string {
	if len(slice) == 0 {
		return ""
	}
	switch d.encoding {
	case EncodingUTF8, EncodingUTF8BOM:
		return string(slice)
	default:
		decoded, err := DecodeWithEncoding(slice, d.encoding)
		if err != nil {
			return string(slice)
		}
		return decoded
	}
}

func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

// LineByteOffset returns the 0-based byte offset of lineIdx for status bar Pos display.
func (d *LargeDoc) LineByteOffset(lineIdx int) int64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed || d.mf == nil || lineIdx < 0 || lineIdx >= d.indexedLines {
		return 0
	}
	start, _, ok := d.lineByteRangeLocked(d.mf.Bytes(), lineIdx)
	if !ok {
		return 0
	}
	return start
}

// Search streams directly over the zero-copy mmap buffer using AVX2 bytes.Index (no string copy).
// Respects ctx cancellation so typing in the Find box cancels stale searches instantly.
func (d *LargeDoc) Search(ctx context.Context, query string, caseSensitive bool) ([]LargeSearchMatch, bool) {
	if query == "" {
		return nil, false
	}
	d.mu.RLock()
	if d.closed || d.mf == nil {
		d.mu.RUnlock()
		return nil, false
	}
	raw := d.mf.Bytes()
	enc := d.encoding
	utf16 := d.utf16
	utf16BE := d.utf16BE
	bomLen := int64(d.bomLen)
	d.mu.RUnlock()

	if utf16 {
		return d.searchUTF16(ctx, raw, bomLen, query, caseSensitive, utf16BE)
	}

	needleBytes, err := encodeSearchNeedle(query, enc)
	if err != nil || len(needleBytes) == 0 {
		return nil, false
	}

	isASCII := isASCIIBytes(needleBytes)

	var lowerNeedle []byte
	if !caseSensitive {
		if isASCII {
			lowerNeedle = bytes.ToLower(needleBytes)
		} else {
			lowerNeedle = []byte(strings.ToLower(query))
		}
	}

	// Fast parallel path when indexed and file >= 8 MB: split along checkpoint boundaries
	// so every worker knows its exact starting line index with zero extra pass.
	d.mu.RLock()
	canParallel := d.indexingDone && len(d.checkpoints) >= 4 && int64(len(raw)) >= 8*1024*1024
	var cps []int64
	if canParallel {
		cps = append([]int64(nil), d.checkpoints...)
	}
	d.mu.RUnlock()

	if canParallel {
		return d.searchParallelByte(ctx, raw, cps, query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII)
	}

	return d.searchRangeByte(ctx, raw, bomLen, int64(len(raw)), 0, query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII, maxLargeSearchMatches)
}

func (d *LargeDoc) searchParallelByte(
	ctx context.Context,
	raw []byte,
	cps []int64,
	query string,
	needleBytes, lowerNeedle []byte,
	enc Encoding,
	caseSensitive, isASCII bool,
) ([]LargeSearchMatch, bool) {
	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	if workers < 2 {
		workers = 2
	}
	if workers > len(cps) {
		workers = len(cps)
	}

	results := make([][]LargeSearchMatch, workers)
	cappedFlags := make([]bool, workers)
	var wg sync.WaitGroup
	n := int64(len(raw))

	for w := 0; w < workers; w++ {
		cpStart := (w * len(cps)) / workers
		cpEnd := ((w + 1) * len(cps)) / workers
		byteStart := cps[cpStart]
		byteEnd := n
		if cpEnd < len(cps) {
			byteEnd = cps[cpEnd]
		}
		startLine := cpStart * lineIndexStride
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[w], cappedFlags[w] = d.searchRangeByte(
				ctx, raw, byteStart, byteEnd, startLine,
				query, needleBytes, lowerNeedle, enc, caseSensitive, isASCII, maxLargeSearchMatches,
			)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, false
	}

	var merged []LargeSearchMatch
	capped := false
	for w := 0; w < workers; w++ {
		if cappedFlags[w] {
			capped = true
		}
		if len(results[w]) == 0 {
			continue
		}
		rem := maxLargeSearchMatches - len(merged)
		if rem <= 0 {
			capped = true
			break
		}
		if len(results[w]) > rem {
			merged = append(merged, results[w][:rem]...)
			capped = true
			break
		}
		merged = append(merged, results[w]...)
	}
	return merged, capped
}

func (d *LargeDoc) searchRangeByte(
	ctx context.Context,
	raw []byte,
	rangeStart, rangeEnd int64,
	startLine int,
	query string,
	needleBytes, lowerNeedle []byte,
	enc Encoding,
	caseSensitive, isASCII bool,
	limit int,
) ([]LargeSearchMatch, bool) {
	var matches []LargeSearchMatch
	capped := false
	lineIdx := startLine
	pos := rangeStart
	const cancelCheckEvery = 4096

	// Fast path: case-sensitive scanning via AVX2 bytes.Index directly over mmap bytes.
	if caseSensitive {
		lineStart := rangeStart
		searchPos := rangeStart
		steps := 0
		for searchPos < rangeEnd {
			steps++
			if steps%cancelCheckEvery == 0 && ctx.Err() != nil {
				return nil, false
			}
			idx := bytes.Index(raw[searchPos:rangeEnd], needleBytes)
			if idx < 0 {
				break
			}
			matchOff := searchPos + int64(idx)
			nlCount := bytes.Count(raw[lineStart:matchOff], []byte{'\n'})
			if nlCount > 0 {
				lineIdx += nlCount
				lastNL := bytes.LastIndexByte(raw[lineStart:matchOff], '\n')
				lineStart = lineStart + int64(lastNL) + 1
			}
			prefix := d.decodeSliceForEncoding(raw[lineStart:matchOff], enc)
			startRune := utf8.RuneCountInString(prefix)
			endRune := startRune + utf8.RuneCountInString(query)
			matches = append(matches, LargeSearchMatch{
				Line:       lineIdx,
				ByteOffset: matchOff,
				StartRune:  startRune,
				EndRune:    endRune,
			})
			if len(matches) >= limit {
				capped = true
				break
			}
			searchPos = matchOff + int64(len(needleBytes))
		}
		return matches, capped
	}

	// Case-insensitive fast path: scan line-by-line with zero per-line allocation for ASCII.
	for pos < rangeEnd {
		if (lineIdx-startLine)%cancelCheckEvery == 0 && ctx.Err() != nil {
			return nil, false
		}
		end := rangeEnd
		if idx := bytes.IndexByte(raw[pos:rangeEnd], '\n'); idx >= 0 {
			end = pos + int64(idx)
		}
		lineEnd := end
		if lineEnd > pos && raw[lineEnd-1] == '\r' {
			lineEnd--
		}
		lineSlice := raw[pos:lineEnd]
		if len(lineSlice) >= len(lowerNeedle) {
			if isASCII {
				off := 0
				for off <= len(lineSlice)-len(lowerNeedle) {
					hit := indexASCIIFold(lineSlice[off:], lowerNeedle)
					if hit < 0 {
						break
					}
					matchLocal := off + hit
					prefix := d.decodeSliceForEncoding(lineSlice[:matchLocal], enc)
					startRune := utf8.RuneCountInString(prefix)
					endRune := startRune + utf8.RuneCountInString(query)
					matches = append(matches, LargeSearchMatch{
						Line:       lineIdx,
						ByteOffset: pos + int64(matchLocal),
						StartRune:  startRune,
						EndRune:    endRune,
					})
					if len(matches) >= limit {
						return matches, true
					}
					off = matchLocal + len(lowerNeedle)
				}
			} else {
				decoded := d.decodeSliceForEncoding(lineSlice, enc)
				for _, fm := range findLineMatchesCaseFold(decoded, query) {
					matches = append(matches, LargeSearchMatch{
						Line:       lineIdx,
						ByteOffset: pos,
						StartRune:  fm[0],
						EndRune:    fm[1],
					})
					if len(matches) >= limit {
						return matches, true
					}
				}
			}
		}
		if end >= rangeEnd {
			break
		}
		pos = end + 1
		lineIdx++
	}
	return matches, capped
}

func (d *LargeDoc) searchUTF16(ctx context.Context, raw []byte, bomLen int64, query string, caseSensitive bool, bigEndian bool) ([]LargeSearchMatch, bool) {
	var matches []LargeSearchMatch
	lineIdx := 0
	pos := bomLen
	n := int64(len(raw))
	enc := EncodingUTF16LE
	if bigEndian {
		enc = EncodingUTF16BE
	}
	for pos+1 < n {
		if lineIdx%2048 == 0 && ctx.Err() != nil {
			return nil, false
		}
		end := findUTF16Newline(raw, pos, n, bigEndian)
		if end < 0 {
			end = n
		}
		decoded := d.decodeSliceForEncoding(raw[pos:end], enc)
		decoded = strings.TrimSuffix(decoded, "\r")
		if caseSensitive {
			for _, fm := range findLineMatchesExact(decoded, query) {
				matches = append(matches, LargeSearchMatch{Line: lineIdx, ByteOffset: pos, StartRune: fm[0], EndRune: fm[1]})
				if len(matches) >= maxLargeSearchMatches {
					return matches, true
				}
			}
		} else {
			for _, fm := range findLineMatchesCaseFold(decoded, query) {
				matches = append(matches, LargeSearchMatch{Line: lineIdx, ByteOffset: pos, StartRune: fm[0], EndRune: fm[1]})
				if len(matches) >= maxLargeSearchMatches {
					return matches, true
				}
			}
		}
		if end >= n {
			break
		}
		pos = end + 2
		lineIdx++
	}
	return matches, false
}

func (d *LargeDoc) decodeSliceForEncoding(slice []byte, enc Encoding) string {
	if len(slice) == 0 {
		return ""
	}
	if enc == EncodingUTF8 || enc == EncodingUTF8BOM {
		return string(slice)
	}
	if decoded, err := DecodeWithEncoding(slice, enc); err == nil {
		return decoded
	}
	return string(slice)
}

func encodeSearchNeedle(query string, enc Encoding) ([]byte, error) {
	switch enc {
	case EncodingUTF8, EncodingUTF8BOM:
		return []byte(query), nil
	default:
		return Encode(query, enc, EOLLF)
	}
}

func isASCIIBytes(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

// indexASCIIFold finds lowerNeedle (already ASCII-lowercased) inside haystack with zero allocations.
func indexASCIIFold(haystack, lowerNeedle []byte) int {
	nLen := len(lowerNeedle)
	if nLen == 0 || len(haystack) < nLen {
		return -1
	}
	firstLower := lowerNeedle[0]
	firstUpper := firstLower
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - 32
	}
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c != firstLower && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 32
			}
			if hc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func findLineMatchesExact(line, query string) [][2]int {
	var out [][2]int
	qRunes := utf8.RuneCountInString(query)
	searchFrom := 0
	lastByte := 0
	runeOff := 0
	for searchFrom < len(line) {
		idx := strings.Index(line[searchFrom:], query)
		if idx < 0 {
			break
		}
		matchByte := searchFrom + idx
		runeOff += utf8.RuneCountInString(line[lastByte:matchByte])
		lastByte = matchByte
		out = append(out, [2]int{runeOff, runeOff + qRunes})
		searchFrom = matchByte + len(query)
	}
	return out
}

func findLineMatchesCaseFold(line, query string) [][2]int {
	lowerLine := strings.ToLower(line)
	lowerQuery := strings.ToLower(query)
	if lowerQuery == "" {
		return nil
	}
	return findLineMatchesExact(lowerLine, lowerQuery)
}

// Save streams the file (applying any per-line edits and active encoding/EOL) to a temp file,
// atomically replaces targetPath (unmapping the old view first on Windows), and remaps cleanly.
func (d *LargeDoc) Save(targetPath string) error {
	d.WaitIndex()

	d.mu.Lock()
	if d.closed || d.mf == nil {
		d.mu.Unlock()
		return errors.New("大文件句柄已关闭")
	}
	if strings.TrimSpace(targetPath) == "" {
		targetPath = d.path
	}
	raw := d.mf.Bytes()
	totalLines := d.indexedLines
	enc := d.encoding
	eol := d.eol
	edits := make(map[int]string, len(d.edits))
	for k, v := range d.edits {
		edits[k] = v
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		d.mu.Unlock()
		return err
	}
	tmp, err := os.CreateTemp(dir, ".fancun-notepad-*.tmp")
	if err != nil {
		d.mu.Unlock()
		return err
	}
	tmpPath := tmp.Name()
	bw := bufio.NewWriterSize(tmp, 256*1024)

	writeErr := func() error {
		// Write BOM if required
		switch enc {
		case EncodingUTF8BOM:
			if _, err := bw.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
				return err
			}
		case EncodingUTF16LE:
			if _, err := bw.Write([]byte{0xFF, 0xFE}); err != nil {
				return err
			}
		case EncodingUTF16BE:
			if _, err := bw.Write([]byte{0xFE, 0xFF}); err != nil {
				return err
			}
		}

		var eolBytes []byte
		switch enc {
		case EncodingUTF16LE:
			if eol == EOLCRLF {
				eolBytes = []byte{'\r', 0, '\n', 0}
			} else {
				eolBytes = []byte{'\n', 0}
			}
		case EncodingUTF16BE:
			if eol == EOLCRLF {
				eolBytes = []byte{0, '\r', 0, '\n'}
			} else {
				eolBytes = []byte{0, '\n'}
			}
		default:
			if eol == EOLCRLF {
				eolBytes = []byte{'\r', '\n'}
			} else {
				eolBytes = []byte{'\n'}
			}
		}

		for lineIdx := 0; lineIdx < totalLines; lineIdx++ {
			if edited, ok := edits[lineIdx]; ok {
				encBytes, err := encodeLineNoBOM(edited, enc)
				if err != nil {
					return err
				}
				if _, err := bw.Write(encBytes); err != nil {
					return err
				}
			} else {
				start, end, ok := d.lineByteRangeLocked(raw, lineIdx)
				if ok && end > start {
					if _, err := bw.Write(raw[start:end]); err != nil {
						return err
					}
				}
			}
			if lineIdx < totalLines-1 {
				if _, err := bw.Write(eolBytes); err != nil {
					return err
				}
			}
		}
		return bw.Flush()
	}()
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		d.mu.Unlock()
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}

	// Unmap current view BEFORE replacing targetPath so Windows allows atomic replace.
	oldMF := d.mf
	d.mf = nil
	if oldMF != nil {
		_ = oldMF.Close()
	}

	if err := replaceFile(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		// Best-effort remap original file so user doesn't lose access
		if remapped, rerr := openMappedFile(d.path); rerr == nil {
			d.mf = remapped
		}
		d.mu.Unlock()
		return fmt.Errorf("替换文件失败: %w", err)
	}

	newMF, err := openMappedFile(targetPath)
	if err != nil {
		d.mu.Unlock()
		return err
	}
	d.path = targetPath
	d.mf = newMF
	d.size = int64(len(newMF.Bytes()))
	_, _, d.bomLen = sniffEncodingAndEOL(newMF.Bytes())
	clear(d.edits)
	d.startIndexingLocked()
	d.mu.Unlock()
	return nil
}

func encodeLineNoBOM(line string, enc Encoding) ([]byte, error) {
	if line == "" {
		return nil, nil
	}
	raw, err := Encode(line, enc, EOLLF)
	if err != nil {
		return nil, err
	}
	switch enc {
	case EncodingUTF8BOM:
		return bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), nil
	case EncodingUTF16LE:
		return bytes.TrimPrefix(raw, []byte{0xFF, 0xFE}), nil
	case EncodingUTF16BE:
		return bytes.TrimPrefix(raw, []byte{0xFE, 0xFF}), nil
	default:
		return raw, nil
	}
}

func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// On Windows, os.Rename fails if dst exists; remove dst after temp file is flushed.
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(src, dst)
}
