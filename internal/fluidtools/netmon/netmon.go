package netmon

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fancun/internal/filesearch"
	"fancun/internal/fluiduiapp"
	"fancun/internal/networkmonitor"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	pollInterval      = time.Second
	maxIconCacheItems = 128

	sortBtnDownID  = "netmon-sort-down"
	sortBtnUpID    = "netmon-sort-up"
	sortBtnTotalID = "netmon-sort-total"
	sortBtnNameID  = "netmon-sort-name"
	miniBtnID      = "netmon-toggle-mini"
	bannerTextID   = "netmon-banner-text"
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
	Key            string
	PID            uint32
	Name           string
	Path           string
	IconURL        string
	DownRate       float64
	UpRate         float64
	BytesReceived  uint64
	BytesSent      uint64
	TotalBytes     uint64
	ConnectionCnt  int
}

type iconCache struct {
	mu    sync.Mutex
	order []string
	items map[string]*fluidui.Bitmap
	limit int
}

func newIconCache(limit int) *iconCache {
	return &iconCache{
		items: make(map[string]*fluidui.Bitmap, limit),
		limit: limit,
	}
}

func (c *iconCache) get(key string) (*fluidui.Bitmap, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bmp, ok := c.items[key]
	return bmp, ok
}

func (c *iconCache) set(key string, bmp *fluidui.Bitmap) {
	if key == "" || bmp == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.items[key]; !exists {
		if len(c.order) >= c.limit && c.limit > 0 {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.items, evict)
		}
		c.order = append(c.order, key)
	}
	c.items[key] = bmp
}

type controller struct {
	deps Deps

	mu        sync.Mutex
	view      *fluidwin.View
	rawProcs  []networkmonitor.ProcessTraffic
	sortBy    sortField
	sortDesc  bool
	inFlight  bool
	started   bool
	stopOnce  sync.Once
	stopCh    chan struct{}
	icons     *iconCache

	// Reactive properties
	downSpeedProp     *fluidui.Property[string]
	upSpeedProp       *fluidui.Property[string]
	totalTrafficProp  *fluidui.Property[string]
	activeProcsProp   *fluidui.Property[string]
	statusBadgeProp   *fluidui.Property[string]
	queryProp         *fluidui.Property[string]
	filteredProp      *fluidui.Property[[]processRow]
	showEmptyProp     *fluidui.Property[bool]
	emptyMsgProp      *fluidui.Property[string]
	footerInfoProp    *fluidui.Property[string]
	bannerTextProp    *fluidui.Property[string]
	bannerVisProp     *fluidui.Property[bool]
	miniBtnTextProp   *fluidui.Property[string]
	miniBtnVarProp    *fluidui.Property[fluidui.Variant]

	sortDownLabelProp  *fluidui.Property[string]
	sortUpLabelProp    *fluidui.Property[string]
	sortTotalLabelProp *fluidui.Property[string]
	sortNameLabelProp  *fluidui.Property[string]

	sortDownVarProp  *fluidui.Property[fluidui.Variant]
	sortUpVarProp    *fluidui.Property[fluidui.Variant]
	sortTotalVarProp *fluidui.Property[fluidui.Variant]
	sortNameVarProp  *fluidui.Property[fluidui.Variant]
}

// NewContent builds the FluidUI process network monitor view and returns a refresh callback.
func NewContent(deps Deps) (application.Content, func()) {
	ctrl := newController(deps)
	content := fluidwin.Content(
		ctrl.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.LightTheme())
			ctrl.attach(v)
		}),
	)
	return content, ctrl.refresh
}

func newController(deps Deps) *controller {
	c := &controller{
		deps:               deps,
		sortBy:             sortDown,
		sortDesc:           true,
		stopCh:             make(chan struct{}),
		icons:              newIconCache(maxIconCacheItems),
		downSpeedProp:      fluidui.NewProperty("0 B/s"),
		upSpeedProp:        fluidui.NewProperty("0 B/s"),
		totalTrafficProp:   fluidui.NewProperty("↓ 0 B  ↑ 0 B"),
		activeProcsProp:    fluidui.NewProperty("0 个 · 0 连接"),
		statusBadgeProp:    fluidui.NewProperty("实时监控"),
		queryProp:          fluidui.NewProperty(""),
		filteredProp:       fluidui.NewProperty([]processRow(nil)),
		showEmptyProp:      fluidui.NewProperty(true),
		emptyMsgProp:       fluidui.NewProperty("正在读取进程网络活动..."),
		footerInfoProp:     fluidui.NewProperty("1s 自动刷新 · 等待首次采样"),
		bannerTextProp:     fluidui.NewProperty(""),
		bannerVisProp:      fluidui.NewProperty(false),
		miniBtnTextProp:    fluidui.NewProperty("打开迷你浮窗"),
		miniBtnVarProp:     fluidui.NewProperty(fluidui.Outline),
		sortDownLabelProp:  fluidui.NewProperty("下载 ↓"),
		sortUpLabelProp:    fluidui.NewProperty("上传"),
		sortTotalLabelProp: fluidui.NewProperty("总流量"),
		sortNameLabelProp:  fluidui.NewProperty("名称"),
		sortDownVarProp:    fluidui.NewProperty(fluidui.Default),
		sortUpVarProp:      fluidui.NewProperty(fluidui.Outline),
		sortTotalVarProp:   fluidui.NewProperty(fluidui.Outline),
		sortNameVarProp:    fluidui.NewProperty(fluidui.Outline),
	}
	c.syncMiniButton()
	c.queryProp.Watch(func(_ string) {
		c.rebuildFiltered()
	})
	return c
}

func (c *controller) attach(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	bindVariant(v.UI, sortBtnDownID, c.sortDownVarProp)
	bindVariant(v.UI, sortBtnUpID, c.sortUpVarProp)
	bindVariant(v.UI, sortBtnTotalID, c.sortTotalVarProp)
	bindVariant(v.UI, sortBtnNameID, c.sortNameVarProp)
	bindVariant(v.UI, miniBtnID, c.miniBtnVarProp)

	prevClose := v.Close
	v.Close = func() {
		c.stop()
		if prevClose != nil {
			prevClose()
		}
	}

	c.startPolling()
	c.refresh()
}

func (c *controller) startPolling() {
	c.mu.Lock()
	if c.started {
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

func (c *controller) stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
}

func (c *controller) refresh() {
	c.syncMiniButton()
	c.sampleAsync()
}

func (c *controller) sampleAsync() {
	c.mu.Lock()
	if c.inFlight {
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
			c.statusBadgeProp.Set("监控未连接")
			c.bannerTextProp.Set("网络监控服务未初始化")
			c.bannerVisProp.Set(true)
			c.emptyMsgProp.Set("网络监控服务不可用")
			c.showEmptyProp.Set(true)
			c.invalidate()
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
	c.rawProcs = snap.Processes
	c.mu.Unlock()

	c.downSpeedProp.Set(fluiduiapp.FormatRate(snap.DownloadBytesPerSecond))
	c.upSpeedProp.Set(fluiduiapp.FormatRate(snap.UploadBytesPerSecond))
	c.totalTrafficProp.Set(fmt.Sprintf("↓ %s  ↑ %s", fluiduiapp.FormatBytes(int64(totalRx)), fluiduiapp.FormatBytes(int64(totalTx))))
	c.activeProcsProp.Set(fmt.Sprintf("%d 个 · %d 连接", snap.ProcessCount, snap.ConnectionCount))
	c.syncMiniButton()

	if snap.LastError != "" {
		c.statusBadgeProp.Set("采样异常")
		c.bannerTextProp.Set("采样提示：" + snap.LastError)
		c.bannerVisProp.Set(true)
	} else {
		c.statusBadgeProp.Set("实时监控")
		c.bannerVisProp.Set(false)
	}

	c.rebuildFiltered()
}

func (c *controller) rebuildFiltered() {
	query := strings.TrimSpace(c.queryProp.Get())

	c.mu.Lock()
	procs := append([]networkmonitor.ProcessTraffic(nil), c.rawProcs...)
	sortBy := c.sortBy
	sortDesc := c.sortDesc
	c.mu.Unlock()

	rows := filterAndSortProcesses(procs, query, sortBy, sortDesc)
	c.filteredProp.Set(rows)
	if len(rows) == 0 {
		if query != "" {
			c.emptyMsgProp.Set("没有匹配的进程或 PID")
		} else {
			c.emptyMsgProp.Set("当前没有活跃的网络进程")
		}
		c.showEmptyProp.Set(true)
	} else {
		c.showEmptyProp.Set(false)
	}

	c.footerInfoProp.Set(fmt.Sprintf("1s 自动刷新 · 显示 %d / %d 个进程", len(rows), len(procs)))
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
	sortBy := c.sortBy
	sortDesc := c.sortDesc
	c.mu.Unlock()

	c.updateSortButtons(sortBy, sortDesc)
	c.rebuildFiltered()
}

func (c *controller) updateSortButtons(active sortField, desc bool) {
	arrow := " ↓"
	if !desc {
		arrow = " ↑"
	}
	setBtn := func(field sortField, base string, labelProp *fluidui.Property[string], varProp *fluidui.Property[fluidui.Variant]) {
		if active == field {
			labelProp.Set(base + arrow)
			varProp.Set(fluidui.Default)
		} else {
			labelProp.Set(base)
			varProp.Set(fluidui.Outline)
		}
	}
	setBtn(sortDown, "下载", c.sortDownLabelProp, c.sortDownVarProp)
	setBtn(sortUp, "上传", c.sortUpLabelProp, c.sortUpVarProp)
	setBtn(sortTotal, "总流量", c.sortTotalLabelProp, c.sortTotalVarProp)
	setBtn(sortName, "名称", c.sortNameLabelProp, c.sortNameVarProp)
}

func (c *controller) toggleMini() {
	visible := c.deps.MiniVisible != nil && c.deps.MiniVisible()
	if visible {
		if c.deps.CloseMini != nil {
			_ = c.deps.CloseMini()
		}
	} else {
		if c.deps.OpenMini != nil {
			_ = c.deps.OpenMini()
		}
	}
	c.syncMiniButton()
	c.invalidate()
}

func (c *controller) syncMiniButton() {
	if c.deps.MiniVisible != nil && c.deps.MiniVisible() {
		c.miniBtnTextProp.Set("关闭迷你浮窗")
		c.miniBtnVarProp.Set(fluidui.Secondary)
	} else {
		c.miniBtnTextProp.Set("打开迷你浮窗")
		c.miniBtnVarProp.Set(fluidui.Outline)
	}
}

func (c *controller) invalidate() {
	c.mu.Lock()
	v := c.view
	c.mu.Unlock()
	if v != nil {
		v.Invalidate()
	}
}

func (c *controller) resolveIcon(row processRow) *fluidui.Bitmap {
	cacheKey := row.IconURL
	if cacheKey == "" {
		cacheKey = row.Path
	}
	if cacheKey == "" {
		return nil
	}
	if bmp, ok := c.icons.get(cacheKey); ok {
		return bmp
	}
	if row.IconURL != "" {
		if bmp := fluiduiapp.DecodeDataURLBitmap(row.IconURL); bmp != nil {
			c.icons.set(cacheKey, bmp)
			return bmp
		}
	}
	if c.deps.FileSearch != nil && row.Path != "" {
		if asset := c.deps.FileSearch.ResolveFileIcon(row.Path); asset != nil && asset.CacheKey != "" {
			if pngBytes, ok := c.deps.FileSearch.ResolveFileIconPNG(asset.CacheKey); ok && len(pngBytes) > 0 {
				if bmp := fluiduiapp.DecodePNGBytes(pngBytes); bmp != nil {
					c.icons.set(cacheKey, bmp)
					return bmp
				}
			}
		}
	}
	return nil
}

func (c *controller) buildTree() fluidui.Element {
	header := fluiduiapp.PageHeader(
		"进程网络监控",
		"各进程实时 TCP / UDP 上下行速率与流量统计 · 1s 刷新",
		fluidui.NewBadge("实时监控", fluidui.Secondary).BindText(c.statusBadgeProp),
		fluidui.Button("刷新").Variant(fluidui.Outline).Small().OnClick(c.refresh),
		fluidui.Button("打开迷你浮窗").ID(miniBtnID).Variant(fluidui.Outline).Small().
			BindText(c.miniBtnTextProp).
			OnClick(c.toggleMini),
	)

	statsRow := fluidui.FlexRow(
		fluiduiapp.StatCard("实时下载", c.downSpeedProp),
		fluiduiapp.StatCard("实时上传", c.upSpeedProp),
		fluiduiapp.StatCard("累计接收 / 发送", c.totalTrafficProp),
		fluiduiapp.StatCard("活跃进程", c.activeProcsProp),
	).Gap(10).NoShrink()

	searchBox := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Search, fluidui.IconOptions{Color: fluiduiapp.ColorMuted, StrokeWidth: 1.9}).
			Width(fluidui.Px(16)).Height(fluidui.Px(16)).NoShrink(),
		fluidui.Input().
			Placeholder("筛选进程名、PID 或路径...").
			BindValue(c.queryProp).
			Grow(1),
	).Gap(8).Align(fluidui.AlignCenter).Grow(1).MinWidth(fluidui.Px(180))

	sortRow := fluidui.FlexRow(
		fluidui.Text("排序:").FontSize(12).Muted().NoShrink(),
		fluidui.Button("下载 ↓").ID(sortBtnDownID).Variant(fluidui.Default).Small().
			BindText(c.sortDownLabelProp).
			OnClick(func() { c.toggleSort(sortDown) }),
		fluidui.Button("上传").ID(sortBtnUpID).Variant(fluidui.Outline).Small().
			BindText(c.sortUpLabelProp).
			OnClick(func() { c.toggleSort(sortUp) }),
		fluidui.Button("总流量").ID(sortBtnTotalID).Variant(fluidui.Outline).Small().
			BindText(c.sortTotalLabelProp).
			OnClick(func() { c.toggleSort(sortTotal) }),
		fluidui.Button("名称").ID(sortBtnNameID).Variant(fluidui.Outline).Small().
			BindText(c.sortNameLabelProp).
			OnClick(func() { c.toggleSort(sortName) }),
	).Gap(6).Align(fluidui.AlignCenter).NoShrink()

	toolbar := fluidui.FlexRow(searchBox, sortRow).
		Padding(10, 14).
		Gap(12).
		Align(fluidui.AlignCenter).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	tableHead := fluidui.FlexRow(
		fluidui.Text("进程 / 路径").FontSize(11.5).Weight(600).Muted().Grow(1).MinWidth(fluidui.Px(180)),
		fluidui.Text("PID").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(74)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text("下载速率").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(102)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text("上传速率").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(102)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text("累计流量").FontSize(11.5).Weight(600).Muted().Width(fluidui.Px(108)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
	).
		Padding(8, 14).
		Gap(10).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).
		NoShrink()

	procList := fluidui.List(c.filteredProp, c.renderProcessRow).
		Key(func(r processRow) string { return r.Key }).
		Grow(1)

	emptyState := fluidui.FlexColumn(
		fluidui.NewIcon(lucide.Activity, fluidui.IconOptions{Color: fluiduiapp.ColorMuted}).Width(fluidui.Px(24)).Height(fluidui.Px(24)),
		fluidui.Text("").BindText(c.emptyMsgProp).FontSize(13).Muted(),
	).Center().Gap(8).Grow(1).BindVisible(c.showEmptyProp)

	tableCard := fluidui.FlexColumn(
		tableHead,
		fluiduiapp.DividerH(),
		procList,
		emptyState,
	).
		Grow(1).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		ClipContent(true)

	body := fluidui.FlexColumn(
		statsRow,
		toolbar,
		tableCard,
	).
		Padding(14, 18).
		Gap(12).
		Grow(1).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)

	footer := fluidui.FlexRow(
		fluidui.Text("").BindText(c.footerInfoProp).FontSize(11.5).Muted().Grow(1).Truncate(true),
		fluidui.Text("TCP / UDP · IPv4 / IPv6").FontSize(11.5).Muted().NoShrink(),
	).
		Padding(8, 18).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		NoShrink()

	return fluidui.FlexColumn(
		header,
		fluiduiapp.DividerH(),
		body,
		fluiduiapp.DividerH(),
		footer,
		fluiduiapp.FloatingTip(bannerTextID, c.bannerTextProp, c.bannerVisProp),
	).Fill().Background(fluidui.Solid(fluiduiapp.ColorShellBg))
}

func (c *controller) renderProcessRow(r processRow) fluidui.Element {
	var iconElem fluidui.Element
	if bmp := c.resolveIcon(r); bmp != nil {
		iconElem = fluidui.Image(bmp).Fit(fluidui.ImageContain).Width(fluidui.Px(20)).Height(fluidui.Px(20)).NoShrink()
	} else {
		iconElem = fluidui.NewIcon(lucide.AppWindow, fluidui.IconOptions{
			Color:       fluiduiapp.ColorPrimary,
			StrokeWidth: 1.8,
		}).Width(fluidui.Px(16)).Height(fluidui.Px(16)).NoShrink()
	}

	iconBox := fluidui.FlexRow(iconElem).
		Width(fluidui.Px(28)).Height(fluidui.Px(28)).
		Center().
		Radius(7).
		Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).
		NoShrink()

	pathLabel := r.Path
	if pathLabel == "" {
		if r.ConnectionCnt > 0 {
			pathLabel = fmt.Sprintf("%d 条活动连接", r.ConnectionCnt)
		} else {
			pathLabel = "-"
		}
	}

	nameCol := fluidui.FlexColumn(
		fluidui.Text(r.Name).FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground).Truncate(true),
		fluidui.Text(pathLabel).FontSize(11).Muted().Truncate(true),
	).Gap(1).Grow(1).MinWidth(fluidui.Px(0))

	procCell := fluidui.FlexRow(iconBox, nameCol).
		Gap(10).
		Align(fluidui.AlignCenter).
		Grow(1).
		MinWidth(fluidui.Px(180))

	pidText := "系统"
	if r.PID > 0 {
		pidText = strconv.FormatUint(uint64(r.PID), 10)
	}

	downColor := fluiduiapp.ColorMuted
	if r.DownRate > 0 {
		downColor = fluiduiapp.ColorPrimary
	}
	upColor := fluiduiapp.ColorMuted
	if r.UpRate > 0 {
		upColor = fluiduiapp.ColorInfo
	}

	return fluidui.FlexRow(
		procCell,
		fluidui.Text(pidText).FontSize(12).Muted().WithFontFamily(fluidui.MonospaceFont).Width(fluidui.Px(74)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text("↓ "+fluiduiapp.FormatRate(r.DownRate)).FontSize(12).Weight(600).Color(downColor).WithFontFamily(fluidui.MonospaceFont).Width(fluidui.Px(102)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text("↑ "+fluiduiapp.FormatRate(r.UpRate)).FontSize(12).Weight(600).Color(upColor).WithFontFamily(fluidui.MonospaceFont).Width(fluidui.Px(102)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
		fluidui.Text(fluiduiapp.FormatBytes(int64(r.TotalBytes))).FontSize(12).Color(fluiduiapp.ColorForeground).WithFontFamily(fluidui.MonospaceFont).Width(fluidui.Px(108)).TextAlign(fluidui.TextAlignEnd).NoShrink(),
	).
		Padding(6, 6).
		Gap(10).
		Align(fluidui.AlignCenter).
		Fluid()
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

func bindVariant(ui *fluidui.UI, id string, prop *fluidui.Property[fluidui.Variant]) {
	if ui == nil || prop == nil || id == "" {
		return
	}
	_, _ = fluidui.Bind(ui, id, prop, fluidui.Target[fluidui.Variant]{
		Name:   "variant",
		OneWay: true,
		Apply: func(_ *fluidui.UI, w *fluidui.Widget, v fluidui.Variant) error {
			w.Variant = v
			return nil
		},
	})
}

// miniController backs the frameless transparent network speed pill.
type miniController struct {
	deps Deps

	mu       sync.Mutex
	view     *fluidwin.View
	inFlight bool
	started  bool
	stopOnce sync.Once
	stopCh   chan struct{}

	downProp *fluidui.Property[string]
	upProp   *fluidui.Property[string]
}

// NewMiniContent builds the compact frameless transparent network speed pill view.
func NewMiniContent(deps Deps) (application.Content, func()) {
	mc := &miniController{
		deps:     deps,
		stopCh:   make(chan struct{}),
		downProp: fluidui.NewProperty("↓ 0 B/s"),
		upProp:   fluidui.NewProperty("↑ 0 B/s"),
	}
	content := fluidwin.Content(
		mc.buildTree,
		fluidwin.WithView(func(v *fluidwin.View) {
			v.ShowTheme(fluiduiapp.TransparentTheme())
			mc.attach(v)
		}),
	)
	return content, mc.refresh
}

func (m *miniController) attach(v *fluidwin.View) {
	m.mu.Lock()
	m.view = v
	m.mu.Unlock()

	prevClose := v.Close
	v.Close = func() {
		m.stop()
		if prevClose != nil {
			prevClose()
		}
	}

	m.startPolling()
	m.refresh()
}

func (m *miniController) startPolling() {
	m.mu.Lock()
	if m.started {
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

func (m *miniController) stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

func (m *miniController) refresh() {
	m.mu.Lock()
	if m.inFlight {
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
		if monitor == nil {
			m.downProp.Set("↓ 0 B/s")
			m.upProp.Set("↑ 0 B/s")
			m.invalidate()
			return
		}
		snap := monitor.Snapshot()
		m.downProp.Set("↓ " + fluiduiapp.FormatRate(snap.DownloadBytesPerSecond))
		m.upProp.Set("↑ " + fluiduiapp.FormatRate(snap.UploadBytesPerSecond))
		m.invalidate()
	}()
}

func (m *miniController) invalidate() {
	m.mu.Lock()
	v := m.view
	m.mu.Unlock()
	if v != nil {
		v.Invalidate()
	}
}

func (m *miniController) buildTree() fluidui.Element {
	pill := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Wifi, fluidui.IconOptions{
			Color:       fluiduiapp.ColorPrimary,
			StrokeWidth: 2,
		}).Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
		fluidui.Text("↓ 0 B/s").
			BindText(m.downProp).
			FontSize(12).
			Weight(600).
			Color(fluiduiapp.ColorPrimary).
			WithFontFamily(fluidui.MonospaceFont).
			NoShrink(),
		fluidui.Text("·").FontSize(11).Muted().NoShrink(),
		fluidui.Text("↑ 0 B/s").
			BindText(m.upProp).
			FontSize(12).
			Weight(600).
			Color(fluiduiapp.ColorInfo).
			WithFontFamily(fluidui.MonospaceFont).
			NoShrink(),
	).
		Padding(6, 12).
		Gap(8).
		Center().
		Radius(999).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorderStrong)).
		Fill()

	return fluidui.FlexRow(pill).Fill().Padding(3)
}
