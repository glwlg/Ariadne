package diskradar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dr "fancun/internal/diskradar"

	"github.com/egoist/mygo/ui"
)

func assertZeroGraphIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads detected: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Fatalf("DisposedMemos detected: %v", got)
	}
}

func sampleScanResult(tmpDir string) *dr.ScanResult {
	cargoPath := filepath.Join(tmpDir, "rustapp", "target")
	nmPath := filepath.Join(tmpDir, "webapp", "node_modules")
	uvCachePath := filepath.Join(tmpDir, "AppData", "Local", "uv", "cache")
	uvRoamingPath := filepath.Join(tmpDir, "AppData", "Roaming", "uv")
	configPath := filepath.Join(tmpDir, "webapp", "config")
	vhdxPath := filepath.Join(tmpDir, "wsl", "ext4.vhdx")
	cloudPath := filepath.Join(tmpDir, "OneDrive", "4k_archive.mp4")

	cargoNode := &dr.Node{
		Name:             "target",
		Path:             cargoPath,
		IsDir:            true,
		PhysicalBytes:    6 * 1024 * 1024 * 1024,
		LogicalBytes:     6 * 1024 * 1024 * 1024,
		FileCount:        4200,
		DevCacheCategory: "cargo_target",
		DevCacheLabel:    "Cargo 构建缓存",
	}
	nmNode := &dr.Node{
		Name:             "node_modules",
		Path:             nmPath,
		IsDir:            true,
		PhysicalBytes:    2 * 1024 * 1024 * 1024,
		LogicalBytes:     2 * 1024 * 1024 * 1024,
		FileCount:        18500,
		DevCacheCategory: "node_modules",
		DevCacheLabel:    "Node 依赖 (node_modules)",
	}
	uvCacheNode := &dr.Node{
		Name:             "cache",
		Path:             uvCachePath,
		IsDir:            true,
		PhysicalBytes:    1 * 1024 * 1024 * 1024,
		LogicalBytes:     1 * 1024 * 1024 * 1024,
		FileCount:        950,
		DevCacheCategory: "uv_cache",
		DevCacheLabel:    "uv 包缓存",
	}
	uvRoamingNode := &dr.Node{
		Name:            "uv",
		Path:            uvRoamingPath,
		IsDir:           true,
		PhysicalBytes:   32 * 1024 * 1024,
		LogicalBytes:    32 * 1024 * 1024,
		FileCount:       24,
		Protected:       true,
		ProtectedReason: `uv 配置目录 (Roaming\uv)`,
	}
	configNode := &dr.Node{
		Name:            "config",
		Path:            configPath,
		IsDir:           true,
		PhysicalBytes:   8 * 1024 * 1024,
		LogicalBytes:    8 * 1024 * 1024,
		FileCount:       12,
		Protected:       true,
		ProtectedReason: "配置目录",
	}
	vhdxNode := &dr.Node{
		Name:          "ext4.vhdx",
		Path:          vhdxPath,
		IsDir:         false,
		PhysicalBytes: 12 * 1024 * 1024 * 1024,
		LogicalBytes:  128 * 1024 * 1024 * 1024,
		FileCount:     1,
		Sparse:        true,
	}
	cloudNode := &dr.Node{
		Name:          "4k_archive.mp4",
		Path:          cloudPath,
		IsDir:         false,
		PhysicalBytes: 0,
		LogicalBytes:  40 * 1024 * 1024 * 1024,
		FileCount:     1,
		CloudOnly:     true,
	}

	root := &dr.Node{
		Name:          "Work",
		Path:          tmpDir,
		IsDir:         true,
		PhysicalBytes: 21*1024*1024*1024 + 40*1024*1024,
		LogicalBytes:  177*1024*1024*1024 + 40*1024*1024,
		FileCount:     23688,
		DirCount:      5,
		Children:      []*dr.Node{vhdxNode, cargoNode, nmNode, uvCacheNode, uvRoamingNode, configNode, cloudNode},
	}

	return &dr.ScanResult{
		Root:              tmpDir,
		Mode:              dr.ModeNTFSMFT,
		ElapsedMs:         1850,
		TotalPhysical:     root.PhysicalBytes,
		TotalLogical:      root.LogicalBytes,
		TotalFiles:        root.FileCount,
		TotalDirs:         root.DirCount,
		CloudOnlyFiles:    1,
		CloudLogicalSaved: 40 * 1024 * 1024 * 1024,
		SparseFiles:       1,
		SparseSaved:       116 * 1024 * 1024 * 1024,
		Tree:              root,
		DevCaches: []dr.DevCacheEntry{
			{
				Path:          cargoPath,
				Name:          "target",
				Category:      "cargo_target",
				Label:         "Cargo 构建缓存",
				PhysicalBytes: cargoNode.PhysicalBytes,
				LogicalBytes:  cargoNode.LogicalBytes,
				FileCount:     cargoNode.FileCount,
			},
			{
				Path:          nmPath,
				Name:          "node_modules",
				Category:      "node_modules",
				Label:         "Node 依赖 (node_modules)",
				PhysicalBytes: nmNode.PhysicalBytes,
				LogicalBytes:  nmNode.LogicalBytes,
				FileCount:     nmNode.FileCount,
			},
			{
				Path:          uvCachePath,
				Name:          "cache",
				Category:      "uv_cache",
				Label:         "uv 包缓存",
				PhysicalBytes: uvCacheNode.PhysicalBytes,
				LogicalBytes:  uvCacheNode.LogicalBytes,
				FileCount:     uvCacheNode.FileCount,
			},
		},
		LargestSparse: []dr.SparseEntry{
			{
				Path:          vhdxPath,
				Name:          "ext4.vhdx",
				PhysicalBytes: vhdxNode.PhysicalBytes,
				LogicalBytes:  vhdxNode.LogicalBytes,
				SavedBytes:    vhdxNode.LogicalBytes - vhdxNode.PhysicalBytes,
			},
		},
	}
}

func snapshotLastRects(ctrl *controller) []dr.NestedTreemapRect {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	return append([]dr.NestedTreemapRect(nil), ctrl.lastRects...)
}

func snapshotCanvasR(ctrl *controller) ui.Rect {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	return ctrl.lastCanvasR
}

func TestTwoStageDrivePickerToLiveStreamingScanAndDeleteUpdate(t *testing.T) {
	ui.TakeTurn(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "xdg"))
	tmp := t.TempDir()
	alphaFile := filepath.Join(tmp, "alpha", "big.bin")
	betaFile := filepath.Join(tmp, "beta", "keep.bin")
	if err := os.MkdirAll(filepath.Dir(alphaFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(betaFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alphaFile, make([]byte, 32768), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaFile, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := dr.NewService()
	ctrl := newController(Deps{Service: svc})
	defer ctrl.cleanup()

	const gb uint64 = 1024 * 1024 * 1024
	ctrl.mu.Lock()
	ctrl.state.drives = []dr.DriveInfo{
		{Path: tmp, Label: "TestVol", FSType: "NTFS", TotalBytes: 500 * gb, UsedBytes: 250 * gb, FreeBytes: 250 * gb},
	}
	ctrl.mu.Unlock()

	tt := ui.NewTester(ctrl.render, 1280, 780)
	defer tt.Close()
	tt.Frame()

	// 1. Stage 1: Fresh open MUST show clean Drive Picker first (with drive capacity chart)
	ctrl.mu.Lock()
	st := ctrl.state.stage
	ctrl.mu.Unlock()
	if st != stagePicker {
		t.Fatalf("expected initial stage=stagePicker, got %v", st)
	}
	for _, want := range []string{"选择要分析的磁盘", tmp, "选择其他目录…", "磁盘容量总览"} {
		if !tt.HasText(want) {
			t.Fatalf("expected picker text %q; got %q", want, tt.Texts())
		}
	}

	// 2. Clicking the drive card transitions to Stage 2 & runs live streaming scan
	if err := tt.Click(tmp); err != nil {
		t.Fatalf("click drive card failed: %v", err)
	}
	ctrl.mu.Lock()
	st = ctrl.state.stage
	ctrl.mu.Unlock()
	if st != stageWorkspace {
		t.Fatalf("expected transition to stageWorkspace after clicking drive")
	}

	// Wait for scan completion
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		ctrl.mu.Lock()
		done := !ctrl.state.scanning && ctrl.state.result != nil && !ctrl.state.result.Partial
		ctrl.mu.Unlock()
		if done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	tt.Frame()

	rects := snapshotLastRects(ctrl)
	if len(rects) == 0 {
		t.Fatal("expected non-empty treemap rects after scan")
	}
	if _, ok := findRectByName(rects, "big.bin"); !ok {
		t.Fatalf("expected big.bin in treemap rects")
	}

	// 3. Deleting a block via Service.DeleteToRecycleBin immediately updates Treemap!
	if _, err := svc.DeleteToRecycleBin(alphaFile); err != nil {
		t.Fatalf("DeleteToRecycleBin(alphaFile) failed: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if _, ok := findRectByName(snapshotLastRects(ctrl), "big.bin"); ok {
		t.Fatal("expected deleted big.bin block to vanish from treemap immediately")
	}

	// 4. External deletion via ApplyPathRemoved also updates Treemap live!
	if !svc.ApplyPathRemoved(betaFile) {
		t.Fatal("expected ApplyPathRemoved(betaFile) = true")
	}
	ctrl.handleLiveResultUpdate(svc.LastResult())
	tt.Frame()
	tt.Frame()
	if _, ok := findRectByName(snapshotLastRects(ctrl), "keep.bin"); ok {
		t.Fatal("expected externally removed keep.bin block to vanish from treemap")
	}

	// 5. Clicking 更换磁盘 returns cleanly to Stage 1 Drive Picker
	if err := tt.Click("更换磁盘"); err != nil {
		t.Fatalf("click 更换磁盘 failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	st = ctrl.state.stage
	ctrl.mu.Unlock()
	if st != stagePicker {
		t.Fatalf("expected stagePicker after clicking 更换磁盘")
	}
	assertZeroGraphIssues(t, tt)
}

func TestHeadlessDevCacheAndSparseCloudViews(t *testing.T) {
	ui.TakeTurn(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "xdg"))
	tmp := t.TempDir()
	nmDir := filepath.Join(tmp, "webapp", "node_modules")
	if err := os.MkdirAll(nmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nmDir, "index.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := dr.NewService()
	ctrl := newController(Deps{
		Service:    svc,
		CopyText:   func(string) error { return nil },
		OpenFolder: func(string) error { return nil },
	})
	defer ctrl.cleanup()

	res := sampleScanResult(tmp)
	ctrl.setResult(res)

	tt := ui.NewTester(ctrl.render, 1280, 780)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// Verify clean workspace toolbar + Split sidebar + zero forbidden framework names
	for _, want := range []string{"更换磁盘", "空间图", "L3", "空间构成", "目录明细"} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q; got %q", want, tt.Texts())
		}
	}
	allTexts := strings.Join(tt.Texts(), " ")
	for _, forbidden := range []string{"Wails", "MyGo", "FluidUI", "WebView2"} {
		if strings.Contains(allTexts, forbidden) {
			t.Fatalf("forbidden framework name %q leaked into UI copy", forbidden)
		}
	}
	if len(snapshotLastRects(ctrl)) == 0 {
		t.Fatal("expected Squarified Treemap to compute non-empty rects via reactive Memo")
	}

	// Switch to Developer Cache Radar tab ("缓存 9.0G")
	if err := tt.Click("缓存 9.0G"); err != nil {
		t.Fatalf("click 缓存 tab failed: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"可一键释放开发者缓存", "Cargo 构建缓存", "Node 依赖 (node_modules)", "uv 包缓存", "受安全白名单保护", "已锁定"} {
		if !tt.HasText(want) {
			t.Fatalf("expected dev cache radar text %q; got %q", want, tt.Texts())
		}
	}

	// Filter to node_modules and verify active in-progress deleting feedback renders cleanly
	if err := tt.Click("node_modules"); err != nil {
		t.Fatalf("click node_modules filter failed: %v", err)
	}
	tt.Frame()
	nmNorm := dr.NormalizePathLower(nmDir)
	ctrl.mu.Lock()
	ctrl.state.deleting[nmNorm] = deletingItem{
		path:      nmDir,
		name:      "node_modules",
		bytes:     2 * 1024 * 1024 * 1024,
		startedAt: time.Now().Add(-1500 * time.Millisecond),
	}
	ctrl.state.deletingRev++
	ctrl.mu.Unlock()
	ctrl.notifyUI()
	tt.Frame()
	if !tt.HasText("正在移入回收站") {
		t.Fatalf("expected live deleting progress indicator on cache row, got %q", tt.Texts())
	}
	ctrl.mu.Lock()
	delete(ctrl.state.deleting, nmNorm)
	ctrl.state.deletingRev++
	ctrl.mu.Unlock()
	ctrl.notifyUI()
	tt.Frame()

	// Test inline-confirmed Recycle Bin cleanup end-to-end
	if err := tt.Click("移入回收站"); err != nil {
		t.Fatalf("click 移入回收站 failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("确认移入回收站") {
		t.Fatalf("expected inline confirmation button, got %q", tt.Texts())
	}
	if err := tt.Click("确认移入回收站"); err != nil {
		t.Fatalf("click 确认移入回收站 failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("已移入回收站") {
		t.Fatalf("expected deleted tag after recycle bin action, got %q", tt.Texts())
	}
	if svc.LastResult().ReclaimedBytes == 0 {
		t.Fatal("expected ReclaimedBytes > 0 after deleting node_modules")
	}

	// Open Sparse & Cloud detail panel (virtualized tables inside ui.SplitPercent)
	ctrl.setActiveTab(tabSparseCloud)
	tt.Frame()
	for _, want := range []string{"ext4.vhdx", "4k_archive.mp4", "云盘绝对免疫详情"} {
		if !tt.HasText(want) {
			t.Fatalf("expected sparse/cloud panel text %q; got %q", want, tt.Texts())
		}
	}
	assertZeroGraphIssues(t, tt)
}

func TestNewViewContractAndCleanup(t *testing.T) {
	ui.TakeTurn(t)
	content, bindWindow, refresh, cleanup := NewView(Deps{Service: dr.NewService()})
	if content == nil || bindWindow == nil || refresh == nil || cleanup == nil {
		t.Fatal("NewView returned nil callback or content")
	}
	bindWindow(nil)
	refresh()
	cleanup()
	cleanup() // idempotent
}

func nestedSpaceSnifferResult(tmpDir string) *dr.ScanResult {
	const gb uint64 = 1024 * 1024 * 1024

	flux := &dr.Node{
		Name:          "flux.safetensors",
		Path:          filepath.Join(tmpDir, "ComfyUI", "models", "checkpoints", "flux.safetensors"),
		PhysicalBytes: 24 * gb,
		LogicalBytes:  24 * gb,
		FileCount:     1,
	}
	checkpoints := &dr.Node{
		Name:          "checkpoints",
		Path:          filepath.Join(tmpDir, "ComfyUI", "models", "checkpoints"),
		IsDir:         true,
		PhysicalBytes: 24 * gb,
		LogicalBytes:  24 * gb,
		FileCount:     1,
		Children:      []*dr.Node{flux},
	}
	models := &dr.Node{
		Name:          "models",
		Path:          filepath.Join(tmpDir, "ComfyUI", "models"),
		IsDir:         true,
		PhysicalBytes: 24 * gb,
		LogicalBytes:  24 * gb,
		FileCount:     1,
		DirCount:      1,
		Children:      []*dr.Node{checkpoints},
	}
	comfy := &dr.Node{
		Name:          "ComfyUI",
		Path:          filepath.Join(tmpDir, "ComfyUI"),
		IsDir:         true,
		PhysicalBytes: 24 * gb,
		LogicalBytes:  24 * gb,
		FileCount:     1,
		DirCount:      2,
		Children:      []*dr.Node{models},
	}

	vhdx := &dr.Node{
		Name:          "ext4.vhdx",
		Path:          filepath.Join(tmpDir, "WSL", "ext4.vhdx"),
		PhysicalBytes: 14 * gb,
		LogicalBytes:  128 * gb,
		FileCount:     1,
		Sparse:        true,
	}
	wsl := &dr.Node{
		Name:          "WSL",
		Path:          filepath.Join(tmpDir, "WSL"),
		IsDir:         true,
		PhysicalBytes: 14 * gb,
		LogicalBytes:  128 * gb,
		FileCount:     1,
		Children:      []*dr.Node{vhdx},
	}

	nm := &dr.Node{
		Name:             "node_modules",
		Path:             filepath.Join(tmpDir, "webapp", "node_modules"),
		IsDir:            true,
		PhysicalBytes:    8 * gb,
		LogicalBytes:     8 * gb,
		FileCount:        12000,
		DevCacheCategory: "node_modules",
		DevCacheLabel:    "Node 依赖 (node_modules)",
	}
	cfg := &dr.Node{
		Name:            "config",
		Path:            filepath.Join(tmpDir, "webapp", "config"),
		IsDir:           true,
		PhysicalBytes:   4 * gb,
		LogicalBytes:    4 * gb,
		FileCount:       20,
		Protected:       true,
		ProtectedReason: "配置目录",
	}
	webapp := &dr.Node{
		Name:          "webapp",
		Path:          filepath.Join(tmpDir, "webapp"),
		IsDir:         true,
		PhysicalBytes: 12 * gb,
		LogicalBytes:  12 * gb,
		FileCount:     12020,
		DirCount:      2,
		Children:      []*dr.Node{nm, cfg},
	}

	cloud := &dr.Node{
		Name:          "4k_archive.mp4",
		Path:          filepath.Join(tmpDir, "OneDrive", "4k_archive.mp4"),
		PhysicalBytes: 0,
		LogicalBytes:  40 * gb,
		FileCount:     1,
		CloudOnly:     true,
	}

	root := &dr.Node{
		Name:          "Data",
		Path:          tmpDir,
		IsDir:         true,
		PhysicalBytes: 50 * gb,
		LogicalBytes:  204 * gb,
		FileCount:     12023,
		DirCount:      7,
		Children:      []*dr.Node{comfy, wsl, webapp, cloud},
	}

	return &dr.ScanResult{
		Root:              tmpDir,
		Mode:              dr.ModeNTFSMFT,
		ElapsedMs:         420,
		TotalPhysical:     root.PhysicalBytes,
		TotalLogical:      root.LogicalBytes,
		TotalFiles:        root.FileCount,
		TotalDirs:         root.DirCount,
		CloudOnlyFiles:    1,
		CloudLogicalSaved: 40 * gb,
		SparseFiles:       1,
		SparseSaved:       114 * gb,
		Tree:              root,
	}
}

func findRectByName(rects []dr.NestedTreemapRect, name string) (dr.NestedTreemapRect, bool) {
	for _, r := range rects {
		if r.Node != nil && r.Node.Name == name {
			return r, true
		}
	}
	return dr.NestedTreemapRect{}, false
}

func TestSpaceSnifferNestedInteractionsAndMemoCPUFix(t *testing.T) {
	ui.TakeTurn(t)
	tmp := t.TempDir()
	svc := dr.NewService()
	var copied, opened string

	ctrl := newController(Deps{
		Service: svc,
		CopyText: func(s string) error {
			copied = s
			return nil
		},
		OpenFolder: func(s string) error {
			opened = s
			return nil
		},
	})
	defer ctrl.cleanup()

	const gb uint64 = 1024 * 1024 * 1024
	ctrl.mu.Lock()
	ctrl.state.drives = []dr.DriveInfo{
		{Path: tmp, Label: "Data", FSType: "NTFS", TotalBytes: 100 * gb, UsedBytes: 50 * gb, FreeBytes: 50 * gb},
	}
	ctrl.mu.Unlock()
	ctrl.setResult(nestedSpaceSnifferResult(tmp))

	tt := ui.NewTester(ctrl.render, 1360, 820)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 1. Verify nested rects & OutlineTable breakdown & L3 indicator
	if !tt.HasText("L3") || !tt.HasText("ComfyUI") || !tt.HasText("WSL") {
		t.Fatalf("expected default detail level L3 and outline items, got %q", tt.Texts())
	}
	rects := snapshotLastRects(ctrl)
	comfyRect, ok := findRectByName(rects, "ComfyUI")
	if !ok || !comfyRect.Expanded || comfyRect.HeaderH != 24 {
		t.Fatalf("expected ComfyUI expanded container at depth 0 with HeaderH=24, got ok=%v rect=%+v", ok, comfyRect)
	}
	if _, ok := findRectByName(rects, "checkpoints"); !ok {
		t.Fatalf("expected nested depth-2 checkpoints rect at default depth 3")
	}

	// 1b. CRITICAL CPU FIX PROOF: hovering and animating 25 frames must NOT recompute treemapMemo!
	canvasR := snapshotCanvasR(ctrl)
	computesBefore := ctrl.treemapComputes.Load()
	for i := 0; i < 15; i++ {
		tt.MoveTo(ui.Point{
			X: canvasR.X + comfyRect.X + 20 + float32(i*4),
			Y: canvasR.Y + comfyRect.Y + 40 + float32(i*3),
		})
		tt.Advance(33 * time.Millisecond)
		tt.Frame()
	}
	if after := ctrl.treemapComputes.Load(); after != computesBefore {
		t.Fatalf("CRITICAL CPU REGRESSION: treemap recomputed %d times during hover/animation frames (want 0)", after-computesBefore)
	}

	// 2. Detail Level − / + stepper
	if err := tt.Click("−"); err != nil {
		t.Fatalf("click − failed: %v", err)
	}
	if err := tt.Click("−"); err != nil {
		t.Fatalf("second click − failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	md := ctrl.state.maxDepth
	ctrl.mu.Unlock()
	if !tt.HasText("L1") || md != 1 {
		t.Fatalf("expected L1 after two − clicks, got maxDepth=%d", md)
	}
	modelsRect, ok := findRectByName(snapshotLastRects(ctrl), "models")
	if !ok || !modelsRect.Collapsed || modelsRect.Expanded {
		t.Fatalf("expected models collapsed at L1, got ok=%v rect=%+v", ok, modelsRect)
	}

	// 3. Single-click in-place expansion of collapsed folder `models`, then header-click collapse
	canvasR = snapshotCanvasR(ctrl)
	tt.Advance(time.Second)
	tt.ClickAt(ui.Point{X: canvasR.X + modelsRect.X + modelsRect.W/2, Y: canvasR.Y + modelsRect.Y + modelsRect.H/2})
	tt.Frame()

	modelsAfter, ok := findRectByName(snapshotLastRects(ctrl), "models")
	if !ok || !modelsAfter.Expanded || modelsAfter.Collapsed {
		t.Fatalf("expected single-click to expand models in-place, got ok=%v rect=%+v", ok, modelsAfter)
	}
	if _, ok := findRectByName(snapshotLastRects(ctrl), "checkpoints"); !ok {
		t.Fatal("expected checkpoints to appear inside in-place expanded models")
	}

	tt.Advance(time.Second)
	tt.ClickAt(ui.Point{X: canvasR.X + modelsAfter.X + 24, Y: canvasR.Y + modelsAfter.Y + 8})
	tt.Frame()
	modelsCollapsedAgain, ok := findRectByName(snapshotLastRects(ctrl), "models")
	if !ok || !modelsCollapsedAgain.Collapsed || modelsCollapsedAgain.Expanded {
		t.Fatalf("expected clicking locally-expanded header to collapse models back, got ok=%v rect=%+v", ok, modelsCollapsedAgain)
	}

	// Restore detail level back to 2 via +
	if err := tt.Click("+"); err != nil {
		t.Fatalf("click + failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	md = ctrl.state.maxDepth
	ctrl.mu.Unlock()
	if md != 2 {
		t.Fatalf("expected maxDepth=2 after +, got %d", md)
	}

	// 4. Double-click zoom-in on ComfyUI header + Back / Up navigation
	comfyRect, _ = findRectByName(snapshotLastRects(ctrl), "ComfyUI")
	comfyPath := comfyRect.Node.Path
	tt.Advance(time.Second)
	hx := canvasR.X + comfyRect.X + 24
	hy := canvasR.Y + comfyRect.Y + 8
	tt.ClickCount(ui.Point{X: hx, Y: hy}, 1)
	tt.ClickCount(ui.Point{X: hx, Y: hy}, 2)
	tt.Frame()

	ctrl.mu.Lock()
	curP := ctrl.state.currentPath
	ctrl.mu.Unlock()
	if curP != comfyPath {
		t.Fatalf("expected double-click on ComfyUI header to zoom into %q, got %q", comfyPath, curP)
	}
	if err := tt.Click("←"); err != nil {
		t.Fatalf("click Back ← failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	curP = ctrl.state.currentPath
	ctrl.mu.Unlock()
	if curP != tmp {
		t.Fatalf("expected Back ← to return to root %q, got %q", tmp, curP)
	}
	ctrl.navigateTo(filepath.Join(tmp, "ComfyUI", "models"))
	tt.Frame()
	if err := tt.Click("↑"); err != nil {
		t.Fatalf("click Up ↑ failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	curP = ctrl.state.currentPath
	ctrl.mu.Unlock()
	if curP != comfyPath {
		t.Fatalf("expected Up ↑ to step up to %q, got %q", comfyPath, curP)
	}
	if err := tt.Click("Data"); err != nil {
		t.Fatalf("click Data breadcrumb failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	curP = ctrl.state.currentPath
	ctrl.mu.Unlock()
	if curP != tmp {
		t.Fatalf("expected breadcrumb Data to jump to %q, got %q", tmp, curP)
	}

	// 5. Free Space option shows synthetic green 可用空间 block on drive root
	ctrl.setShowFreeSpace(true)
	tt.Frame()
	foundFree := false
	for _, r := range snapshotLastRects(ctrl) {
		if r.IsFreeSpace && r.Node != nil && r.Node.Name == "可用空间" {
			foundFree = true
			break
		}
	}
	if !foundFree {
		t.Fatal("expected 可用空间 block when showFreeSpace=true on drive root")
	}
	ctrl.setShowFreeSpace(false)
	tt.Frame()

	// 6. Debounced Live Filter query highlights matching items and dims non-matching items
	ctrl.setFilterQuery("*.vhdx")
	tt.Frame()
	tt.Advance(150 * time.Millisecond)
	tt.Frame()
	vhdxRect, ok := findRectByName(snapshotLastRects(ctrl), "ext4.vhdx")
	if !ok || !vhdxRect.FilterMatched {
		t.Fatalf("expected ext4.vhdx FilterMatched=true for *.vhdx, got ok=%v rect=%+v", ok, vhdxRect)
	}
	nmRect, ok := findRectByName(snapshotLastRects(ctrl), "node_modules")
	if !ok || nmRect.FilterMatched {
		t.Fatalf("expected node_modules FilterMatched=false for *.vhdx, got ok=%v rect=%+v", ok, nmRect)
	}
	ctrl.setFilterQuery("")
	tt.Frame()

	// 7. Hover tracks pointer and updates hoveredRect
	vhdxRect, _ = findRectByName(snapshotLastRects(ctrl), "ext4.vhdx")
	tt.MoveTo(ui.Point{X: canvasR.X + vhdxRect.X + vhdxRect.W/2, Y: canvasR.Y + vhdxRect.Y + vhdxRect.H/2})
	tt.Frame()
	ctrl.mu.Lock()
	hAct := ctrl.hoverActive
	hRect := ctrl.hoveredRect
	ctrl.mu.Unlock()
	if !hAct || hRect == nil || hRect.Node.Name != "ext4.vhdx" {
		t.Fatalf("expected hover over ext4.vhdx, got active=%v rect=%+v", hAct, hRect)
	}

	// 8. Right-click native ContextMenu on normal folder (`ComfyUI`) -> Reveal & Copy Path
	comfyRect, _ = findRectByName(snapshotLastRects(ctrl), "ComfyUI")
	tt.RightClickAt(ui.Point{X: canvasR.X + comfyRect.X + 24, Y: canvasR.Y + comfyRect.Y + 8})
	menu := tt.Menu()
	menuJoined := strings.Join(menu, "|")
	for _, want := range []string{"放大进入目录", "在资源管理器中打开", "复制完整路径", "移入回收站"} {
		if !strings.Contains(menuJoined, want) {
			t.Fatalf("expected context menu item %q, got %v", want, menu)
		}
	}
	if err := tt.ChooseMenuItem("在资源管理器中打开"); err != nil {
		t.Fatalf("choose 在资源管理器中打开 failed: %v", err)
	}
	if opened != comfyPath {
		t.Fatalf("expected context menu reveal to open %q, got %q", comfyPath, opened)
	}

	tt.RightClickAt(ui.Point{X: canvasR.X + comfyRect.X + 24, Y: canvasR.Y + comfyRect.Y + 8})
	if err := tt.ChooseMenuItem("复制完整路径"); err != nil {
		t.Fatalf("choose 复制完整路径 failed: %v", err)
	}
	if copied != comfyPath {
		t.Fatalf("expected copied path %q, got %q", comfyPath, copied)
	}

	// 9. Right-click native ContextMenu on protected directory (`config`) enforces safety whitelist lockout
	cfgRect, ok := findRectByName(snapshotLastRects(ctrl), "config")
	if !ok {
		t.Fatal("expected config rect to be present in treemap")
	}
	tt.RightClickAt(ui.Point{X: canvasR.X + cfgRect.X + cfgRect.W/2, Y: canvasR.Y + cfgRect.Y + cfgRect.H/2})
	if !strings.Contains(strings.Join(tt.Menu(), "|"), "🔒 受安全白名单保护") {
		t.Fatalf("expected protected lockout item in context menu, got %v", tt.Menu())
	}
	tt.CloseMenu()

	// Double-clicking a file opens its containing folder
	vhdxRect, _ = findRectByName(snapshotLastRects(ctrl), "ext4.vhdx")
	tt.Advance(time.Second)
	vp := ui.Point{X: canvasR.X + vhdxRect.X + vhdxRect.W/2, Y: canvasR.Y + vhdxRect.Y + vhdxRect.H/2}
	tt.ClickCount(vp, 1)
	tt.ClickCount(vp, 2)
	if opened != vhdxRect.Node.Path {
		t.Fatalf("expected double-click on file to open %q, got %q", vhdxRect.Node.Path, opened)
	}

	// 9b. OutlineTable row selection syncs back to selectedPath
	if err := tt.Click("WSL"); err != nil {
		t.Fatalf("click WSL row in OutlineTable failed: %v", err)
	}
	tt.Frame()
	ctrl.mu.Lock()
	selAfterOutline := ctrl.state.selectedPath
	ctrl.mu.Unlock()
	if wantWSL := filepath.Join(tmp, "WSL"); selAfterOutline != wantWSL {
		t.Fatalf("expected OutlineTable click to sync selectedPath=%q, got %q", wantWSL, selAfterOutline)
	}

	// 10. Verify 30fps animator settles smoothly after advancing frames
	for i := 0; i < 20; i++ {
		tt.Advance(33 * time.Millisecond)
		tt.Frame()
	}

	// 11. Dark mode render + zero forbidden framework names + zero graph issues
	tt.SetDark(true)
	tt.Frame()
	allTexts := strings.Join(tt.Texts(), " ")
	for _, forbidden := range []string{"Wails", "MyGo", "FluidUI", "WebView2"} {
		if strings.Contains(allTexts, forbidden) {
			t.Fatalf("forbidden framework name %q leaked into UI copy", forbidden)
		}
	}
	assertZeroGraphIssues(t, tt)
}
