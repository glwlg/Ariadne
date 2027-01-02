package diskradar

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestComputeTreemapSquarifiedMath(t *testing.T) {
	nodes := []*Node{
		{Name: "alpha", PhysicalBytes: 600, LogicalBytes: 600, IsDir: true},
		{Name: "beta", PhysicalBytes: 600, LogicalBytes: 600, IsDir: true},
		{Name: "gamma", PhysicalBytes: 400, LogicalBytes: 400},
		{Name: "delta", PhysicalBytes: 300, LogicalBytes: 300},
		{Name: "eps", PhysicalBytes: 200, LogicalBytes: 200},
		{Name: "zeta", PhysicalBytes: 200, LogicalBytes: 200},
		{Name: "eta", PhysicalBytes: 100, LogicalBytes: 100},
		{Name: "cloud.mp4", PhysicalBytes: 0, LogicalBytes: 9000, CloudOnly: true},
	}

	const bx, by, bw, bh float32 = 10, 20, 600, 400
	rects := ComputeTreemap(nodes, bx, by, bw, bh)
	if len(rects) != 7 {
		t.Fatalf("expected 7 physical rects (0B cloud file excluded by default), got %d", len(rects))
	}

	// Verify descending sort order
	for i := 1; i < len(rects); i++ {
		if rects[i].Value > rects[i-1].Value {
			t.Fatalf("rects not sorted descending at %d: %d > %d", i, rects[i].Value, rects[i-1].Value)
		}
	}

	// Verify exact bounding containment, non-overlap, and area conservation
	var totalArea float64
	expectedArea := float64(bw) * float64(bh)
	for i, r := range rects {
		if r.W <= 0 || r.H <= 0 {
			t.Fatalf("rect %d has non-positive dimensions: %+v", i, r)
		}
		if r.X < bx-0.1 || r.Y < by-0.1 || r.X+r.W > bx+bw+0.1 || r.Y+r.H > by+bh+0.1 {
			t.Fatalf("rect %d out of bounds: %+v", i, r)
		}
		totalArea += float64(r.W) * float64(r.H)

		// Pairwise overlap check
		for j := i + 1; j < len(rects); j++ {
			o := rects[j]
			overlapX := math.Min(float64(r.X+r.W), float64(o.X+o.W)) - math.Max(float64(r.X), float64(o.X))
			overlapY := math.Min(float64(r.Y+r.H), float64(o.Y+o.H)) - math.Max(float64(r.Y), float64(o.Y))
			if overlapX > 0.5 && overlapY > 0.5 {
				t.Fatalf("rects %d and %d overlap: %+v vs %+v", i, j, r, o)
			}
		}

		// Classic squarified property: aspect ratio stays reasonable (< 4.5 for balanced weights)
		aspect := math.Max(float64(r.W/r.H), float64(r.H/r.W))
		if aspect > 4.5 {
			t.Fatalf("rect %d (%s) aspect ratio too skinny: %.2f", i, r.Node.Name, aspect)
		}
	}

	if math.Abs(totalArea-expectedArea) > expectedArea*0.01 {
		t.Fatalf("area mismatch: got %.2f expected %.2f", totalArea, expectedArea)
	}

	// Verify logical mode includes the 9000B cloud file first!
	logicalRects := ComputeTreemapWithMetric(nodes, bx, by, bw, bh, MetricLogical, false)
	if len(logicalRects) != 8 || logicalRects[0].Node.Name != "cloud.mp4" {
		t.Fatalf("expected cloud.mp4 first in logical metric mode, got %d rects", len(logicalRects))
	}

	// Verify showCloudPlaceholders makes 0B cloud file visible in physical mode
	withCloud := ComputeTreemapWithMetric(nodes, bx, by, bw, bh, MetricPhysical, true)
	if len(withCloud) != 8 {
		t.Fatalf("expected 8 rects when showCloudPlaceholders=true, got %d", len(withCloud))
	}

	// Verify many 0B cloud placeholders do NOT distort real files' visual area!
	manyNodes := []*Node{
		{Name: "real.bin", PhysicalBytes: 10 * 1024 * 1024 * 1024, LogicalBytes: 10 * 1024 * 1024 * 1024},
	}
	for i := 0; i < 100; i++ {
		manyNodes = append(manyNodes, &Node{
			Name:          "cloud.bin",
			PhysicalBytes: 0,
			LogicalBytes:  1024 * 1024 * 1024,
			CloudOnly:     true,
		})
	}
	manyRects := ComputeTreemapWithMetric(manyNodes, 0, 0, 1000, 500, MetricPhysical, true)
	if len(manyRects) != 101 {
		t.Fatalf("expected 101 rects, got %d", len(manyRects))
	}
	realArea := float64(manyRects[0].W) * float64(manyRects[0].H)
	totalCanvas := 1000.0 * 500.0
	if manyRects[0].Node.Name != "real.bin" || realArea/totalCanvas < 0.92 {
		t.Fatalf("100 0B cloud placeholders distorted real file area: ratio=%.3f (want >=0.92)", realArea/totalCanvas)
	}
}

func TestSafetyWhitelistAndSafeDeleteRefusal(t *testing.T) {
	locked := []string{
		`C:\`,
		`C:\Users\luwei`,
		`C:\Windows\System32`,
		`C:\Program Files\Docker`,
		`C:\Program Files (x86)\Steam`,
		`C:\ProgramData\Package Cache`,
		`C:\Users\luwei\AppData\Roaming\uv`,
		`C:\Users\luwei\AppData\Roaming\uv\python`,
		`C:\Users\luwei\AppData\Local\Microsoft\WinGet`,
		`C:\Users\luwei\AppData\Local\Packages\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe\Settings`,
		`C:\Users\luwei\AppData\Roaming\Fancun`,
		`C:\Users\luwei\.config\git`,
		`C:\Users\luwei\project\config`,
		`C:\Users\luwei\project\config.json`,
		`C:\Users\luwei\project\app.config`,
		`C:\Users\luwei\repo\.git`,
		`C:\Users\luwei\.ssh`,
		`C:\Users\luwei\.gnupg`,
	}

	for _, p := range locked {
		if ok, _ := IsProtectedPath(p); !ok {
			t.Fatalf("expected IsProtectedPath(%q) = true", p)
		}
		if cat, _ := ClassifyDevCache(p, "node_modules", nil, nil); cat != "" {
			t.Fatalf("whitelist must override cache classification for %q, got %q", p, cat)
		}
		if err := SafeDeleteToRecycleBin(p); !errors.Is(err, ErrProtectedPath) {
			t.Fatalf("SafeDeleteToRecycleBin(%q) must refuse with ErrProtectedPath, got %v", p, err)
		}
	}

	// Verify cleanable dev caches are NOT locked and ARE classified
	cleanable := []struct {
		path     string
		name     string
		children []string
		siblings []string
		wantCat  string
	}{
		{`C:\Users\luwei\AppData\Local\uv\cache`, "cache", nil, nil, "uv_cache"},
		{`C:\Users\luwei\cargo\target`, "target", nil, nil, "cargo_target"},
		{`C:\Users\luwei\work\crate\target`, "target", []string{".rustc_info.json"}, []string{"Cargo.toml"}, "cargo_target"},
		{`C:\Users\luwei\work\web\node_modules`, "node_modules", nil, []string{"package.json"}, "node_modules"},
		{`C:\Users\luwei\AppData\Local\Programs\Fancun.previous-20261201`, "Fancun.previous-20261201", nil, nil, "app_backup"},
	}

	for _, tc := range cleanable {
		if ok, reason := IsProtectedPath(tc.path); ok {
			t.Fatalf("path %q should NOT be protected (got reason %q)", tc.path, reason)
		}
		cat, _ := ClassifyDevCache(tc.path, tc.name, tc.children, tc.siblings)
		if cat != tc.wantCat {
			t.Fatalf("ClassifyDevCache(%q) = %q, want %q", tc.path, cat, tc.wantCat)
		}
	}

	// Secondary drives: Program Files / Windows on P:\ or D:\ MUST NOT be falsely locked
	for _, nonSys := range []string{
		`P:\Program Files (x86)\Steam\steamapps\common`,
		`D:\Program Files\MyApp`,
		`P:\ProgramData\Cache`,
	} {
		if ok, reason := IsProtectedPath(nonSys); ok {
			t.Fatalf("secondary drive path %q should NOT be protected (got %q)", nonSys, reason)
		}
	}
	if ok, _ := IsProtectedPath(`P:\$Recycle.Bin`); !ok {
		t.Fatal("volume-wide $Recycle.Bin must remain protected on secondary drives")
	}

	// macOS / Linux system roots MUST be protected
	for _, posixSys := range []string{
		"/System",
		"/System/Library/CoreServices",
		"/Library/Preferences",
		"/usr/local/bin",
		"/etc/hosts",
		"/Applications/Safari.app",
		"/home/luwei",
	} {
		if ok, _ := IsProtectedPath(posixSys); !ok {
			t.Fatalf("expected POSIX system root %q to be protected", posixSys)
		}
	}

	// Build/cache output directories named `config` MUST NOT be falsely locked
	for _, buildCfg := range []string{
		`C:\Users\luwei\work\app\build\config`,
		`C:\Users\luwei\work\app\dist\config`,
		`C:\Users\luwei\work\crate\target\debug\build\pkg\config`,
		`C:\Users\luwei\work\web\node_modules\webpack\config`,
		`/home/luwei/work/app/cmake-build-release/config`,
	} {
		if ok, reason := IsProtectedPath(buildCfg); ok {
			t.Fatalf("build/cache config path %q should NOT be falsely protected (got %q)", buildCfg, reason)
		}
	}
}

func TestStreamingSnapshotsAndLiveRemovalUpdates(t *testing.T) {
	tmp := t.TempDir()
	bigDir := filepath.Join(tmp, "alpha")
	subDir := filepath.Join(tmp, "beta")
	if err := os.MkdirAll(bigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bigFile := filepath.Join(bigDir, "big.bin")
	if err := os.WriteFile(bigFile, make([]byte, 32768), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "small.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService()
	var snapshots int
	res, err := svc.ScanSyncStreaming(context.Background(), tmp, nil, func(snap *ScanResult) {
		if snap != nil && snap.Partial && snap.Tree != nil {
			snapshots++
		}
	})
	if err != nil {
		t.Fatalf("ScanSyncStreaming failed: %v", err)
	}
	if snapshots == 0 {
		t.Fatal("expected >= 1 partial streaming snapshot during scan")
	}
	if res.Partial {
		t.Fatal("final scan result must have Partial=false")
	}

	// Verify live external removal updates tree & totals immediately
	beforePhys := res.TotalPhysical
	beforeFiles := res.TotalFiles
	if !svc.ApplyPathRemoved(bigFile) {
		t.Fatal("expected ApplyPathRemoved(bigFile) = true")
	}
	if res.TotalPhysical != beforePhys-32768 {
		t.Fatalf("expected TotalPhysical=%d, got %d", beforePhys-32768, res.TotalPhysical)
	}
	if res.TotalFiles != beforeFiles-1 {
		t.Fatalf("expected TotalFiles=%d, got %d", beforeFiles-1, res.TotalFiles)
	}
	if FindNodeByPath(res.Tree, bigFile) != nil {
		t.Fatal("expected deleted file removed from tree")
	}

	// Verify live external upsert adds a new file to tree & totals
	newFile := filepath.Join(subDir, "added.bin")
	if err := os.WriteFile(newFile, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if !svc.ApplyPathUpsert(newFile) {
		t.Fatal("expected ApplyPathUpsert(newFile) = true")
	}
	if FindNodeByPath(res.Tree, newFile) == nil {
		t.Fatal("expected newly added file to appear in tree")
	}
}

func TestServiceScanAndDeleteToRecycleBin(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "xdg"))
	tmp := t.TempDir()

	// Create cleanable dev cache + protected config dir
	nm := filepath.Join(tmp, "web", "node_modules", "leftpad")
	cfg := filepath.Join(tmp, "web", "config")
	prev := filepath.Join(tmp, "Fancun.previous-20260401")
	if err := os.MkdirAll(nm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(prev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, "index.js"), make([]byte, 16384), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prev, "old.bin"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService()
	res, err := svc.ScanSync(context.Background(), tmp, nil)
	if err != nil {
		t.Fatalf("ScanSync failed: %v", err)
	}
	if res.TotalFiles != 3 {
		t.Fatalf("expected 3 files, got %d", res.TotalFiles)
	}
	if len(res.DevCaches) != 2 {
		t.Fatalf("expected 2 dev caches (node_modules + previous-*), got %+v", res.DevCaches)
	}

	// Refuses deleting config directory!
	if _, err := svc.DeleteToRecycleBin(cfg); err == nil {
		t.Fatal("expected DeleteToRecycleBin to refuse protected config directory")
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatalf("protected config dir must remain untouched: %v", err)
	}

	// Allows deleting node_modules and updates ReclaimedBytes live!
	nmRoot := filepath.Join(tmp, "web", "node_modules")
	reclaimed, err := svc.DeleteToRecycleBin(nmRoot)
	if err != nil {
		t.Fatalf("expected DeleteToRecycleBin(node_modules) to succeed, got %v", err)
	}
	if reclaimed < 16384 {
		t.Fatalf("expected reclaimed >= 16384, got %d", reclaimed)
	}
	if _, err := os.Stat(nmRoot); !os.IsNotExist(err) {
		t.Fatalf("expected node_modules removed/trashed, stat err=%v", err)
	}
	if svc.LastResult().ReclaimedBytes < 16384 {
		t.Fatalf("expected ReclaimedBytes updated, got %d", svc.LastResult().ReclaimedBytes)
	}

	// Verify breadcrumbs & FindNodeByPath
	webDir := filepath.Join(tmp, "web")
	found := FindNodeByPath(res.Tree, webDir)
	if found == nil || found.Name != "web" {
		t.Fatalf("FindNodeByPath(web) failed: %+v", found)
	}
	crumbs := BuildBreadcrumbs(res.Tree, webDir)
	if len(crumbs) != 2 || crumbs[1].Name != "web" {
		t.Fatalf("BuildBreadcrumbs(web) unexpected: %+v", crumbs)
	}
}

func TestComputeNestedTreemapRecursionExpandFreeSpaceAndFilter(t *testing.T) {
	const (
		mb uint64 = 1024 * 1024
		gb uint64 = 1024 * mb
	)

	flux := &Node{Name: "flux.safetensors", Path: `D:\ComfyUI\models\checkpoints\flux.safetensors`, PhysicalBytes: 24 * gb, LogicalBytes: 24 * gb}
	lora := &Node{Name: "style.safetensors", Path: `D:\ComfyUI\models\checkpoints\style.safetensors`, PhysicalBytes: 6 * gb, LogicalBytes: 6 * gb}
	checkpoints := &Node{
		Name: "checkpoints", Path: `D:\ComfyUI\models\checkpoints`, IsDir: true,
		PhysicalBytes: 30 * gb, LogicalBytes: 30 * gb, FileCount: 2,
		Children: []*Node{flux, lora},
	}
	models := &Node{
		Name: "models", Path: `D:\ComfyUI\models`, IsDir: true,
		PhysicalBytes: 30 * gb, LogicalBytes: 30 * gb, FileCount: 2, DirCount: 1,
		Children: []*Node{checkpoints},
	}
	comfy := &Node{
		Name: "ComfyUI", Path: `D:\ComfyUI`, IsDir: true,
		PhysicalBytes: 30 * gb, LogicalBytes: 30 * gb, FileCount: 2, DirCount: 2,
		Children: []*Node{models},
	}

	vhdx := &Node{Name: "ext4.vhdx", Path: `D:\WSL\ext4.vhdx`, PhysicalBytes: 18 * gb, LogicalBytes: 128 * gb, Sparse: true}
	wsl := &Node{
		Name: "WSL", Path: `D:\WSL`, IsDir: true,
		PhysicalBytes: 18 * gb, LogicalBytes: 128 * gb, FileCount: 1,
		Children: []*Node{vhdx},
	}

	cloud := &Node{Name: "backup.mp4", Path: `D:\Cloud\backup.mp4`, PhysicalBytes: 0, LogicalBytes: 40 * gb, CloudOnly: true}
	root := &Node{
		Name: "D:\\", Path: `D:\`, IsDir: true,
		PhysicalBytes: 48 * gb, LogicalBytes: 198 * gb,
		Children: []*Node{comfy, wsl, cloud},
	}

	// 1. MaxDepth=1: depth-0 folders expand, depth-1 folder (`models`) stays collapsed.
	rects := ComputeNestedTreemap(root, 0, 0, 1000, 600, NestedTreemapOptions{
		Metric:   MetricPhysical,
		MaxDepth: 1,
	})
	if len(rects) == 0 {
		t.Fatal("expected non-empty nested treemap rects")
	}

	var comfyIdx, modelsIdx, checkpointsIdx int = -1, -1, -1
	for i, r := range rects {
		switch r.Node.Name {
		case "ComfyUI":
			comfyIdx = i
		case "models":
			modelsIdx = i
		case "checkpoints":
			checkpointsIdx = i
		}
	}
	if comfyIdx < 0 || modelsIdx < 0 {
		t.Fatalf("expected ComfyUI and models in rects, got %d rects", len(rects))
	}
	if comfyIdx >= modelsIdx {
		t.Fatalf("expected painter order (parent before child): comfyIdx=%d modelsIdx=%d", comfyIdx, modelsIdx)
	}
	if !rects[comfyIdx].Expanded || rects[comfyIdx].HeaderH != 24 {
		t.Fatalf("expected ComfyUI expanded with HeaderH=24, got %+v", rects[comfyIdx])
	}
	if !rects[modelsIdx].Collapsed || rects[modelsIdx].Expanded {
		t.Fatalf("expected depth-1 models collapsed at MaxDepth=1, got %+v", rects[modelsIdx])
	}
	if checkpointsIdx != -1 {
		t.Fatalf("expected checkpoints NOT rendered while models is collapsed")
	}
	// Verify child sits inside parent's inner area (x+5, y+24, w-10, h-29)
	pr := rects[comfyIdx]
	cr := rects[modelsIdx]
	if cr.X < pr.X+4.9 || cr.Y < pr.Y+23.9 || cr.X+cr.W > pr.X+pr.W-4.9 || cr.Y+cr.H > pr.Y+pr.H-4.9 {
		t.Fatalf("child rect %+v escaped parent inner box %+v", cr, pr)
	}

	// 2. ExpandedDepth grants in-place depth to `models` so `checkpoints` renders inside it!
	expanded := ComputeNestedTreemap(root, 0, 0, 1000, 600, NestedTreemapOptions{
		Metric:        MetricPhysical,
		MaxDepth:      1,
		ExpandedDepth: map[string]int{`D:\ComfyUI\models`: 1},
	})
	foundModelsExpanded := false
	foundCheckpoints := false
	for _, r := range expanded {
		if r.Node.Name == "models" && r.Expanded && !r.Collapsed && r.HeaderH == 24 {
			foundModelsExpanded = true
		}
		if r.Node.Name == "checkpoints" && r.Depth == 2 {
			foundCheckpoints = true
		}
	}
	if !foundModelsExpanded || !foundCheckpoints {
		t.Fatalf("expected ExpandedDepth to expand models in-place (modelsExpanded=%v checkpoints=%v)", foundModelsExpanded, foundCheckpoints)
	}

	// 3. FreeSpaceBytes adds synthetic "可用空间" block at depth 0
	withFree := ComputeNestedTreemap(root, 0, 0, 1000, 600, NestedTreemapOptions{
		Metric:         MetricPhysical,
		MaxDepth:       2,
		FreeSpaceBytes: 20 * gb,
	})
	foundFree := false
	for _, r := range withFree {
		if r.IsFreeSpace && r.Node.Name == "可用空间" && r.Depth == 0 && r.Value == 20*gb {
			foundFree = true
		}
	}
	if !foundFree {
		t.Fatal("expected FreeSpaceBytes to emit synthetic 可用空间 block at depth 0")
	}

	// 4. FilterQuery marks matching branches and dims non-matching branches
	filtered := ComputeNestedTreemap(root, 0, 0, 1000, 600, NestedTreemapOptions{
		Metric:      MetricPhysical,
		MaxDepth:    3,
		FilterQuery: "*.vhdx",
	})
	vhdxMatched, wslMatched, comfyMatched := false, false, true
	for _, r := range filtered {
		switch r.Node.Name {
		case "ext4.vhdx":
			vhdxMatched = r.FilterMatched
		case "WSL":
			wslMatched = r.FilterMatched
		case "ComfyUI":
			comfyMatched = r.FilterMatched
		}
	}
	if !vhdxMatched || !wslMatched || comfyMatched {
		t.Fatalf("unexpected filter match flags: vhdx=%v wsl=%v comfy=%v", vhdxMatched, wslMatched, comfyMatched)
	}
}

func TestMatchesFilter(t *testing.T) {
	const (
		kb uint64 = 1024
		mb uint64 = 1024 * kb
		gb uint64 = 1024 * mb
	)

	vhdx := &Node{Name: "ext4.VHDX", Path: `C:\WSL\Ubuntu\ext4.VHDX`, PhysicalBytes: 12 * gb}
	smallLog := &Node{Name: "debug.log", Path: `C:\App\logs\debug.log`, PhysicalBytes: 600 * kb}
	nm := &Node{Name: "node_modules", Path: `C:\Web\node_modules`, IsDir: true, PhysicalBytes: 250 * mb, FileCount: 4200}
	synth := &Node{Name: "其他小文件 (500 项)", Path: `C:\Web`, IsDir: false, Synthetic: true, PhysicalBytes: 250 * mb, FileCount: 500}
	wslDir := &Node{Name: "WSL", Path: `C:\WSL`, IsDir: true, PhysicalBytes: 12 * gb, Children: []*Node{vhdx}}
	appDir := &Node{Name: "App", Path: `C:\App`, IsDir: true, PhysicalBytes: 600 * kb, Children: []*Node{smallLog}}

	cases := []struct {
		name  string
		node  *Node
		query string
		want  bool
	}{
		{"empty query", smallLog, "", true},
		{"glob match case insensitive", vhdx, "*.vhdx", true},
		{"glob mismatch", smallLog, "*.vhdx", false},
		{"folder matches via descendant glob", wslDir, "*.vhdx", true},
		{"folder mismatch via descendant glob", appDir, "*.vhdx", false},
		{"size >100mb file", vhdx, ">100mb", true},
		{"size >100mb pruned depth-capped dir does not falsely match", nm, ">100mb", false},
		{"size >100mb synthetic small-files bucket does not falsely match", synth, ">100mb", false},
		{"size >100mb small file", smallLog, ">100mb", false},
		{"size >500kb small file", smallLog, ">500kb", true},
		{"size <10mb small file", smallLog, "<10mb", true},
		{"size <10mb folder with small child", appDir, "<10mb", true},
		{"size >1gb dir with big child", wslDir, ">1gb", true},
		{"size >1gb dir with only small child", appDir, ">1gb", false},
		{"substring name case-insensitive", nm, "NODE_MOD", true},
		{"substring path case-insensitive", vhdx, "ubuntu", true},
		{"compound glob and size pass", vhdx, "*.vhdx >1gb", true},
		{"compound glob and size fail", vhdx, "*.vhdx <1gb", false},
	}

	for _, tc := range cases {
		if got := MatchesFilter(tc.node, tc.query); got != tc.want {
			t.Errorf("%s: MatchesFilter(%s, %q) = %v, want %v", tc.name, tc.node.Name, tc.query, got, tc.want)
		}
	}
}
