package netmon

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/filesearch"
	"fancun/internal/mygoui"
	"fancun/internal/networkmonitor"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const (
	pollInterval      = time.Second
	maxIconCacheItems = 128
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
)

type processRow struct {
	Key           string
	PID           uint32
	Name          string
	Path          string
	IconURL       string
	DownRate      float64
	UpRate        float64
	BytesReceived uint64
	BytesSent     uint64
	TotalBytes    uint64
	ConnectionCnt int
}

type controller struct {
	deps Deps

	mu              sync.Mutex
	win             *mygo.Window
	rawProcs        []networkmonitor.ProcessTraffic
	filtered        []processRow
	sortBy          sortField
	sortDesc        bool
	inFlight        bool
	started         bool
	stopped         bool
	stopOnce        sync.Once
	stopCh          chan struct{}
	icons           *mygoui.BitmapCache
	downSpeed       string
	upSpeed         string
	totalTraffic    string
	activeProcs     string
	statusBadge     string
	statusTone      display.TagColor
	emptyMsg        string
	footerInfo      string
	miniOpen        bool
	lastNotifiedErr string
	downHistory     []float64
	upHistory       []float64

	// UI-bound input (stable address across frames)
	queryInput string

	toasts mygoui.ToastQueue
}

// NewView builds the MyGo + Lobe MyGo process network monitor view.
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
		deps:         deps,
		sortBy:       sortDown,
		sortDesc:     true,
		stopCh:       make(chan struct{}),
		icons:        mygoui.NewBitmapCache(maxIconCacheItems),
		downSpeed:    "0 B/s",
		upSpeed:      "0 B/s",
		totalTraffic: "↓ 0 B  ↑ 0 B",
		activeProcs:  "0 个 · 0 连接",
		statusBadge:  "实时监控",
		statusTone:   display.TagSuccess,
		emptyMsg:     "正在读取进程网络活动...",
		footerInfo:   "1s 自动刷新 · 等待首次采样",
	}
	c.syncMiniState()
	return c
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

func (c *controller) invalidate() {
	mygoui.Invalidate(c.window())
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
			c.statusBadge = "监控未连接"
			c.statusTone = display.TagError
			c.emptyMsg = "网络监控服务不可用"
			c.filtered = nil
			notify := c.lastNotifiedErr != "nil-monitor"
			c.lastNotifiedErr = "nil-monitor"
			w := c.win
			c.mu.Unlock()
			if notify {
				c.toasts.Error(w, "网络监控服务未初始化")
			}
			mygoui.Invalidate(w)
			return
		}

		snap := monitor.ProcessSnapshot()
		c.applySnapshot(snap)
	}()
}

func (c *controller) applySnapshot(snap networkmonitor.ProcessTrafficSnapshot) {
	var totalRx, totalTx uint64
	for _, p := range snap.Processes {
		totalRx += p.BytesReceived
		totalTx += p.BytesSent
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.rawProcs = snap.Processes
	c.downSpeed = mygoui.FormatRate(snap.DownloadBytesPerSecond)
	c.upSpeed = mygoui.FormatRate(snap.UploadBytesPerSecond)
	const maxHistoryPoints = 45
	c.downHistory = append(c.downHistory, snap.DownloadBytesPerSecond)
	if len(c.downHistory) > maxHistoryPoints {
		c.downHistory = c.downHistory[len(c.downHistory)-maxHistoryPoints:]
	}
	c.upHistory = append(c.upHistory, snap.UploadBytesPerSecond)
	if len(c.upHistory) > maxHistoryPoints {
		c.upHistory = c.upHistory[len(c.upHistory)-maxHistoryPoints:]
	}
	c.totalTraffic = fmt.Sprintf("↓ %s  ↑ %s", mygoui.FormatBytes(int64(totalRx)), mygoui.FormatBytes(int64(totalTx)))
	c.activeProcs = fmt.Sprintf("%d 个 · %d 连接", snap.ProcessCount, snap.ConnectionCount)

	var toastErr string
	if snap.LastError != "" {
		c.statusBadge = "采样异常"
		c.statusTone = display.TagWarning
		if c.lastNotifiedErr != snap.LastError {
			c.lastNotifiedErr = snap.LastError
			toastErr = "采样提示：" + snap.LastError
		}
	} else {
		c.statusBadge = "实时监控"
		c.statusTone = display.TagSuccess
		c.lastNotifiedErr = ""
	}
	w := c.win
	c.mu.Unlock()

	c.syncMiniState()
	c.rebuildFiltered()
	if toastErr != "" {
		c.toasts.Warning(w, toastErr)
	}
}

func (c *controller) rebuildFiltered() {
	c.mu.Lock()
	query := strings.TrimSpace(c.queryInput)
	procs := append([]networkmonitor.ProcessTraffic(nil), c.rawProcs...)
	sortBy := c.sortBy
	sortDesc := c.sortDesc
	c.mu.Unlock()

	rows := filterAndSortProcesses(procs, query, sortBy, sortDesc)

	c.mu.Lock()
	c.filtered = rows
	if len(rows) == 0 {
		if query != "" {
			c.emptyMsg = "没有匹配的进程或 PID"
		} else {
			c.emptyMsg = "当前没有活跃的网络进程"
		}
	} else {
		c.emptyMsg = ""
	}
	c.footerInfo = fmt.Sprintf("1s 自动刷新 · 显示 %d / %d 个进程", len(rows), len(procs))
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) toggleSort(field sortField) {
	c.mu.Lock()
	if c.sortBy == field {
		c.sortDesc = !c.sortDesc
	} else {
		c.sortBy = field
		c.sortDesc = field != sortName
	}
	c.mu.Unlock()
	c.rebuildFiltered()
}

func (c *controller) toggleMini() {
	visible := c.deps.MiniVisible != nil && c.deps.MiniVisible()
	win := c.window()
	if visible {
		if c.deps.CloseMini != nil {
			if c.deps.CloseMini() {
				c.toasts.Info(win, "已关闭网络迷你浮窗")
			}
		}
	} else {
		if c.deps.OpenMini != nil {
			if c.deps.OpenMini() {
				c.toasts.Success(win, "已打开网络迷你浮窗")
			}
		}
	}
	c.syncMiniState()
	c.invalidate()
}

func (c *controller) syncMiniState() {
	open := c.deps.MiniVisible != nil && c.deps.MiniVisible()
	c.mu.Lock()
	c.miniOpen = open
	c.mu.Unlock()
}

func (c *controller) resolveIcon(row processRow) *ui.Bitmap {
	cacheKey := row.IconURL
	if cacheKey == "" {
		cacheKey = row.Path
	}
	if cacheKey == "" {
		return nil
	}
	if bmp, ok := c.icons.Get(cacheKey); ok {
		return bmp
	}
	if row.IconURL != "" {
		if bmp := mygoui.DecodeDataURLBitmap(row.IconURL); bmp != nil {
			c.icons.Set(cacheKey, bmp)
			return bmp
		}
	}
	if c.deps.FileSearch != nil && row.Path != "" {
		if asset := c.deps.FileSearch.ResolveFileIcon(row.Path); asset != nil && asset.CacheKey != "" {
			if pngBytes, ok := c.deps.FileSearch.ResolveFileIconPNG(asset.CacheKey); ok && len(pngBytes) > 0 {
				if bmp := mygoui.DecodeImageBytes(pngBytes); bmp != nil {
					c.icons.Set(cacheKey, bmp)
					return bmp
				}
			}
		}
	}
	return nil
}

func (c *controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)

	c.mu.Lock()
	statusBadge := c.statusBadge
	statusTone := c.statusTone
	downSpeed := c.downSpeed
	upSpeed := c.upSpeed
	totalTraffic := c.totalTraffic
	activeProcs := c.activeProcs
	rows := c.filtered
	emptyMsg := c.emptyMsg
	footerInfo := c.footerInfo
	sortBy := c.sortBy
	sortDesc := c.sortDesc
	miniOpen := c.miniOpen
	downHist := append([]float64(nil), c.downHistory...)
	upHist := append([]float64(nil), c.upHistory...)
	c.mu.Unlock()

	liveOK := statusTone == display.TagSuccess
	miniLabel := "打开迷你浮窗"
	miniVariant := action.Default
	if miniOpen {
		miniLabel = "关闭迷你浮窗"
		miniVariant = action.Filled
	}

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		mygoui.PageHeader(ctx, "进程网络监控", "各进程实时 TCP / UDP 上下行速率与流量统计 · 1s 刷新", func() {
			ui.Row(ctx).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				dotCol := tk.Success
				if !liveOK {
					dotCol = tk.Warning
				}
				mygoui.PulseDot(ctx, "netmon-live", dotCol, liveOK)
				display.Tag(ctx, statusBadge, display.TagProps{
					Color: statusTone,
					Size:  theme.Middle,
				})
			})
			if action.Button(ctx, "刷新", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
				c.refresh()
			}
			if action.Button(ctx, miniLabel, action.ButtonProps{Variant: miniVariant, Size: theme.Small}).Clicked() {
				c.toggleMini()
			}
		})
		mygoui.DividerH(ctx)

		ui.Column(ctx).Padding(14, 18).Gap(10).Grow(1).MinHeight(0).Children(func() {
			ui.Row(ctx).Gap(10).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
				mygoui.StatCard(ctx, "下载速度", downSpeed)
				mygoui.StatCard(ctx, "上传速度", upSpeed)
				mygoui.StatCard(ctx, "累计流量", totalTraffic)
				mygoui.StatCard(ctx, "活跃进程", activeProcs)
			})

			// Live GPU dual-channel throughput sparkline (last 45s)
			if len(downHist) >= 2 {
				ui.Column(ctx).Gap(4).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
					ui.Row(ctx).Gap(12).AlignItems(ui.Center).Padding(0, 2).Children(func() {
						ui.Text(ctx, "实时吞吐曲线").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Grow(1).SingleLine()
						ui.Row(ctx).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(ctx).Size(7, 7).Radius(4).Background(ui.Hex("#3B82F6"))
							ui.Text(ctx, "下载").FontSize(11).TextColor(tk.TextSecondary).SingleLine()
						})
						ui.Row(ctx).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(ctx).Size(7, 7).Radius(4).Background(ui.Hex("#10B981"))
							ui.Text(ctx, "上传").FontSize(11).TextColor(tk.TextSecondary).SingleLine()
						})
					})
					mygoui.DualSparkline(ctx, "netmon-throughput", downHist, upHist, ui.Hex("#3B82F6"), ui.Hex("#10B981"))
				})
			}

			c.renderToolbar(ctx, tk, sortBy, sortDesc)
			c.renderProcessTable(ctx, tk, rows, emptyMsg)
		})

		mygoui.DividerH(ctx)
		ui.Row(ctx).Padding(8, 18).Gap(10).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			ui.Text(ctx, mygoui.SingleLineText(footerInfo)).FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, "TCP / UDP · IPv4 / IPv6").FontSize(11.5).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
		})

		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderToolbar(ctx *ui.Context, tk *theme.Tokens, sortBy sortField, sortDesc bool) {
	ui.Row(ctx).
		Padding(10, 14).
		Gap(12).
		AlignItems(ui.Center).
		Wrap().
		Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(200).Children(func() {
				if field.Input(ctx, &c.queryInput, field.InputProps{
					Size:        theme.Small,
					Placeholder: "筛选进程名、PID 或路径...",
					Prefix:      lucide.Search(),
				}).Label("搜索进程").Changed() {
					c.rebuildFiltered()
				}
			})

			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(ctx, "排序:").FontSize(12).TextColor(tk.TextSecondary).Shrink(0).SingleLine()
				c.renderSortButton(ctx, sortDown, "下载", sortBy, sortDesc)
				c.renderSortButton(ctx, sortUp, "上传", sortBy, sortDesc)
				c.renderSortButton(ctx, sortTotal, "总流量", sortBy, sortDesc)
				c.renderSortButton(ctx, sortName, "名称", sortBy, sortDesc)
			})
		})
}

func (c *controller) renderSortButton(ctx *ui.Context, sf sortField, base string, active sortField, desc bool) {
	label := base
	variant := action.Default
	if sf == active {
		variant = action.Primary
		if desc {
			label += " ↓"
		} else {
			label += " ↑"
		}
	}
	if action.Button(ctx, label, action.ButtonProps{Variant: variant, Size: theme.Small}).Clicked() {
		c.toggleSort(sf)
	}
}

func (c *controller) renderProcessTable(ctx *ui.Context, tk *theme.Tokens, rows []processRow, emptyMsg string) {
	ui.Column(ctx).
		Grow(1).
		MinHeight(0).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			ui.Row(ctx).
				Padding(8, 14).
				Gap(10).
				AlignItems(ui.Center).
				Background(tk.BgContainerSecondary).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					ui.Text(ctx, "进程 / 路径").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Grow(1).MinWidth(180).SingleLine()
					ui.Text(ctx, "PID").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(68).TextAlign(ui.End).Shrink(0).SingleLine()
					ui.Text(ctx, "连接").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(52).TextAlign(ui.End).Shrink(0).SingleLine()
					ui.Text(ctx, "下载速率").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(100).TextAlign(ui.End).Shrink(0).SingleLine()
					ui.Text(ctx, "上传速率").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(100).TextAlign(ui.End).Shrink(0).SingleLine()
					ui.Text(ctx, "累计流量").FontSize(11.5).FontWeight(600).TextColor(tk.TextSecondary).Width(98).TextAlign(ui.End).Shrink(0).SingleLine()
				})
			mygoui.DividerH(ctx)

			if len(rows) == 0 {
				ui.Column(ctx).Grow(1).Center().Children(func() {
					display.Empty(ctx, display.EmptyProps{
						Icon:  lucide.Activity(),
						Title: emptyMsg,
					})
				})
				return
			}

			maxProcRate := 1024.0
			for _, r := range rows {
				if sum := r.DownRate + r.UpRate; sum > maxProcRate {
					maxProcRate = sum
				}
			}

			layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
				ui.Column(ctx).Padding(4, 6).Gap(2).AlignSelf(ui.Stretch).Children(func() {
					for _, r := range rows {
						c.renderProcessRow(ctx, tk, r, maxProcRate)
					}
				})
			}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)
		})
}

func (c *controller) renderProcessRow(ctx *ui.Context, tk *theme.Tokens, r processRow, maxProcRate float64) {
	pathLabel := r.Path
	if pathLabel == "" {
		if r.ConnectionCnt > 0 {
			pathLabel = fmt.Sprintf("%d 条活动连接", r.ConnectionCnt)
		} else {
			pathLabel = "-"
		}
	}

	pidText := "系统"
	if r.PID > 0 {
		pidText = strconv.FormatUint(uint64(r.PID), 10)
	}

	downColor := tk.TextSecondary
	if r.DownRate > 0 {
		downColor = ui.Hex("#3B82F6")
	}
	upColor := tk.TextSecondary
	if r.UpRate > 0 {
		upColor = ui.Hex("#10B981")
	}
	rateRatio := float32((r.DownRate + r.UpRate) / maxProcRate)
	if rateRatio > 1 {
		rateRatio = 1
	}

	row := ui.Row(ctx.Key(r.Key)).
		Padding(6, 8).
		Gap(10).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch).
		Radius(7)
	if row.Hovered() {
		row.Background(tk.FillQuaternary)
	}
	row.Children(func() {
		ui.Row(ctx).Gap(10).AlignItems(ui.Center).Grow(1).MinWidth(180).Children(func() {
			ui.Row(ctx).
				Size(28, 28).
				Center().
				Radius(7).
				Background(tk.FillQuaternary).
				Shrink(0).
				Children(func() {
					if bmp := c.resolveIcon(r); bmp != nil {
						ui.Image(ctx, bmp).Fit(ui.Contain).Size(20, 20).Shrink(0)
					} else {
						ui.Icon(ctx, lucide.AppWindow()).FontSize(16).TextColor(tk.Primary).Shrink(0)
					}
				})
			ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
				ui.Text(ctx, mygoui.SingleLineText(r.Name)).FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
				ui.Text(ctx, mygoui.SingleLineText(pathLabel)).FontSize(11).TextColor(tk.TextSecondary).SingleLine().Ellipsis("…")
				if rateRatio > 0.01 {
					barCol := ui.Hex("#3B82F6")
					if r.UpRate > r.DownRate {
						barCol = ui.Hex("#10B981")
					}
					track := ui.Box(ctx).Height(2.5).Width(120).Radius(2).Background(tk.FillTertiary).Clip()
					track.Draw(func(p *ui.Painter, br ui.Rect) {
						fw := br.W * rateRatio
						if fw < 3 {
							fw = 3
						}
						p.Fill(ui.Rect{X: br.X, Y: br.Y, W: fw, H: br.H}, barCol, 2)
					})
				}
			})
		})

		ui.Text(ctx, pidText).Font("monospace").FontFeatures("tnum").FontSize(12).TextColor(tk.TextSecondary).Width(68).TextAlign(ui.End).Shrink(0).SingleLine()
		ui.Text(ctx, strconv.Itoa(r.ConnectionCnt)).Font("monospace").FontFeatures("tnum").FontSize(12).TextColor(tk.TextSecondary).Width(52).TextAlign(ui.End).Shrink(0).SingleLine()
		ui.Text(ctx, "↓ "+mygoui.FormatRate(r.DownRate)).Font("monospace").FontFeatures("tnum").FontSize(12).FontWeight(600).TextColor(downColor).Width(100).TextAlign(ui.End).Shrink(0).SingleLine()
		ui.Text(ctx, "↑ "+mygoui.FormatRate(r.UpRate)).Font("monospace").FontFeatures("tnum").FontSize(12).FontWeight(600).TextColor(upColor).Width(100).TextAlign(ui.End).Shrink(0).SingleLine()
		ui.Text(ctx, mygoui.FormatBytes(int64(r.TotalBytes))).Font("monospace").FontFeatures("tnum").FontSize(12).TextColor(tk.Text).Width(98).TextAlign(ui.End).Shrink(0).SingleLine()
	})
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
			DownRate:      p.DownloadBytesPerSecond,
			UpRate:        p.UploadBytesPerSecond,
			BytesReceived: p.BytesReceived,
			BytesSent:     p.BytesSent,
			TotalBytes:    p.BytesReceived + p.BytesSent,
			ConnectionCnt: len(p.Connections),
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

// miniController backs the compact frameless network speed pill.
type miniController struct {
	deps Deps

	mu       sync.Mutex
	win      *mygo.Window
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
	mc := &miniController{
		deps:     deps,
		stopCh:   make(chan struct{}),
		downText: "↓ 0 B/s",
		upText:   "↑ 0 B/s",
	}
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
		w := m.win
		m.mu.Unlock()
		mygoui.Invalidate(w)
	}()
}

func (m *miniController) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)

	m.mu.Lock()
	down := m.downText
	up := m.upText
	active := m.active
	m.mu.Unlock()

	ui.Row(ctx).Fill().Padding(3).Children(func() {
		pill := ui.Row(ctx).
			Fill().
			Padding(5, 12).
			Gap(7).
			Center().
			Radius(999).
			Background(tk.BgContainer).
			Border(1, tk.Border)
		if !tk.Dark {
			pill.Shadow(0, 2, 8, 0, ui.RGBA(15, 23, 42, 0.12))
		}
		pill.Children(func() {
			dotCol := ui.Hex("#3B82F6")
			if active {
				dotCol = ui.Hex("#10B981")
			}
			mygoui.PulseDot(ctx, "net-mini-dot", dotCol, active)
			ui.Text(ctx, down).Font("monospace").FontFeatures("tnum").FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#3B82F6")).Shrink(0).SingleLine()
			ui.Text(ctx, "·").FontSize(11).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
			ui.Text(ctx, up).Font("monospace").FontFeatures("tnum").FontSize(11.5).FontWeight(600).TextColor(ui.Hex("#10B981")).Shrink(0).SingleLine()
		})
	})
}
