package netmon

import (
	"encoding/csv"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/filesearch"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/networkmonitor"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

const (
	pollInterval      = time.Second
	maxIconCacheItems = 128
	historyCapacity   = 60
	iconQueueCapacity = 64
)

var (
	netDownColor = s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
	netUpColor   = s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
)

type Deps struct {
	Monitor     *networkmonitor.Service
	FileSearch  *filesearch.Service
	OpenMini    func() bool
	CloseMini   func() bool
	MiniVisible func() bool
}

type sortField string

const (
	sortDown  sortField = "down"
	sortUp    sortField = "up"
	sortTotal sortField = "total"
	sortName  sortField = "name"
	sortPID   sortField = "pid"
	sortConns sortField = "conns"
)

type processRow struct {
	Key           string
	PID           uint32
	Name          string
	Path          string
	IconURL       string
	IconKey       string
	DownRate      float64
	UpRate        float64
	BytesReceived uint64
	BytesSent     uint64
	TotalBytes    uint64
	ConnectionCnt int
	Connections   []networkmonitor.ProcessConnection
}

type connectionRow struct {
	Key           string
	Protocol      string
	LocalAddress  string
	RemoteAddress string
	DownRate      float64
	UpRate        float64
}

type adapterRow struct {
	Key         string
	Name        string
	Description string
	Operational bool
	LinkText    string
	DownRate    float64
	UpRate      float64
	TotalBytes  uint64
}

type historyPoint struct {
	at   time.Time
	down float64
	up   float64
}

// throughputRing is a fixed-capacity ring buffer for live Rx/Tx history samples.
type throughputRing struct {
	buf   [historyCapacity]historyPoint
	head  int
	count int
}

func (r *throughputRing) Push(at time.Time, down, up float64) {
	if down < 0 {
		down = 0
	}
	if up < 0 {
		up = 0
	}
	idx := (r.head + r.count) % historyCapacity
	if r.count == historyCapacity {
		r.buf[r.head] = historyPoint{at: at, down: down, up: up}
		r.head = (r.head + 1) % historyCapacity
		return
	}
	r.buf[idx] = historyPoint{at: at, down: down, up: up}
	r.count++
}

func (r *throughputRing) Snapshot() []historyPoint {
	if r.count == 0 {
		return nil
	}
	out := make([]historyPoint, r.count)
	for i := 0; i < r.count; i++ {
		out[i] = r.buf[(r.head+i)%historyCapacity]
	}
	return out
}

type iconDecodeReq struct {
	key     string
	iconURL string
	path    string
}

type modelSnapshot struct {
	rawProcs     []networkmonitor.ProcessTraffic
	adapters     []networkmonitor.AdapterTraffic
	hist         []historyPoint
	iconRev      uint64
	downSpeed    string
	upSpeed      string
	totalTraffic string
	activeProcs  string
	statusBadge  string
	statusTone   mygoui.TagColor
	liveOK       bool
	hasSampled   bool
	miniOpen     bool
}

type viewSignals struct {
	rawProcs           *ui.Signal[[]networkmonitor.ProcessTraffic]
	adapters           *ui.Signal[[]networkmonitor.AdapterTraffic]
	hist               *ui.Signal[[]historyPoint]
	query              *ui.Signal[string]
	sortOrder          *ui.Signal[ui.SortOrder]
	selectedKey        *ui.Signal[string]
	iconRev            *ui.Signal[uint64]
	downSpeed          *ui.Signal[string]
	upSpeed            *ui.Signal[string]
	totalTraffic       *ui.Signal[string]
	activeProcs        *ui.Signal[string]
	statusBadge        *ui.Signal[string]
	statusTone         *ui.Signal[mygoui.TagColor]
	liveOK             *ui.Signal[bool]
	hasSampled         *ui.Signal[bool]
	miniOpen           *ui.Signal[bool]
	inspectorHeight    *ui.Signal[float32]
	inspectorCollapsed *ui.Signal[bool]
	inspectorTab       *ui.Signal[int]
}

type controller struct {
	deps Deps

	mu              sync.Mutex
	win             *mygo.Window
	uiCtx           *ui.Context
	sigs            *viewSignals
	inFlight        bool
	started         bool
	stopped         bool
	stopOnce        sync.Once
	stopCh          chan struct{}
	lastNotifiedErr string
	ring            throughputRing
	state           modelSnapshot

	// Mirror of last sort order for synchronous inspection in tests
	sortOrder ui.SortOrder

	// Off-UI-thread icon decoder state
	icons       *mygoui.BitmapCache
	iconMu      sync.Mutex
	iconPending map[string]struct{}
	iconQueue   chan iconDecodeReq

	// Optional export hook for tests
	exportCSVHook func(csvData string)

	toasts mygoui.ToastQueue
}

// NewView builds the retained mygo 1.0 process network monitor view.
func NewView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	ctrl := newController(deps)
	content = ui.View(ctrl.render)
	bindWindow = func(w *mygo.Window) {
		ctrl.mu.Lock()
		if ctrl.stopped {
			ctrl.mu.Unlock()
			return
		}
		ctrl.win = w
		ctrl.mu.Unlock()
		ctrl.startPolling()
		ctrl.refresh()
	}
	refresh = ctrl.refresh
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:        deps,
		stopCh:      make(chan struct{}),
		icons:       mygoui.NewBitmapCache(maxIconCacheItems),
		iconPending: make(map[string]struct{}),
		iconQueue:   make(chan iconDecodeReq, iconQueueCapacity),
		sortOrder:   ui.SortOrder{Column: string(sortDown), Descending: true},
		state: modelSnapshot{
			downSpeed:    "0 B/s",
			upSpeed:      "0 B/s",
			totalTraffic: "↓ 0 B  ↑ 0 B",
			activeProcs:  "0 个 · 0 连接",
			statusBadge:  "实时监控",
			statusTone:   mygoui.TagSuccess,
			liveOK:       true,
		},
	}
	c.startIconWorker()
	c.syncMiniState()
	return c
}

// notifyUI schedules a UI-thread signal sync from mutex-protected state.
// Signals are strictly confined to the UI thread so background goroutines never race with the reactive graph.
func (c *controller) notifyUI() {
	c.mu.Lock()
	if c.stopped || c.uiCtx == nil || c.sigs == nil {
		c.mu.Unlock()
		return
	}
	ctx := c.uiCtx
	sigs := c.sigs
	c.mu.Unlock()

	ctx.Post(func() {
		c.mu.Lock()
		if c.stopped || c.sigs != sigs {
			c.mu.Unlock()
			return
		}
		snap := c.state
		c.mu.Unlock()

		sigs.rawProcs.Set(snap.rawProcs)
		sigs.adapters.Set(snap.adapters)
		sigs.hist.Set(snap.hist)
		sigs.iconRev.Set(snap.iconRev)
		sigs.downSpeed.Set(snap.downSpeed)
		sigs.upSpeed.Set(snap.upSpeed)
		sigs.totalTraffic.Set(snap.totalTraffic)
		sigs.activeProcs.Set(snap.activeProcs)
		sigs.statusBadge.Set(snap.statusBadge)
		sigs.statusTone.Set(snap.statusTone)
		sigs.liveOK.Set(snap.liveOK)
		sigs.hasSampled.Set(snap.hasSampled)
		sigs.miniOpen.Set(snap.miniOpen)
	})
}

func (c *controller) startIconWorker() {
	stopCh := c.stopCh
	queue := c.iconQueue
	go func() {
		for {
			select {
			case <-stopCh:
				return
			case req := <-queue:
				bmp := c.decodeIconOffThread(req.iconURL, req.path)
				c.iconMu.Lock()
				delete(c.iconPending, req.key)
				c.iconMu.Unlock()
				if bmp != nil {
					c.icons.Set(req.key, bmp)
					c.mu.Lock()
					if !c.stopped {
						c.state.iconRev++
					}
					c.mu.Unlock()
					c.notifyUI()
				}
			}
		}
	}()
}

func (c *controller) startPolling() {
	c.mu.Lock()
	if c.started || c.stopped {
		c.mu.Unlock()
		return
	}
	c.started = true
	stopCh := c.stopCh
	c.mu.Unlock()

	go func() {
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				c.sampleAsync()
			}
		}
	}()
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.stopped = true
	c.win = nil
	c.uiCtx = nil
	c.sigs = nil
	c.mu.Unlock()

	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	if c.icons != nil {
		c.icons.Clear()
	}
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	return w
}

func (c *controller) refresh() {
	c.syncMiniState()
	c.sampleAsync()
}

func (c *controller) sampleAsync() {
	c.mu.Lock()
	if c.inFlight || c.stopped {
		c.mu.Unlock()
		return
	}
	c.inFlight = true
	monitor := c.deps.Monitor
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			c.inFlight = false
			c.mu.Unlock()
		}()

		if monitor == nil {
			c.mu.Lock()
			if c.stopped {
				c.mu.Unlock()
				return
			}
			c.state.statusBadge = "监控未连接"
			c.state.statusTone = mygoui.TagError
			c.state.liveOK = false
			c.state.rawProcs = nil
			c.state.adapters = nil
			notify := c.lastNotifiedErr != "nil-monitor"
			c.lastNotifiedErr = "nil-monitor"
			w := c.win
			c.mu.Unlock()
			c.notifyUI()
			if notify {
				c.toasts.Error(w, "网络监控服务未初始化")
			}
			return
		}

		procSnap := monitor.ProcessSnapshot()
		trafficSnap := monitor.Snapshot()
		c.applySnapshotWithAdapters(procSnap, trafficSnap.Adapters)
	}()
}

func (c *controller) applySnapshot(snap networkmonitor.ProcessTrafficSnapshot) {
	c.applySnapshotWithAdapters(snap, nil)
}

func (c *controller) applySnapshotWithAdapters(
	snap networkmonitor.ProcessTrafficSnapshot,
	adapters []networkmonitor.AdapterTraffic,
) {
	var totalRx, totalTx uint64
	for _, p := range snap.Processes {
		totalRx += p.BytesReceived
		totalTx += p.BytesSent
	}

	sampleAt := time.Now()
	if snap.TimestampUnix > 0 {
		sampleAt = time.Unix(snap.TimestampUnix, 0)
	}

	procsCopy := append([]networkmonitor.ProcessTraffic(nil), snap.Processes...)
	var adaptersCopy []networkmonitor.AdapterTraffic
	if adapters != nil {
		adaptersCopy = append([]networkmonitor.AdapterTraffic(nil), adapters...)
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.ring.Push(sampleAt, snap.DownloadBytesPerSecond, snap.UploadBytesPerSecond)
	c.state.rawProcs = procsCopy
	if adaptersCopy != nil {
		c.state.adapters = adaptersCopy
	}
	c.state.hist = c.ring.Snapshot()
	c.state.downSpeed = mygoui.FormatRate(snap.DownloadBytesPerSecond)
	c.state.upSpeed = mygoui.FormatRate(snap.UploadBytesPerSecond)
	c.state.totalTraffic = fmt.Sprintf("↓ %s  ↑ %s", mygoui.FormatBytes(int64(totalRx)), mygoui.FormatBytes(int64(totalTx)))
	c.state.activeProcs = fmt.Sprintf("%d 个 · %d 连接", snap.ProcessCount, snap.ConnectionCount)
	c.state.hasSampled = true

	var toastErr string
	if snap.LastError != "" {
		c.state.statusBadge = "采样异常"
		c.state.statusTone = mygoui.TagWarning
		c.state.liveOK = false
		if c.lastNotifiedErr != snap.LastError {
			c.lastNotifiedErr = snap.LastError
			toastErr = "采样提示：" + snap.LastError
		}
	} else {
		c.state.statusBadge = "实时监控"
		c.state.statusTone = mygoui.TagSuccess
		c.state.liveOK = true
		c.lastNotifiedErr = ""
	}
	w := c.win
	c.mu.Unlock()

	for _, p := range procsCopy {
		c.enqueueIconDecode(p.IconURL, p.Path)
	}

	c.syncMiniState()
	c.notifyUI()
	if toastErr != "" {
		c.toasts.Warning(w, toastErr)
	}
}

func (c *controller) toggleSort(sigs *viewSignals, field sortField) {
	cur := sigs.sortOrder.Peek()
	var next ui.SortOrder
	if cur.Column == string(field) {
		next = ui.SortOrder{Column: string(field), Descending: !cur.Descending}
	} else {
		next = ui.SortOrder{Column: string(field), Descending: field != sortName}
	}
	c.mu.Lock()
	c.sortOrder = next
	c.mu.Unlock()
	sigs.sortOrder.Set(next)
}

func (c *controller) toggleMini() {
	visible := c.deps.MiniVisible != nil && c.deps.MiniVisible()
	win := c.window()
	if visible {
		if c.deps.CloseMini != nil && c.deps.CloseMini() {
			c.toasts.Info(win, "已关闭网络迷你浮窗")
		}
	} else {
		if c.deps.OpenMini != nil && c.deps.OpenMini() {
			c.toasts.Success(win, "已打开网络迷你浮窗")
		}
	}
	c.syncMiniState()
	c.notifyUI()
}

func (c *controller) syncMiniState() {
	open := c.deps.MiniVisible != nil && c.deps.MiniVisible()
	c.mu.Lock()
	c.state.miniOpen = open
	c.mu.Unlock()
}

func (c *controller) isMiniOpen() bool {
	c.mu.Lock()
	open := c.state.miniOpen
	c.mu.Unlock()
	return open
}

func (c *controller) currentSortOrder() ui.SortOrder {
	c.mu.Lock()
	ord := c.sortOrder
	c.mu.Unlock()
	return ord
}

func iconCacheKey(iconURL, path string) string {
	if iconURL != "" {
		return iconURL
	}
	return path
}

func (c *controller) enqueueIconDecode(iconURL, path string) {
	key := iconCacheKey(iconURL, path)
	if key == "" {
		return
	}
	if _, ok := c.icons.Get(key); ok {
		return
	}
	c.iconMu.Lock()
	if _, busy := c.iconPending[key]; busy {
		c.iconMu.Unlock()
		return
	}
	c.iconPending[key] = struct{}{}
	c.iconMu.Unlock()

	select {
	case c.iconQueue <- iconDecodeReq{key: key, iconURL: iconURL, path: path}:
	default:
		c.iconMu.Lock()
		delete(c.iconPending, key)
		c.iconMu.Unlock()
	}
}

// resolveIcon decodes a process icon off the UI thread (used by background worker & tests).
func (c *controller) resolveIcon(row processRow) *ui.Bitmap {
	key := iconCacheKey(row.IconURL, row.Path)
	if key == "" {
		return nil
	}
	if bmp, ok := c.icons.Get(key); ok {
		return bmp
	}
	bmp := c.decodeIconOffThread(row.IconURL, row.Path)
	if bmp != nil {
		c.icons.Set(key, bmp)
	}
	return bmp
}

func (c *controller) decodeIconOffThread(iconURL, path string) *ui.Bitmap {
	if iconURL != "" {
		if bmp := mygoui.DecodeDataURLBitmap(iconURL); bmp != nil {
			return bmp
		}
	}
	if c.deps.FileSearch != nil && path != "" {
		if asset := c.deps.FileSearch.ResolveFileIcon(path); asset != nil && asset.CacheKey != "" {
			if pngBytes, ok := c.deps.FileSearch.ResolveFileIconPNG(asset.CacheKey); ok && len(pngBytes) > 0 {
				if bmp := mygoui.DecodeImageBytes(pngBytes); bmp != nil {
					return bmp
				}
			}
		}
	}
	return nil
}

func (c *controller) copyText(text, label string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	c.mu.Lock()
	ctx := c.uiCtx
	w := c.win
	c.mu.Unlock()
	if ctx != nil {
		ctx.WriteClipboard(text)
		c.toasts.Success(w, "已复制"+label)
		return
	}
	if mygo.App.IsReady() {
		mygo.Clipboard.WriteText(text)
		c.toasts.Success(w, "已复制"+label)
	}
}

func (c *controller) revealPath(path string) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		c.toasts.Warning(c.window(), "该进程无可用文件路径")
		return
	}
	if mygo.App.IsReady() {
		mygo.Shell.ShowItemInFolder(clean)
		return
	}
	c.toasts.Info(c.window(), "路径："+clean)
}

func (c *controller) exportCSV(rows []processRow) {
	csvData := formatProcessesCSV(rows)
	if c.exportCSVHook != nil {
		c.exportCSVHook(csvData)
		c.toasts.Success(c.window(), fmt.Sprintf("已导出 %d 条进程网络记录", len(rows)))
		return
	}
	if mygo.App.IsReady() {
		win := c.window()
		go func() {
			dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       "导出进程网络监控 CSV",
				DefaultPath: fmt.Sprintf("netmon-%s.csv", time.Now().Format("20060102-150405")),
				Filters:     []mygo.FileFilter{{Name: "CSV 表格", Extensions: []string{"csv"}}},
			})
			if err != nil || strings.TrimSpace(dest) == "" {
				return
			}
			if writeErr := os.WriteFile(dest, []byte("\xEF\xBB\xBF"+csvData), 0o644); writeErr != nil {
				c.toasts.Error(win, "导出 CSV 失败："+writeErr.Error())
				return
			}
			c.toasts.Success(win, fmt.Sprintf("已导出 %d 条记录至 CSV", len(rows)))
		}()
		return
	}
	c.copyText(csvData, " CSV 数据")
}

func formatProcessesCSV(rows []processRow) string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"进程名", "PID", "路径", "连接数", "下载速率(B/s)", "上传速率(B/s)", "累计接收(B)", "累计发送(B)"})
	for _, r := range rows {
		_ = w.Write([]string{
			r.Name,
			strconv.FormatUint(uint64(r.PID), 10),
			r.Path,
			strconv.Itoa(r.ConnectionCnt),
			strconv.FormatFloat(r.DownRate, 'f', 1, 64),
			strconv.FormatFloat(r.UpRate, 'f', 1, 64),
			strconv.FormatUint(r.BytesReceived, 10),
			strconv.FormatUint(r.BytesSent, 10),
		})
	}
	w.Flush()
	return b.String()
}

func (c *controller) render() {
	mygoui.ApplyPreset(mygoui.PresetSlate)
	ctx := ui.Current()

	c.mu.Lock()
	initSnap := c.state
	initSort := c.sortOrder
	sigs := &viewSignals{
		rawProcs:           ui.NewSignalFunc(initSnap.rawProcs, nil),
		adapters:           ui.NewSignalFunc(initSnap.adapters, nil),
		hist:               ui.NewSignalFunc(initSnap.hist, nil),
		query:              ui.NewSignal(""),
		sortOrder:          ui.NewSignal(initSort),
		selectedKey:        ui.NewSignal(""),
		iconRev:            ui.NewSignal(initSnap.iconRev),
		downSpeed:          ui.NewSignal(initSnap.downSpeed),
		upSpeed:            ui.NewSignal(initSnap.upSpeed),
		totalTraffic:       ui.NewSignal(initSnap.totalTraffic),
		activeProcs:        ui.NewSignal(initSnap.activeProcs),
		statusBadge:        ui.NewSignal(initSnap.statusBadge),
		statusTone:         ui.NewSignal(initSnap.statusTone),
		liveOK:             ui.NewSignal(initSnap.liveOK),
		hasSampled:         ui.NewSignal(initSnap.hasSampled),
		miniOpen:           ui.NewSignal(initSnap.miniOpen),
		inspectorHeight:    ui.NewSignal[float32](190),
		inspectorCollapsed: ui.NewSignal(false),
		inspectorTab:       ui.NewSignal(0),
	}
	c.uiCtx = ctx
	c.sigs = sigs
	c.mu.Unlock()

	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.uiCtx == ctx {
			c.uiCtx = nil
		}
		if c.sigs == sigs {
			c.sigs = nil
		}
		c.mu.Unlock()
	})

	// Keep sortOrder mirrored onto controller when table column headers change it
	ui.Watch(sigs.sortOrder.Get, func(ord, _ ui.SortOrder) {
		c.mu.Lock()
		c.sortOrder = ord
		c.mu.Unlock()
	})

	filteredRows := ui.NewMemoFunc(func() []processRow {
		procs := sigs.rawProcs.Get()
		query := sigs.query.Get()
		order := sigs.sortOrder.Get()
		return filterAndSortProcesses(procs, query, sortField(order.Column), order.Descending)
	}, nil)

	maxRateMemo := ui.NewMemo(func() float64 {
		rows := filteredRows.Get()
		peak := 1024.0
		for _, r := range rows {
			if sum := r.DownRate + r.UpRate; sum > peak {
				peak = sum
			}
		}
		return peak
	})

	selectedProcMemo := ui.NewMemoFunc(func() *processRow {
		rows := filteredRows.Get()
		if len(rows) == 0 {
			return nil
		}
		sel := sigs.selectedKey.Get()
		if sel != "" {
			for i := range rows {
				if rows[i].Key == sel {
					cp := rows[i]
					return &cp
				}
			}
		}
		cp := rows[0]
		return &cp
	}, nil)

	connRowsMemo := ui.NewMemoFunc(func() []connectionRow {
		proc := selectedProcMemo.Get()
		if proc == nil || len(proc.Connections) == 0 {
			return nil
		}
		out := make([]connectionRow, 0, len(proc.Connections))
		for i, cn := range proc.Connections {
			proto := cn.Protocol
			if proto == "" {
				proto = "TCP"
			}
			remote := cn.RemoteAddress
			if remote == "" {
				remote = "*"
			}
			out = append(out, connectionRow{
				Key:           fmt.Sprintf("%d:%s:%s:%s", i, proto, cn.LocalAddress, remote),
				Protocol:      proto,
				LocalAddress:  cn.LocalAddress,
				RemoteAddress: remote,
				DownRate:      cn.DownloadBytesPerSecond,
				UpRate:        cn.UploadBytesPerSecond,
			})
		}
		return out
	}, nil)

	adapterRowsMemo := ui.NewMemoFunc(func() []adapterRow {
		adapters := sigs.adapters.Get()
		if len(adapters) == 0 {
			return nil
		}
		out := make([]adapterRow, 0, len(adapters))
		for _, ad := range adapters {
			name := strings.TrimSpace(ad.Alias)
			if name == "" {
				name = strings.TrimSpace(ad.Name)
			}
			if name == "" {
				name = fmt.Sprintf("网卡 #%d", ad.InterfaceIndex)
			}
			link := formatLinkSpeed(max(ad.ReceiveLinkBitsPerSec, ad.TransmitLinkBitsPerSec))
			out = append(out, adapterRow{
				Key:         fmt.Sprintf("%d:%s", ad.InterfaceIndex, name),
				Name:        name,
				Description: ad.Description,
				Operational: ad.Operational,
				LinkText:    link,
				DownRate:    ad.DownloadBytesPerSecond,
				UpRate:      ad.UploadBytesPerSecond,
				TotalBytes:  ad.BytesReceived + ad.BytesSent,
			})
		}
		return out
	}, nil)

	footerMemo := ui.NewMemo(func() string {
		if !sigs.hasSampled.Get() {
			return "1s 自动刷新 · 等待首次采样"
		}
		rows := filteredRows.Get()
		raw := sigs.rawProcs.Get()
		return fmt.Sprintf("1s 自动刷新 · 显示 %d / %d 个进程", len(rows), len(raw))
	})

	emptyMsgMemo := ui.NewMemo(func() string {
		if !sigs.hasSampled.Get() && sigs.liveOK.Get() {
			return "正在读取进程网络活动..."
		}
		if !sigs.liveOK.Get() && sigs.statusBadge.Get() == "监控未连接" {
			return "网络监控服务不可用"
		}
		if strings.TrimSpace(sigs.query.Get()) != "" {
			return "没有匹配的进程或 PID"
		}
		return "当前没有活跃的网络进程"
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		mygoui.PageHeader("进程网络监控", "各进程实时 TCP / UDP 上下行速率与流量统计 · 1s 刷新", func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				mygoui.PulseDot(s.Palette.Success, sigs.liveOK)
				ui.Dynamic(func() {
					mygoui.Tag(sigs.statusBadge.Get(), sigs.statusTone.Get())
				})
			})
			mygoui.Button("刷新", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.RefreshCw(),
				OnClick: c.refresh,
			})
			ui.ButtonBase().OnClick(func() {
				c.toggleMini()
				sigs.miniOpen.Set(c.isMiniOpen())
			}).Style(
				s.Padding(4, 9),
				s.Gap(5),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.FontSize(12),
				s.FontWeight(s.Medium),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					if sigs.miniOpen.Get() {
						return s.Of(
							s.Background(s.Palette.Accent.Alpha(0.14)),
							s.BorderColor(s.Palette.Accent.Alpha(0.4)),
							s.TextColor(s.Palette.Accent),
						)
					}
					return s.Of(
						s.Background(s.Palette.Surface),
						s.BorderColor(s.Palette.Border),
						s.TextColor(s.Palette.Text),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
					)
				}),
			).Children(func() {
				ui.Text(func() string {
					if sigs.miniOpen.Get() {
						return "关闭迷你浮窗"
					}
					return "打开迷你浮窗"
				}).Style(s.NoWrap(true))
			})
		})
		mygoui.DividerH()

		ui.Column().Style(
			s.Padding(12, 18),
			s.Gap(10),
			s.Grow(1),
			s.MinHeight(0),
			s.AlignSelf(s.Stretch),
		).Children(func() {
			// Summary KPI strip
			ui.Row().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				mygoui.StatCard("下载速度", sigs.downSpeed)
				mygoui.StatCard("上传速度", sigs.upSpeed)
				mygoui.StatCard("累计流量", sigs.totalTraffic)
				mygoui.StatCard("活跃进程", sigs.activeProcs)
			})

			// Interactive ui/chart.Plot live throughput chart (60s ring buffer)
			c.renderThroughputChart(sigs)

			// Search + Sort + Inspector Toggle Toolbar
			c.renderToolbar(sigs, filteredRows)

			// Resizable SplitVertical: Process Table (top) + Collapsible Connection/Adapter Inspector (bottom)
			ui.SplitVertical(
				sigs.inspectorHeight,
				func() {
					c.renderProcessTable(sigs, filteredRows, maxRateMemo, emptyMsgMemo)
				},
				func() {
					c.renderInspectorPane(sigs, selectedProcMemo, connRowsMemo, adapterRowsMemo)
				},
			).
				Second().
				Collapsed(sigs.inspectorCollapsed).
				Limits(ui.SplitLimits{FirstMin: 160, SecondMin: 116, SecondMax: 340}).
				Reset(190).
				Gap(8).
				Label("进程列表与详情面板分隔条").
				Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch))
		})

		mygoui.DividerH()
		ui.Row().Style(
			s.Padding(7, 18),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(footerMemo).Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Text("TCP / UDP · IPv4 / IPv6").Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
				s.NoWrap(true),
			)
		})

		c.toasts.Bind()
	})
}

func (c *controller) renderThroughputChart(sigs *viewSignals) {
	xsMemo := ui.NewMemoFunc(func() []float32 {
		pts := sigs.hist.Get()
		n := len(pts)
		if n < 2 {
			return nil
		}
		xs := make([]float32, n)
		step := float32(1) / float32(n-1)
		for i := range xs {
			xs[i] = float32(i) * step
		}
		return xs
	}, nil)

	yScale := chart.AnimateLinear(func() chart.Linear {
		pts := sigs.hist.Get()
		peak := 16 * 1024.0
		for _, pt := range pts {
			if pt.down > peak {
				peak = pt.down
			}
			if pt.up > peak {
				peak = pt.up
			}
		}
		sc := chart.NewLinear(0, peak*1.12).Nice(3)
		sc.Clamp = true
		sc.Format = func(v float64) string {
			return mygoui.FormatRate(v)
		}
		return sc
	}, ui.Smooth)

	hoverIdx := ui.NewSignal(-1)

	ui.Column().Style(
		s.Gap(4),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Padding(0, 2)).Children(func() {
			ui.Text("实时吞吐曲线 (60s)").Style(
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.NoWrap(true),
			)
			ui.Text(func() string {
				idx := hoverIdx.Get()
				pts := sigs.hist.Get()
				if idx >= 0 && idx < len(pts) {
					pt := pts[idx]
					return fmt.Sprintf("%s  ↓ %s  ↑ %s", pt.at.Format("15:04:05"), mygoui.FormatRate(pt.down), mygoui.FormatRate(pt.up))
				}
				return ""
			}).Style(
				s.Font(mygoui.MonoFont),
				s.FontFeatures("tnum"),
				s.FontSize(11),
				s.TextColor(s.Palette.Text),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(netDownColor))
				ui.Text("下载").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(netUpColor))
				ui.Text("上传").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
			})
		})

		chart.Plot(chart.Axes{
			Gap: 6,
			Ticks: func(side chart.Side) []chart.Tick {
				switch side {
				case chart.Left:
					return yScale.Ticks(3)
				case chart.Bottom:
					pts := sigs.hist.Get()
					if len(pts) < 2 {
						return nil
					}
					return []chart.Tick{
						{At: 0, Label: pts[0].at.Format("15:04:05")},
						{At: 0.5, Label: pts[len(pts)/2].at.Format("15:04:05")},
						{At: 1, Label: pts[len(pts)-1].at.Format("15:04:05")},
					}
				default:
					return nil
				}
			},
			Label: func(_ chart.Side, t chart.Tick) {
				ui.Text(t.Label).Style(
					s.Font(mygoui.MonoFont),
					s.FontFeatures("tnum"),
					s.FontSize(10),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			},
		}, func(area ui.Element) {
			area.Style(
				s.Radius(8),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Overflow(s.Clip),
			)

			area.Draw(func(p *ui.Painter, r ui.Rect) {
				if r.W < 16 || r.H < 16 {
					return
				}
				tk := mygoui.TokensFrom(p.Theme())
				for _, tick := range yScale.PeekTicks(3) {
					gy := chart.Y(r, tick.At)
					p.Line(r.X, gy, r.X+r.W, gy, 1, tk.BorderSecondary.Alpha(0.55))
				}
				pts := sigs.hist.Peek()
				xs := xsMemo.Peek()
				if len(pts) < 2 || len(xs) != len(pts) {
					msg := p.ShapeText("等待更多采样点以绘制吞吐曲线…", s.Of(s.FontSize(11)), r.W-20)
					if msg != nil {
						p.Text(msg, r.X+(r.W-msg.Width)*0.5, r.Y+(r.H-msg.Height)*0.5, tk.TextTertiary)
					}
					return
				}
				sc := yScale.Peek()
				downYs := make([]float32, len(pts))
				upYs := make([]float32, len(pts))
				for i, pt := range pts {
					downYs[i] = sc.At(pt.down)
					upYs[i] = sc.At(pt.up)
				}
				downCol := p.Theme().Resolve(netDownColor)
				upCol := p.Theme().Resolve(netUpColor)

				if path := chart.Area(r, xs, nil, upYs, chart.CurveLinear); path != nil {
					p.FillPath(path, upCol.Alpha(0.11))
				}
				if path := chart.Line(r, xs, upYs, chart.CurveLinear); path != nil {
					p.StrokePath(path, 1.7, upCol)
				}
				if path := chart.Area(r, xs, nil, downYs, chart.CurveLinear); path != nil {
					p.FillPath(path, downCol.Alpha(0.16))
				}
				if path := chart.Line(r, xs, downYs, chart.CurveLinear); path != nil {
					p.StrokePath(path, 2.0, downCol)
				}
			})

			ui.Effect(func() {
				_ = yScale.Get()
				_ = sigs.hist.Get()
				area.Repaint()
			})

			chart.Select(area, chart.Selection{
				Index: hoverIdx,
				Xs:    func() []float32 { return xsMemo.Peek() },
				Label: "实时吞吐曲线",
				Describe: func(i int) string {
					pts := sigs.hist.Peek()
					if i < 0 || i >= len(pts) {
						return ""
					}
					pt := pts[i]
					return fmt.Sprintf("%s 下载 %s 上传 %s", pt.at.Format("15:04:05"), mygoui.FormatRate(pt.down), mygoui.FormatRate(pt.up))
				},
			})

			ui.Dynamic(func() {
				idx := hoverIdx.Get()
				pts := sigs.hist.Get()
				xs := xsMemo.Get()
				if idx < 0 || idx >= len(pts) || idx >= len(xs) {
					return
				}
				pt := pts[idx]
				xFrac := xs[idx]
				sc := yScale.Get()
				downY := sc.At(pt.down)
				upY := sc.At(pt.up)

				chart.RuleX(xFrac, 1).Style(s.Background(s.Palette.Accent.Alpha(0.55)))
				chart.Point(xFrac, downY, 7, 7).Style(
					s.Radius(4),
					s.Background(netDownColor),
					s.BorderWidth(1.5),
					s.BorderColor(s.Palette.Surface),
				)
				chart.Point(xFrac, upY, 7, 7).Style(
					s.Radius(4),
					s.Background(netUpColor),
					s.BorderWidth(1.5),
					s.BorderColor(s.Palette.Surface),
				)

				hAlign := s.Start
				if xFrac > 0.62 {
					hAlign = s.End
				}
				chart.Anchor(xFrac, 0.94, hAlign, s.Start, func() {
					ui.Row().Style(
						s.Margin(0, 6),
						s.Padding(3, 8),
						s.Gap(8),
						s.Radius(6),
						s.Background(s.Palette.Surface.Alpha(0.96)),
						s.BorderWidth(1),
						s.BorderColor(s.Palette.Border),
						s.Align(s.Center),
					).Children(func() {
						ui.Text(pt.at.Format("15:04:05")).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5),
							s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
						)
						ui.Text("↓ "+mygoui.FormatRate(pt.down)).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5),
							s.FontWeight(s.Semibold), s.TextColor(netDownColor), s.NoWrap(true),
						)
						ui.Text("↑ "+mygoui.FormatRate(pt.up)).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5),
							s.FontWeight(s.Semibold), s.TextColor(netUpColor), s.NoWrap(true),
						)
					})
				})
			})
		}).Style(s.Height(106), s.Width(s.Fill), s.NoShrink(true))
	})
}

func (c *controller) renderToolbar(sigs *viewSignals, filteredRows *ui.Memo[[]processRow]) {
	ui.Row().Style(
		s.Padding(8, 12),
		s.Gap(10),
		s.Align(s.Center),
		s.Wrap(true),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.NoShrink(true),
	).Children(func() {
		ui.SearchField(sigs.query).
			Placeholder("筛选进程名、PID 或路径...").
			Label("搜索进程").
			Style(s.Grow(1), s.MinWidth(200), s.Height(28))

		ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text("排序:").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.NoWrap(true))
			c.renderSortButton(sigs, sortDown, "下载")
			c.renderSortButton(sigs, sortUp, "上传")
			c.renderSortButton(sigs, sortTotal, "总流量")
			c.renderSortButton(sigs, sortName, "名称")
		})

		mygoui.DividerV()

		mygoui.Button("导出 CSV", mygoui.ButtonProps{
			Variant: mygoui.BtnDefault,
			Size:    mygoui.SizeSmall,
			Icon:    lucide.Download(),
			OnClick: func() {
				c.exportCSV(filteredRows.Peek())
			},
		})

		ui.ButtonBase().OnClick(func() {
			sigs.inspectorCollapsed.Set(!sigs.inspectorCollapsed.Peek())
		}).Style(
			s.Padding(4, 9),
			s.Gap(5),
			s.Radius(6),
			s.Align(s.Center),
			s.FontSize(12),
			s.FontWeight(s.Medium),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				if !sigs.inspectorCollapsed.Get() {
					return s.Of(
						s.Background(s.Palette.Accent.Alpha(0.12)),
						s.BorderColor(s.Palette.Accent.Alpha(0.35)),
						s.TextColor(s.Palette.Accent),
					)
				}
				return s.Of(
					s.Background(s.Palette.Surface),
					s.BorderColor(s.Palette.Border),
					s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				)
			}),
		).Children(func() {
			ui.Icon(lucide.Layers()).Style(s.Width(13), s.Height(13), s.NoShrink(true))
			ui.Text("详情面板").Style(s.NoWrap(true))
		})
	})
}

func (c *controller) renderSortButton(sigs *viewSignals, sf sortField, base string) {
	ui.ButtonBase().OnClick(func() {
		c.toggleSort(sigs, sf)
	}).Style(
		s.Padding(4, 9),
		s.Radius(6),
		s.Align(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			if sigs.sortOrder.Get().Column == string(sf) {
				return s.Of(
					s.Background(s.Palette.Accent),
					s.BorderColor(s.Palette.Accent),
					s.TextColor(s.Palette.AccentText),
				)
			}
			return s.Of(
				s.Background(s.Palette.Surface),
				s.BorderColor(s.Palette.Border),
				s.TextColor(s.Palette.Text),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
			)
		}),
	).Children(func() {
		ui.Text(func() string {
			ord := sigs.sortOrder.Get()
			if ord.Column == string(sf) {
				if ord.Descending {
					return base + " ↓"
				}
				return base + " ↑"
			}
			return base
		}).Style(s.NoWrap(true))
	})
}

func (c *controller) renderProcessTable(
	sigs *viewSignals,
	filteredRows *ui.Memo[[]processRow],
	maxRateMemo *ui.Memo[float64],
	emptyMsgMemo *ui.Memo[string],
) {
	hasRows := ui.NewMemo(func() bool {
		return len(filteredRows.Get()) > 0
	})

	cols := []ui.TableColumn{
		{ID: string(sortName), Title: "进程 / 路径", MinWidth: 200, Sortable: true},
		{ID: string(sortPID), Title: "PID", Width: 72, Align: s.End, Sortable: true},
		{ID: string(sortConns), Title: "连接", Width: 60, Align: s.End, Sortable: true},
		{ID: string(sortDown), Title: "下载速率", Width: 112, Align: s.End, Sortable: true},
		{ID: string(sortUp), Title: "上传速率", Width: 112, Align: s.End, Sortable: true},
		{ID: string(sortTotal), Title: "累计流量", Width: 102, Align: s.End, Sortable: true},
	}

	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Show(hasRows, func() {
			ui.Table(filteredRows, func(r processRow) string { return r.Key }, cols, func(r processRow, col int) {
				c.renderProcessCell(sigs, r, col, maxRateMemo)
			}).
				RowHeight(46).
				Sort(sigs.sortOrder).
				KeepOffset(true).
				Select(sigs.selectedKey).
				Label("进程网络活动列表").
				CellMenu(func(m *ui.Menu, item processRow, _ int) {
					m.Item("复制路径").Disabled(item.Path == "").OnClick(func() {
						c.copyText(item.Path, "进程路径")
					})
					m.Item("在资源管理器中显示").Disabled(item.Path == "").OnClick(func() {
						c.revealPath(item.Path)
					})
					m.Separator()
					m.Item("导出 CSV").OnClick(func() {
						c.exportCSV(filteredRows.Peek())
					})
				}).
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		}, func() {
			ui.Dynamic(func() {
				mygoui.EmptyState(lucide.Activity(), emptyMsgMemo.Get(), "", nil)
			})
		})
	})
}

func (c *controller) renderProcessCell(sigs *viewSignals, r processRow, col int, maxRateMemo *ui.Memo[float64]) {
	switch col {
	case 0:
		pathLabel := r.Path
		if pathLabel == "" {
			if r.ConnectionCnt > 0 {
				pathLabel = fmt.Sprintf("%d 条活动连接", r.ConnectionCnt)
			} else {
				pathLabel = "-"
			}
		}
		iconKey := r.IconKey
		hasBmp := ui.NewMemo(func() bool {
			_ = sigs.iconRev.Get()
			if iconKey == "" {
				return false
			}
			_, ok := c.icons.Get(iconKey)
			return ok
		})

		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			ui.Row().Style(
				s.Width(28),
				s.Height(28),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Radius(7),
				s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.06))),
				s.NoShrink(true),
			).Children(func() {
				ui.Show(hasBmp, func() {
					ui.Image(func() ui.ImageSource {
						_ = sigs.iconRev.Get()
						if bmp, ok := c.icons.Get(iconKey); ok {
							return bmp
						}
						return nil
					}).Fit(ui.Contain).Style(s.Width(18), s.Height(18), s.NoShrink(true))
				}, func() {
					ui.Icon(lucide.AppWindow()).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				})
			})
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(mygoui.SingleLineText(r.Name)).Style(
					s.FontSize(12.5),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				ui.Text(mygoui.SingleLineText(pathLabel)).Style(
					s.FontSize(10.5),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				rateSum := r.DownRate + r.UpRate
				if rateSum > 0 {
					barCol := netDownColor
					if r.UpRate > r.DownRate {
						barCol = netUpColor
					}
					var bar ui.Element
					bar = ui.Box().Style(
						s.Height(2.5),
						s.Width(116),
						s.Radius(2),
						s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.08))),
						s.Overflow(s.Clip),
					).Draw(func(p *ui.Painter, br ui.Rect) {
						peak := maxRateMemo.Peek()
						if peak <= 0 {
							return
						}
						ratio := float32(rateSum / peak)
						if ratio > 1 {
							ratio = 1
						}
						fw := br.W * ratio
						if fw < 3 {
							fw = 3
						}
						p.Fill(ui.Rect{X: br.X, Y: br.Y, W: fw, H: br.H}, p.Theme().Resolve(barCol), 2)
					})
					ui.Effect(func() {
						_ = maxRateMemo.Get()
						bar.Repaint()
					})
				}
			})
		})

	case 1:
		pidText := "系统"
		if r.PID > 0 {
			pidText = strconv.FormatUint(uint64(r.PID), 10)
		}
		ui.Text(pidText).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12),
			s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
		)

	case 2:
		ui.Text(strconv.Itoa(r.ConnectionCnt)).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12),
			s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
		)

	case 3:
		col := s.Palette.TextMuted
		if r.DownRate > 0 {
			col = netDownColor
		}
		ui.Text("↓ "+mygoui.FormatRate(r.DownRate)).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12),
			s.FontWeight(s.Semibold), s.TextColor(col), s.NoWrap(true),
		)

	case 4:
		col := s.Palette.TextMuted
		if r.UpRate > 0 {
			col = netUpColor
		}
		ui.Text("↑ "+mygoui.FormatRate(r.UpRate)).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12),
			s.FontWeight(s.Semibold), s.TextColor(col), s.NoWrap(true),
		)

	case 5:
		ui.Text(mygoui.FormatBytes(int64(r.TotalBytes))).Style(
			s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(12),
			s.TextColor(s.Palette.Text), s.NoWrap(true),
		)
	}
}

func (c *controller) renderInspectorPane(
	sigs *viewSignals,
	selectedProcMemo *ui.Memo[*processRow],
	connRowsMemo *ui.Memo[[]connectionRow],
	adapterRowsMemo *ui.Memo[[]adapterRow],
) {
	connCols := []ui.TableColumn{
		{ID: "proto", Title: "协议", Width: 64},
		{ID: "local", Title: "本地地址", MinWidth: 160},
		{ID: "remote", Title: "远端地址", MinWidth: 160},
		{ID: "down", Title: "下载速率", Width: 100, Align: s.End},
		{ID: "up", Title: "上传速率", Width: 100, Align: s.End},
	}

	adapterCols := []ui.TableColumn{
		{ID: "name", Title: "网卡 / 描述", MinWidth: 180},
		{ID: "status", Title: "状态", Width: 74},
		{ID: "link", Title: "链路速率", Width: 96, Align: s.End},
		{ID: "down", Title: "下载速率", Width: 104, Align: s.End},
		{ID: "up", Title: "上传速率", Width: 104, Align: s.End},
		{ID: "total", Title: "累计流量", Width: 104, Align: s.End},
	}

	hasConns := ui.NewMemo(func() bool { return len(connRowsMemo.Get()) > 0 })
	hasAdapters := ui.NewMemo(func() bool { return len(adapterRowsMemo.Get()) > 0 })

	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.AlignSelf(s.Stretch),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Row().Style(
			s.Padding(6, 12),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.03))),
			s.NoShrink(true),
		).Children(func() {
			ui.Segmented(sigs.inspectorTab, "进程连接", "网卡详情").
				Label("详情视图切换").
				Style(s.NoShrink(true))

			ui.Text(func() string {
				if sigs.inspectorTab.Get() == 1 {
					ads := adapterRowsMemo.Get()
					return fmt.Sprintf("共 %d 张活跃网卡", len(ads))
				}
				proc := selectedProcMemo.Get()
				if proc == nil {
					return "未选中进程"
				}
				if proc.PID > 0 {
					return fmt.Sprintf("%s (PID %d) · %d 条活动连接", proc.Name, proc.PID, proc.ConnectionCnt)
				}
				return fmt.Sprintf("%s · %d 条活动连接", proc.Name, proc.ConnectionCnt)
			}).Style(
				s.FontSize(12),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)

			mygoui.ActionIcon(lucide.X(), mygoui.ActionIconProps{
				Size:  mygoui.SizeSmall,
				Title: "收起详情面板",
				OnClick: func() {
					sigs.inspectorCollapsed.Set(true)
				},
			})
		})
		mygoui.DividerH()

		ui.TabPanels(sigs.inspectorTab,
			func() {
				ui.Show(hasConns, func() {
					ui.Table(connRowsMemo, func(cn connectionRow) string { return cn.Key }, connCols, func(cn connectionRow, col int) {
						switch col {
						case 0:
							tagCol := mygoui.TagBlue
							if strings.HasPrefix(cn.Protocol, "UDP") {
								tagCol = mygoui.TagPurple
							}
							mygoui.Tag(cn.Protocol, tagCol)
						case 1:
							ui.Text(cn.LocalAddress).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
						case 2:
							ui.Text(cn.RemoteAddress).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
						case 3:
							ui.Text(mygoui.FormatRate(cn.DownRate)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(netDownColor), s.NoWrap(true))
						case 4:
							ui.Text(mygoui.FormatRate(cn.UpRate)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(netUpColor), s.NoWrap(true))
						}
					}).
						RowHeight(30).
						KeepOffset(true).
						Label("选中进程的活动连接").
						CellMenu(func(m *ui.Menu, cn connectionRow, _ int) {
							m.Item("复制本地地址").OnClick(func() { c.copyText(cn.LocalAddress, "本地地址") })
							m.Item("复制远端地址").Disabled(cn.RemoteAddress == "*").OnClick(func() { c.copyText(cn.RemoteAddress, "远端地址") })
						}).
						Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				}, func() {
					mygoui.EmptyState(lucide.Globe(), "当前进程暂无活动 TCP/UDP 连接", "", nil)
				})
			},
			func() {
				ui.Show(hasAdapters, func() {
					ui.Table(adapterRowsMemo, func(ad adapterRow) string { return ad.Key }, adapterCols, func(ad adapterRow, col int) {
						switch col {
						case 0:
							ui.Column().Style(s.Gap(1), s.MinWidth(0)).Children(func() {
								ui.Text(ad.Name).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
								if ad.Description != "" {
									ui.Text(ad.Description).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
								}
							})
						case 1:
							if ad.Operational {
								mygoui.Tag("已连接", mygoui.TagSuccess)
							} else {
								mygoui.Tag("离线", mygoui.TagDefault)
							}
						case 2:
							ui.Text(ad.LinkText).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
						case 3:
							ui.Text("↓ "+mygoui.FormatRate(ad.DownRate)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(netDownColor), s.NoWrap(true))
						case 4:
							ui.Text("↑ "+mygoui.FormatRate(ad.UpRate)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(netUpColor), s.NoWrap(true))
						case 5:
							ui.Text(mygoui.FormatBytes(int64(ad.TotalBytes))).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11.5), s.TextColor(s.Palette.Text), s.NoWrap(true))
						}
					}).
						RowHeight(38).
						KeepOffset(true).
						Label("网卡吞吐明细").
						Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				}, func() {
					mygoui.EmptyState(lucide.Wifi(), "暂无活跃网络适配器数据", "", nil)
				})
			},
		).Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch))
	})
}

func formatLinkSpeed(bitsPerSec uint64) string {
	if bitsPerSec == 0 {
		return "-"
	}
	const (
		mbps = 1_000_000.0
		gbps = 1_000_000_000.0
	)
	v := float64(bitsPerSec)
	if v >= gbps {
		return fmt.Sprintf("%.1f Gbps", v/gbps)
	}
	return fmt.Sprintf("%.0f Mbps", v/mbps)
}

func filterAndSortProcesses(procs []networkmonitor.ProcessTraffic, query string, sortBy sortField, desc bool) []processRow {
	needle := strings.ToLower(strings.TrimSpace(query))
	rows := make([]processRow, 0, len(procs))
	for _, p := range procs {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = "未知进程"
		}
		if needle != "" {
			pidStr := strconv.FormatUint(uint64(p.PID), 10)
			if !strings.Contains(strings.ToLower(name), needle) &&
				!strings.Contains(pidStr, needle) &&
				!strings.Contains(strings.ToLower(p.Path), needle) {
				continue
			}
		}
		rows = append(rows, processRow{
			Key:           fmt.Sprintf("%d:%s", p.PID, name),
			PID:           p.PID,
			Name:          name,
			Path:          p.Path,
			IconURL:       p.IconURL,
			IconKey:       iconCacheKey(p.IconURL, p.Path),
			DownRate:      p.DownloadBytesPerSecond,
			UpRate:        p.UploadBytesPerSecond,
			BytesReceived: p.BytesReceived,
			BytesSent:     p.BytesSent,
			TotalBytes:    p.BytesReceived + p.BytesSent,
			ConnectionCnt: len(p.Connections),
			Connections:   p.Connections,
		})
	}

	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		var cmp int
		switch sortBy {
		case sortUp:
			cmp = compareFloat(a.UpRate, b.UpRate)
		case sortTotal:
			cmp = compareUint64(a.TotalBytes, b.TotalBytes)
			if cmp == 0 {
				cmp = compareFloat(a.DownRate+a.UpRate, b.DownRate+b.UpRate)
			}
		case sortName:
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case sortPID:
			cmp = compareUint64(uint64(a.PID), uint64(b.PID))
		case sortConns:
			cmp = compareUint64(uint64(a.ConnectionCnt), uint64(b.ConnectionCnt))
		default: // sortDown
			cmp = compareFloat(a.DownRate, b.DownRate)
		}
		if cmp == 0 {
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			if cmp == 0 {
				cmp = compareUint64(uint64(a.PID), uint64(b.PID))
			}
			return cmp < 0
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	return rows
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareUint64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// ---------------------------------------------------------------------------
// Compact Frameless Network Speed Mini Pill (Retained mygo 1.0, PresetSlate)
// ---------------------------------------------------------------------------

type miniSignals struct {
	downText *ui.Signal[string]
	upText   *ui.Signal[string]
	active   *ui.Signal[bool]
}

type miniController struct {
	deps Deps

	mu       sync.Mutex
	win      *mygo.Window
	uiCtx    *ui.Context
	sigs     *miniSignals
	inFlight bool
	started  bool
	stopped  bool
	stopOnce sync.Once
	stopCh   chan struct{}

	downText string
	upText   string
	active   bool
}

// NewMiniView builds the compact frameless network speed pill view.
func NewMiniView(deps Deps) (content mygo.Content, bindWindow func(*mygo.Window), refresh func(), cleanup func()) {
	mc := newMiniController(deps)
	content = ui.View(mc.render)
	bindWindow = func(w *mygo.Window) {
		mc.mu.Lock()
		if mc.stopped {
			mc.mu.Unlock()
			return
		}
		mc.win = w
		mc.mu.Unlock()
		mc.startPolling()
		mc.refresh()
	}
	refresh = mc.refresh
	cleanup = mc.cleanup
	return content, bindWindow, refresh, cleanup
}

func newMiniController(deps Deps) *miniController {
	return &miniController{
		deps:     deps,
		stopCh:   make(chan struct{}),
		downText: "↓ 0 B/s",
		upText:   "↑ 0 B/s",
	}
}

func (m *miniController) notifyUI() {
	m.mu.Lock()
	if m.stopped || m.uiCtx == nil || m.sigs == nil {
		m.mu.Unlock()
		return
	}
	ctx := m.uiCtx
	sigs := m.sigs
	m.mu.Unlock()

	ctx.Post(func() {
		m.mu.Lock()
		if m.stopped || m.sigs != sigs {
			m.mu.Unlock()
			return
		}
		down, up, active := m.downText, m.upText, m.active
		m.mu.Unlock()
		sigs.downText.Set(down)
		sigs.upText.Set(up)
		sigs.active.Set(active)
	})
}

func (m *miniController) startPolling() {
	m.mu.Lock()
	if m.started || m.stopped {
		m.mu.Unlock()
		return
	}
	m.started = true
	stopCh := m.stopCh
	m.mu.Unlock()

	go func() {
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				m.refresh()
			}
		}
	}()
}

func (m *miniController) cleanup() {
	m.mu.Lock()
	m.stopped = true
	m.win = nil
	m.uiCtx = nil
	m.sigs = nil
	m.mu.Unlock()

	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

func (m *miniController) refresh() {
	m.mu.Lock()
	if m.inFlight || m.stopped {
		m.mu.Unlock()
		return
	}
	m.inFlight = true
	monitor := m.deps.Monitor
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.inFlight = false
			m.mu.Unlock()
		}()
		down, up := "↓ 0 B/s", "↑ 0 B/s"
		active := false
		if monitor != nil {
			snap := monitor.Snapshot()
			down = "↓ " + mygoui.FormatRate(snap.DownloadBytesPerSecond)
			up = "↑ " + mygoui.FormatRate(snap.UploadBytesPerSecond)
			active = snap.DownloadBytesPerSecond > 1024 || snap.UploadBytesPerSecond > 1024
		}
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return
		}
		m.downText = down
		m.upText = up
		m.active = active
		m.mu.Unlock()
		m.notifyUI()
	}()
}

func (m *miniController) render() {
	mygoui.ApplyPreset(mygoui.PresetSlate)
	ctx := ui.Current()

	m.mu.Lock()
	sigs := &miniSignals{
		downText: ui.NewSignal(m.downText),
		upText:   ui.NewSignal(m.upText),
		active:   ui.NewSignal(m.active),
	}
	m.uiCtx = ctx
	m.sigs = sigs
	m.mu.Unlock()

	ui.OnCleanup(func() {
		m.mu.Lock()
		if m.uiCtx == ctx {
			m.uiCtx = nil
		}
		if m.sigs == sigs {
			m.sigs = nil
		}
		m.mu.Unlock()
	})

	ui.Row().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Padding(3),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Padding(5, 12),
			s.Gap(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Radius(999),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.LightDark(s.RGBA(15, 23, 42, 0.12), s.RGBA(0, 0, 0, 0.30))}),
		).Children(func() {
			mygoui.PulseDot(netUpColor, sigs.active)
			ui.Text(sigs.downText).Style(
				s.Font(mygoui.MonoFont),
				s.FontFeatures("tnum"),
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(netDownColor),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Text("·").Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
				s.NoWrap(true),
			)
			ui.Text(sigs.upText).Style(
				s.Font(mygoui.MonoFont),
				s.FontFeatures("tnum"),
				s.FontSize(11.5),
				s.FontWeight(s.Semibold),
				s.TextColor(netUpColor),
				s.NoShrink(true),
				s.NoWrap(true),
			)
		})
	})
}
