package workdocs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const testMiniTokenizerJSON = `{
  "added_tokens": [
    {"id": 0, "content": "<s>", "special": true},
    {"id": 1, "content": "<pad>", "special": true},
    {"id": 2, "content": "</s>", "special": true},
    {"id": 3, "content": "<unk>", "special": true}
  ],
  "model": {
    "type": "Unigram",
    "unk_id": 3,
    "vocab": [
      ["<s>", 0.0],
      ["<pad>", 0.0],
      ["</s>", 0.0],
      ["<unk>", 0.0],
      ["▁", -3.9],
      ["张", -5.0],
      ["伟", -5.0],
      ["▁张伟", -4.0],
      ["联", -5.5],
      ["系", -5.5],
      ["人", -5.5],
      ["密", -5.5],
      ["码", -5.5],
      [":", -3.5],
      ["Abc", -6.0],
      ["@", -4.5],
      ["2026", -5.0],
      ["!", -4.5],
      ["▁138", -5.0],
      ["0013", -5.0]
    ]
  }
}`

const testMiniLabelsJSON = `{
  "id2label": {
    "0": "O",
    "1": "B-email",
    "2": "I-email",
    "3": "B-phone",
    "4": "I-phone",
    "5": "B-account",
    "6": "I-account",
    "7": "B-payment_card",
    "8": "I-payment_card",
    "9": "B-ip_address",
    "10": "I-ip_address",
    "11": "B-url",
    "12": "I-url",
    "13": "B-common_secret",
    "14": "I-common_secret",
    "15": "B-private_address",
    "16": "I-private_address",
    "17": "B-private_date",
    "18": "I-private_date",
    "19": "B-private_person",
    "20": "I-private_person"
  }
}`

type mockNERBackend struct {
	runCount atomic.Int64
	fn       func(inputIDs []int64) ([]float32, int, error)
}

func (m *mockNERBackend) Run(inputIDs, attentionMask, tokenTypeIDs []int64) ([]float32, int, error) {
	m.runCount.Add(1)
	return m.fn(inputIDs)
}

func (m *mockNERBackend) Close() error { return nil }

func TestUnigramTokenizerViterbiOffsetsAndSlidingWindows(t *testing.T) {
	tok, err := parseUnigramTokenizerJSON([]byte(testMiniTokenizerJSON))
	if err != nil {
		t.Fatalf("parseUnigramTokenizerJSON: %v", err)
	}
	input := "联系人 张伟 密码:Abc@2026!"
	enc := tok.encode(input)
	if len(enc) < 6 {
		t.Fatalf("expected >= 6 encoded tokens, got %+v", enc)
	}
	// Verify "张伟" mapped to single vocab token id 7 ("▁张伟") with exact UTF-8 byte offsets
	foundName := false
	for _, et := range enc {
		if et.id == 7 {
			got := input[et.origStart:et.origEnd]
			if got != "张伟" {
				t.Fatalf("expected exact offset slice 张伟, got %q (%d..%d)", got, et.origStart, et.origEnd)
			}
			foundName = true
		}
	}
	if !foundName {
		t.Fatalf("expected token id 7 (▁张伟) in %+v", enc)
	}

	// Verify sliding window generator with small window & stride
	big := make([]encodedToken, 50)
	for i := range big {
		big[i] = encodedToken{id: 5, origStart: i, origEnd: i + 1}
	}
	wins := tok.buildWindows(big, 20, 6, 16)
	if len(wins) < 3 {
		t.Fatalf("expected >= 3 overlapping windows, got %d", len(wins))
	}
	for wi, w := range wins {
		if w.inputIDs[0] != 0 || w.inputIDs[len(w.inputIDs)-1] != 2 {
			t.Fatalf("window %d missing <s>/</s> bookends: %v", wi, w.inputIDs)
		}
		if len(w.inputIDs) > 20 {
			t.Fatalf("window %d exceeds maxLen 20: len=%d", wi, len(w.inputIDs))
		}
	}

	// Verify real downloaded AstrLink Guard tokenizer.json if present in dev scratch
	realTokPath := "/home/luwei/.gemini/antigravity-cli/brain/7a951ceb-8e3a-49f0-a24f-26e59ea36f53/scratch/astrlink_meta/tokenizer.json"
	if _, err := os.Stat(realTokPath); err == nil {
		realTok, err := loadUnigramTokenizerFile(realTokPath)
		if err != nil {
			t.Fatalf("load real astrlink tokenizer.json: %v", err)
		}
		sample := "负责人：张伟，默认密码：Abc@2026!"
		rt := realTok.encode(sample)
		if len(rt) < 6 {
			t.Fatalf("expected rich tokenization from real vocab, got %d", len(rt))
		}
		// Ensure every non-empty token offset stays in bounds and valid UTF-8
		for _, et := range rt {
			if et.origStart < 0 || et.origEnd < et.origStart || et.origEnd > len(sample) {
				t.Fatalf("out-of-bounds offset in real tokenizer: %+v", et)
			}
		}
	}
}

func TestLocalModelBIODecodingRealtimeFallbackAndSmartScan(t *testing.T) {
	tmp := t.TempDir()
	dbDir := filepath.Join(tmp, "db")
	wsDir := filepath.Join(tmp, "ws")
	_ = os.MkdirAll(wsDir, 0o755)
	docText := "联系人 张伟 负责交付，再次确认 张伟 的密码:Abc@2026!"
	_ = os.WriteFile(filepath.Join(wsDir, "交接.md"), []byte(docText), 0o644)

	svc := NewServiceWithDir(dbDir, nil)
	ws, err := svc.AddWorkspace(wsDir, "测试区")
	if err != nil {
		t.Fatal(err)
	}
	hits := svc.ListDocuments(ListFilter{WorkspaceID: ws.ID})
	if len(hits) != 1 {
		t.Fatalf("expected 1 doc, got %d", len(hits))
	}
	docID := hits[0].Doc.ID

	// Populate minimal model dir with test tokenizer & labels + stub weights
	modelDir := svc.localModel.modelDir
	_ = os.MkdirAll(modelDir, 0o755)
	_ = os.WriteFile(filepath.Join(modelDir, "config.json"), []byte(`{"model_type":"bert"}`), 0o644)
	_ = os.WriteFile(filepath.Join(modelDir, "labels.json"), []byte(testMiniLabelsJSON), 0o644)
	_ = os.WriteFile(filepath.Join(modelDir, "tokenizer.json"), []byte(testMiniTokenizerJSON), 0o644)
	_ = os.WriteFile(filepath.Join(modelDir, "model_int8.onnx"), []byte("stub"), 0o644)
	_ = os.WriteFile(filepath.Join(modelDir, "model_int8.onnx_data"), []byte("stub-data"), 0o644)

	// Mock backend: tag token id 7 ("▁张伟") -> B-private_person (19),
	// and sequence 14,15,16,17 ("Abc","@","2026","!") -> B-common_secret (13) + I-common_secret (14).
	mock := &mockNERBackend{
		fn: func(inputIDs []int64) ([]float32, int, error) {
			const numLabels = 21
			logits := make([]float32, len(inputIDs)*numLabels)
			for i := range inputIDs {
				logits[i*numLabels+0] = 6.0 // default O
			}
			for i, id := range inputIDs {
				switch id {
				case 7: // ▁张伟
					logits[i*numLabels+0] = 0
					logits[i*numLabels+19] = 8.0 // B-private_person
				case 14: // Abc
					logits[i*numLabels+0] = 0
					logits[i*numLabels+13] = 9.0 // B-common_secret
				case 15, 16, 17: // @, 2026, !
					logits[i*numLabels+0] = 0
					logits[i*numLabels+14] = 9.0 // I-common_secret
				}
			}
			return logits, numLabels, nil
		},
	}
	svc.localModel.backendFactory = func(dir, path string) (localNERBackend, string, error) {
		return mock, "1.20.1-mock", nil
	}

	// 1. Real-time mode defaults OFF -> RedactText must NOT invoke model (built-in rules still catch the password, while person name waits for model)
	if res := svc.RedactText(docText); mock.runCount.Load() != 0 || !strings.Contains(res.RedactedText, "张伟") || strings.Contains(res.RedactedText, "Abc@2026!") {
		t.Fatalf("expected 0 model runs while Enabled=false with built-in secret protection; runs=%d out=%q", mock.runCount.Load(), res.RedactedText)
	}

	// 2. Mode 1: Smart Scan works on-demand even while real-time mode is OFF
	findings, err := svc.ScanDocumentWithLocalModel(docID, 0.80)
	if err != nil {
		t.Fatalf("ScanDocumentWithLocalModel: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("expected 2 findings (张伟 + Abc@2026!), got %+v", findings)
	}
	byPlain := make(map[string]LocalModelFinding)
	for _, f := range findings {
		byPlain[f.Plaintext] = f
	}
	if f, ok := byPlain["张伟"]; !ok || f.Category != CatPerson || !f.Rehydratable || f.Occurrences != 2 || f.AlreadyInDict {
		t.Fatalf("unexpected person finding: %+v", f)
	}
	if f, ok := byPlain["Abc@2026!"]; !ok || f.Category != CatSecret || f.Rehydratable || f.AlreadyInDict {
		t.Fatalf("unexpected secret finding: %+v", f)
	}

	// 3. Mode 2: Turn ON real-time fallback -> RedactText & MCP docs_read catch both automatically!
	if err := svc.UpdateLocalModelConfig(LocalModelConfig{Enabled: true, Threshold: 0.80}); err != nil {
		t.Fatal(err)
	}
	runsBefore := mock.runCount.Load()
	red1 := svc.RedactText(docText)
	if strings.Contains(red1.RedactedText, "张伟") || strings.Contains(red1.RedactedText, "Abc@2026!") {
		t.Fatalf("real-time local model leaked entities: %q", red1.RedactedText)
	}
	if !strings.Contains(red1.RedactedText, "⟪PERSON_001⟫") || !strings.Contains(red1.RedactedText, "⟪SECRET_001⟫") {
		t.Fatalf("expected deterministic tokens from local model: %q", red1.RedactedText)
	}
	runsAfter1 := mock.runCount.Load()
	// Second call on identical text must hit cache (0 additional ORT runs)
	_ = svc.RedactText(docText)
	if mock.runCount.Load() != runsAfter1 {
		t.Fatalf("expected cached inference on repeat text; before=%d after=%d (init=%d)", runsAfter1, mock.runCount.Load(), runsBefore)
	}

	// RehydrateText restores person name while blocking high-risk secret!
	rehyd := svc.RehydrateText(red1.RedactedText)
	if !strings.Contains(rehyd.RestoredText, "张伟") || strings.Contains(rehyd.RestoredText, "Abc@2026!") || rehyd.BlockedSecrets != 1 {
		t.Fatalf("rehydration policy violated: %+v", rehyd)
	}
	// Real-time Pass 5 MUST NOT pollute the persisted Global Dictionary (`RedactionEntries`)!
	if ents := svc.RedactionEntries(); len(ents) != 0 {
		t.Fatalf("real-time local model must not pollute global dictionary; got %+v", ents)
	}
	// TokenPlaintextMap still resolves ephemeral model tokens for local hover inspection!
	if tm := svc.TokenPlaintextMap(); tm["⟪PERSON_001⟫"] != "张伟" || tm["⟪SECRET_001⟫"] != "Abc@2026!" {
		t.Fatalf("expected ephemeral tokens in TokenPlaintextMap; got %+v", tm)
	}

	// RedactRelPath must skip NER backend (fast dict+regex only)
	runsBeforePath := mock.runCount.Load()
	_ = svc.redactor.RedactRelPath("项目A/联系人 张伟.md")
	if mock.runCount.Load() != runsBeforePath {
		t.Fatalf("RedactRelPath should not invoke NER model")
	}

	// MCP docs_read integrates seamlessly with real-time local model
	argsJSON, _ := json.Marshal(map[string]any{"doc_id": docID})
	mcpRes, isErr := svc.callMCPTool("docs_read", argsJSON, "TestAgent")
	if isErr {
		t.Fatalf("docs_read failed: %+v", mcpRes)
	}
	content := mcpRes.(map[string]any)["content"].(string)
	if strings.Contains(content, "张伟") || strings.Contains(content, "Abc@2026!") {
		t.Fatalf("MCP docs_read leaked entity: %q", content)
	}

	// 4. Turning OFF real-time mode immediately unloads backend session (0 RAM) & persists config
	if err := svc.UpdateLocalModelConfig(LocalModelConfig{Enabled: false, Threshold: 0.85}); err != nil {
		t.Fatal(err)
	}
	if svc.LocalModelStatus().Loaded {
		t.Fatal("expected local model session unloaded when Enabled switched to false")
	}
	svc.Close()

	reloaded := NewServiceWithDir(dbDir, nil)
	defer reloaded.Close()
	if cfg := reloaded.LocalModelConfig(); cfg.Enabled || cfg.Threshold != 0.85 {
		t.Fatalf("expected persisted LocalModelConfig {false, 0.85}, got %+v", cfg)
	}
}

func TestLiveAstrLinkGuardWindowsORT(t *testing.T) {
	if os.Getenv("FANCUN_LIVE_ORT_TEST") != "1" {
		t.Skip("set FANCUN_LIVE_ORT_TEST=1 to run live AstrLink Guard ONNX inference test")
	}
	tmp, err := os.MkdirTemp("", "fancun-ort-live-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.RemoveAll(tmp)
	}()
	svc := NewServiceWithDir(tmp, nil)
	defer func() {
		_ = svc.DeleteLocalModel()
		svc.Close()
	}()

	if err := svc.localModel.runDownload(t.Context()); err != nil {
		t.Fatalf("live download failed: %v", err)
	}
	st := svc.LocalModelStatus()
	t.Logf("Live status after download: ready=%v modelOK=%v rtOK=%v rtVer=%q size=%d",
		st.Ready, st.ModelInstalled, st.RuntimeInstalled, st.RuntimeVersion, st.ModelSizeBytes)
	if !st.Ready {
		t.Fatalf("expected Ready=true after download, got %+v", st)
	}

	sample := "项目联系人：张伟，联系电话 13800138000，联系邮箱 zhangwei@corp.example.cn，机房地址：江苏省无锡市滨湖区太湖大道100号，管理员口令：P@ssw0rd!2026#Prod。"
	findings, err := svc.ScanTextWithLocalModel(sample, 0.70)
	if err != nil {
		t.Fatalf("ScanTextWithLocalModel live inference failed: %v", err)
	}
	t.Logf("Live AstrLink Guard findings (%d):", len(findings))
	for _, f := range findings {
		t.Logf("  [%s / %s] %q score=%.3f rehyd=%v ctx=%q", f.Label, f.LabelCN, f.Plaintext, f.Score, f.Rehydratable, f.Context)
	}
	if len(findings) == 0 {
		t.Fatalf("expected >= 1 live entity finding from real AstrLink Guard ONNX model")
	}
}

func TestLocalModelSanityFilterAndPoisonedDBCleanup(t *testing.T) {
	// 1. False positives observed in real spreadsheets/tech docs MUST be rejected
	rejectCases := []struct {
		input string
		sub   string
		label string
	}{
		{"354", "35", "common_secret"},
		{"数字 35 个", "35", "common_secret"},
		{"4.20 GB", "20", "private_date"},
		{"202 个任务", "20", "account"},
		{"消息队列 RocketMQ 集群", "RocketMQ", "common_secret"},
		{"策略引擎 Kyverno 部署", "Kyverno", "account"},
		{"微前端 qiankun 框架", "qiankun", "account"},
		{"智慧城市运营中心", "智慧", "private_person"},
		{"联系 统建中台 团队", "中台", "private_person"},
	}
	for _, tc := range rejectCases {
		idx := strings.Index(tc.input, tc.sub)
		if idx < 0 {
			t.Fatalf("bad test case: %+v", tc)
		}
		if sp, ok := finalizeLocalModelSpan(tc.input, idx, idx+len(tc.sub), tc.label, 0.99); ok {
			t.Fatalf("expected false positive %q (%s) to be rejected, got %+v", tc.sub, tc.label, sp)
		}
	}

	// 2. Real sensitive entities MUST pass
	acceptCases := []struct {
		input string
		sub   string
		label string
	}{
		{"联系人：张伟 负责验收", "张伟", "private_person"},
		{"密码：P@ssw0rd!2026#Prod 请妥善保管", "P@ssw0rd!2026#Prod", "common_secret"},
		{"口令：Abc@2026!", "Abc@2026!", "common_secret"},
		{"工号 emp_10234 已开通", "emp_10234", "account"},
		{"地址：江苏省无锡市滨湖区太湖大道100号", "江苏省无锡市滨湖区太湖大道100号", "private_address"},
		{"手机 13800138000", "13800138000", "phone"},
		{"邮箱 zhangwei@corp.example.cn", "zhangwei@corp.example.cn", "email"},
	}
	for _, tc := range acceptCases {
		idx := strings.Index(tc.input, tc.sub)
		if _, ok := finalizeLocalModelSpan(tc.input, idx, idx+len(tc.sub), tc.label, 0.95); !ok {
			t.Fatalf("expected real entity %q (%s) to be accepted", tc.sub, tc.label)
		}
	}

	// 3. Startup DB auto-cleanup purges ALL legacy built_in=1 auto-learned rows without touching user entries
	dbDir := t.TempDir()
	svc := NewServiceWithDir(dbDir, nil)
	if _, err := svc.AddRedactionEntry("国联", CatOrg, true); err != nil {
		t.Fatal(err)
	}
	poisonRows := []RedactionEntry{
		{ID: "red_p1", Plaintext: "35", Category: CatSecret, Token: "⟪SECRET_002⟫", Rehydratable: false, BuiltIn: true, CreatedAt: 1},
		{ID: "red_p2", Plaintext: "20", Category: CatTerm, Token: "⟪TERM_003⟫", Rehydratable: true, BuiltIn: true, CreatedAt: 2},
		{ID: "red_p3", Plaintext: "RocketMQ", Category: CatSecret, Token: "⟪SECRET_003⟫", Rehydratable: false, BuiltIn: true, CreatedAt: 3},
		{ID: "red_p4", Plaintext: "Kyverno", Category: CatTerm, Token: "⟪TERM_001⟫", Rehydratable: true, BuiltIn: true, CreatedAt: 4},
		{ID: "red_p5", Plaintext: "qiankun", Category: CatTerm, Token: "⟪TERM_002⟫", Rehydratable: true, BuiltIn: true, CreatedAt: 5},
		{ID: "red_p6", Plaintext: "智慧", Category: CatPerson, Token: "⟪PERSON_002⟫", Rehydratable: true, BuiltIn: true, CreatedAt: 6},
		{ID: "red_auto1", Plaintext: "13800138000", Category: CatPhone, Token: "⟪PHONE_001⟫", Rehydratable: true, BuiltIn: true, CreatedAt: 7},
		{ID: "red_auto2", Plaintext: "sk-1234567890abcdef1234", Category: CatSecret, Token: "⟪SECRET_009⟫", Rehydratable: false, BuiltIn: true, CreatedAt: 8},
	}
	if err := svc.persistRedactionEntriesBatch(poisonRows); err != nil {
		t.Fatal(err)
	}
	svc.Close()

	reloaded := NewServiceWithDir(dbDir, nil)
	defer reloaded.Close()
	kept := make(map[string]bool)
	for _, e := range reloaded.RedactionEntries() {
		kept[e.Plaintext] = true
	}
	for _, autoRow := range []string{"35", "20", "RocketMQ", "Kyverno", "qiankun", "智慧", "13800138000", "sk-1234567890abcdef1234"} {
		if kept[autoRow] {
			t.Fatalf("expected auto-learned built_in row %q to be purged on startup", autoRow)
		}
	}
	if !kept["国联"] || len(kept) != 1 {
		t.Fatalf("expected ONLY user-added entry 国联 preserved; kept=%+v", kept)
	}
	// Built-in regexes still intercept live in memory without writing back to global dictionary!
	if red := reloaded.RedactText("4.20 GB / 354 / 202 个 / 国联物业 / 13800138000"); red.RedactedText != "4.20 GB / 354 / 202 个 / ⟪ORG_001⟫物业 / ⟪PHONE_001⟫" {
		t.Fatalf("unexpected redaction after cleanup: %q", red.RedactedText)
	}
	if len(reloaded.RedactionEntries()) != 1 {
		t.Fatalf("real-time regex interception must not auto-add to global dictionary; got %+v", reloaded.RedactionEntries())
	}
}
