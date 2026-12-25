package airplay

import (
	"fmt"
	"image/color"
	"strings"
	"sync"
	"time"

	airplaysvc "fancun/internal/airplay"
	"fancun/internal/contracts"
	"fancun/internal/fluiduiapp"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/fluidui"
	"github.com/wailsapp/wails/v3/pkg/fluidui/lucide"
	fluidwin "github.com/wailsapp/wails/v3/pkg/fluidui/window"
)

const (
	pollInterval = 1500 * time.Millisecond

	bannerTextID = "airplay-banner-text"
	fps30BtnID   = "airplay-fps-30"
	fps60BtnID   = "airplay-fps-60"
)

type Deps struct {
	AirPlay  *airplaysvc.Service
	CopyText func(string) bool
}

type logEntry struct {
	Key  string
	Line int
	Text string
}

type controller struct {
	deps Deps

	mu          sync.Mutex
	view        *fluidwin.View
	lastStatus  airplaysvc.Status
	lastLogText string
	busy        bool
	inFlight    bool
	started     bool
	stopOnce    sync.Once
	stopCh      chan struct{}

	// Reactive properties
	stateBadgeProp    *fluidui.Property[string]
	headingProp       *fluidui.Property[string]
	descProp          *fluidui.Property[string]
	receiverNameProp  *fluidui.Property[string]
	pinProp           *fluidui.Property[string]
	streamInfoProp    *fluidui.Property[string]
	runtimeInfoProp   *fluidui.Property[string]
	runningProp       *fluidui.Property[bool]
	stoppedProp       *fluidui.Property[bool]
	hasPinProp        *fluidui.Property[bool]
	startEnabledProp  *fluidui.Property[bool]
	stopEnabledProp   *fluidui.Property[bool]
	notBusyProp       *fluidui.Property[bool]
	firewallEnProp    *fluidui.Property[bool]
	showLanHintProp   *fluidui.Property[bool]
	lanHintTextProp   *fluidui.Property[string]
	bannerTextProp    *fluidui.Property[string]
	bannerVisProp     *fluidui.Property[bool]
	bannerColorProp   *fluidui.Property[color.NRGBA]
	bannerTimer       *time.Timer
	fps30VarProp      *fluidui.Property[fluidui.Variant]
	fps60VarProp      *fluidui.Property[fluidui.Variant]
	controlPhaseProp  *fluidui.Property[string]
	controlDetailProp *fluidui.Property[string]
	controlErrProp    *fluidui.Property[string]
	controlErrVisProp *fluidui.Property[bool]
	controlBtnLblProp *fluidui.Property[string]
	controlBtnEnProp  *fluidui.Property[bool]
	logPathProp       *fluidui.Property[string]
	logLinesProp      *fluidui.Property[[]logEntry]
	logEmptyProp      *fluidui.Property[bool]
}

// NewContent builds the FluidUI iPhone AirPlay mirror & control center view and returns a refresh callback.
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
	return &controller{
		deps:              deps,
		stopCh:            make(chan struct{}),
		stateBadgeProp:    fluidui.NewProperty("读取中"),
		headingProp:       fluidui.NewProperty("正在读取接收状态..."),
		descProp:          fluidui.NewProperty("请稍候，正在检查 AirPlay 接收组件状态。"),
		receiverNameProp:  fluidui.NewProperty("-"),
		pinProp:           fluidui.NewProperty("-"),
		streamInfoProp:    fluidui.NewProperty("等待连接"),
		runtimeInfoProp:   fluidui.NewProperty("30 fps · 未运行"),
		runningProp:       fluidui.NewProperty(false),
		stoppedProp:       fluidui.NewProperty(true),
		hasPinProp:        fluidui.NewProperty(false),
		startEnabledProp:  fluidui.NewProperty(false),
		stopEnabledProp:   fluidui.NewProperty(false),
		notBusyProp:       fluidui.NewProperty(true),
		firewallEnProp:    fluidui.NewProperty(false),
		showLanHintProp:   fluidui.NewProperty(true),
		lanHintTextProp:   fluidui.NewProperty("确保 iPhone 与本机连接同一局域网；若控制中心搜不到此电脑，可点击放行 Windows 防火墙。"),
		bannerTextProp:    fluidui.NewProperty(""),
		bannerVisProp:     fluidui.NewProperty(false),
		bannerColorProp:   fluidui.NewProperty(fluiduiapp.ColorPrimaryInk),
		fps30VarProp:      fluidui.NewProperty(fluidui.Default),
		fps60VarProp:      fluidui.NewProperty(fluidui.Outline),
		controlPhaseProp:  fluidui.NewProperty("控制状态读取中"),
		controlDetailProp: fluidui.NewProperty("投屏连接后自动开启蓝牙控制"),
		controlErrProp:    fluidui.NewProperty(""),
		controlErrVisProp: fluidui.NewProperty(false),
		controlBtnLblProp: fluidui.NewProperty("打开手机控制"),
		controlBtnEnProp:  fluidui.NewProperty(false),
		logPathProp:       fluidui.NewProperty(""),
		logLinesProp:      fluidui.NewProperty([]logEntry(nil)),
		logEmptyProp:      fluidui.NewProperty(true),
	}
}

func (c *controller) attach(v *fluidwin.View) {
	c.mu.Lock()
	c.view = v
	c.mu.Unlock()

	fluiduiapp.BindAccentColor(v.UI, bannerTextID, c.bannerColorProp)
	bindVariant(v.UI, fps30BtnID, c.fps30VarProp)
	bindVariant(v.UI, fps60BtnID, c.fps60VarProp)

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
				c.pollAsync()
			}
		}
	}()
}

func (c *controller) stop() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	c.mu.Lock()
	if c.bannerTimer != nil {
		c.bannerTimer.Stop()
		c.bannerTimer = nil
	}
	c.view = nil
	c.mu.Unlock()
}

func (c *controller) refresh() {
	c.pollAsync()
}

func (c *controller) pollAsync() {
	c.mu.Lock()
	if c.inFlight {
		c.mu.Unlock()
		return
	}
	c.inFlight = true
	svc := c.deps.AirPlay
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			c.inFlight = false
			c.mu.Unlock()
		}()

		if svc == nil {
			c.stateBadgeProp.Set("服务未就绪")
			c.headingProp.Set("投屏服务未初始化")
			c.descProp.Set("当前实例未注入 AirPlay 接收服务。")
			c.showBanner("AirPlay 服务未初始化", true)
			c.invalidate()
			return
		}

		status := svc.Status()
		logs, logErr := svc.Logs()
		if logErr != nil && logs == "" {
			logs = "读取日志失败：" + logErr.Error()
		}
		c.applyState(status, logs)
	}()
}

func (c *controller) applyState(status airplaysvc.Status, logs string) {
	c.mu.Lock()
	c.lastStatus = status
	c.lastLogText = logs
	busy := c.busy
	c.mu.Unlock()

	c.stateBadgeProp.Set(status.StateLabel())
	heading, desc := describeStatus(status)
	c.headingProp.Set(heading)
	c.descProp.Set(desc)

	if status.ReceiverName != "" {
		c.receiverNameProp.Set(status.ReceiverName)
	} else {
		c.receiverNameProp.Set("-")
	}

	if status.Running && status.PIN != "" {
		c.pinProp.Set(status.PIN)
		c.hasPinProp.Set(true)
	} else {
		c.pinProp.Set("-")
		c.hasPinProp.Set(false)
	}

	c.streamInfoProp.Set(formatStreamInfo(status))
	c.runtimeInfoProp.Set(formatRuntimeInfo(status))

	c.runningProp.Set(status.Running)
	c.stoppedProp.Set(!status.Running)
	c.startEnabledProp.Set(!busy && status.Ready && !status.Running)
	c.stopEnabledProp.Set(!busy && status.Running)
	c.notBusyProp.Set(!busy)
	c.firewallEnProp.Set(!busy && status.Ready)

	if status.FrameRate == 60 {
		c.fps30VarProp.Set(fluidui.Outline)
		c.fps60VarProp.Set(fluidui.Default)
	} else {
		c.fps30VarProp.Set(fluidui.Default)
		c.fps60VarProp.Set(fluidui.Outline)
	}

	// Show firewall / LAN hint banner when component missing or not yet actively mirroring.
	if !status.Ready {
		c.lanHintTextProp.Set("投屏接收组件缺失或未就绪，请检查安装包中的 uxplay 运行时。")
		c.showLanHintProp.Set(true)
	} else if !status.Running || status.Phase != "mirroring" {
		c.lanHintTextProp.Set("确保 iPhone 与本机处于同一局域网；若 iPhone 搜不到此电脑，请点击右侧放行 Windows 防火墙。")
		c.showLanHintProp.Set(true)
	} else {
		c.showLanHintProp.Set(false)
	}

	if status.LastError != "" {
		c.showBanner(status.LastError, true)
	}

	c.controlPhaseProp.Set(controlPhaseLabel(status))
	c.controlDetailProp.Set(controlDetailText(status.Control))
	if status.Control.LastError != "" {
		c.controlErrProp.Set(status.Control.LastError)
		c.controlErrVisProp.Set(true)
	} else {
		c.controlErrProp.Set("")
		c.controlErrVisProp.Set(false)
	}
	if status.Control.Running {
		c.controlBtnLblProp.Set("打开手机控制设置")
	} else {
		c.controlBtnLblProp.Set("启动蓝牙控制")
	}
	c.controlBtnEnProp.Set(!busy && status.ControlReady && status.Control.Phase != "closing")

	c.logPathProp.Set(status.LogPath)
	entries := splitLogEntries(logs)
	c.logLinesProp.Set(entries)
	c.logEmptyProp.Set(len(entries) == 0)

	c.invalidate()
}

func (c *controller) runAction(label string, fn func(*airplaysvc.Service) contracts.ActionResult) {
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return
	}
	svc := c.deps.AirPlay
	if svc == nil {
		c.mu.Unlock()
		c.showBanner("AirPlay 服务未初始化", true)
		c.invalidate()
		return
	}
	c.busy = true
	c.mu.Unlock()

	c.notBusyProp.Set(false)
	c.startEnabledProp.Set(false)
	c.stopEnabledProp.Set(false)
	c.firewallEnProp.Set(false)
	c.controlBtnEnProp.Set(false)
	c.showBanner(label+"...", false)
	c.invalidate()

	go func() {
		res := fn(svc)

		c.mu.Lock()
		c.busy = false
		c.mu.Unlock()

		if res.Message != "" {
			c.showBanner(res.Message, !res.OK)
		}
		c.pollAsync()
	}()
}

func (c *controller) copyText(text, label string) {
	if strings.TrimSpace(text) == "" {
		c.showBanner(label+"为空，无可复制内容", true)
		c.invalidate()
		return
	}
	if c.deps.CopyText == nil {
		c.showBanner("当前环境未接入剪贴板复制能力", true)
		c.invalidate()
		return
	}
	if c.deps.CopyText(text) {
		c.showBanner("已复制"+label, false)
	} else {
		c.showBanner("复制"+label+"失败", true)
	}
	c.invalidate()
}

func (c *controller) copyDiagnostics() {
	c.mu.Lock()
	svc := c.deps.AirPlay
	c.mu.Unlock()
	if svc == nil {
		c.showBanner("AirPlay 服务未初始化", true)
		c.invalidate()
		return
	}
	c.showBanner("正在收集诊断信息...", false)
	c.invalidate()

	go func() {
		text, err := svc.Diagnostics()
		if err != nil {
			c.showBanner("读取诊断信息失败："+err.Error(), true)
			c.invalidate()
			return
		}
		c.copyText(text, "投屏诊断信息")
	}()
}

func (c *controller) showBanner(msg string, isErr bool) {
	msg = strings.TrimSpace(msg)
	c.bannerTextProp.Set(msg)
	if isErr {
		c.bannerColorProp.Set(fluiduiapp.ColorDanger)
	} else {
		c.bannerColorProp.Set(fluiduiapp.ColorPrimaryInk)
	}
	visible := msg != ""
	c.bannerVisProp.Set(visible)
	c.invalidate()

	c.mu.Lock()
	if c.bannerTimer != nil {
		c.bannerTimer.Stop()
		c.bannerTimer = nil
	}
	if visible {
		wait := 3500 * time.Millisecond
		if isErr {
			wait = 5 * time.Second
		}
		c.bannerTimer = time.AfterFunc(wait, func() {
			c.bannerVisProp.Set(false)
			c.invalidate()
		})
	}
	c.mu.Unlock()
}

func (c *controller) invalidate() {
	c.mu.Lock()
	v := c.view
	c.mu.Unlock()
	if v != nil {
		v.Invalidate()
	}
}

func (c *controller) buildTree() fluidui.Element {
	header := fluiduiapp.PageHeader(
		"iPhone 投屏",
		"AirPlay 屏幕镜像、音频接收与蓝牙反控中心",
		fluidui.NewBadge("读取中", fluidui.Secondary).BindText(c.stateBadgeProp),
		fluidui.Button("刷新状态").Variant(fluidui.Outline).Small().
			BindEnabled(c.notBusyProp).
			OnClick(c.refresh),
		fluidui.Button("复制诊断").Variant(fluidui.Outline).Small().
			BindEnabled(c.notBusyProp).
			OnClick(c.copyDiagnostics),
	)

	lanHintBanner := fluidui.FlexRow(
		fluidui.NewIcon(lucide.ShieldCheck, fluidui.IconOptions{
			Color:       fluiduiapp.ColorWarning,
			StrokeWidth: 1.9,
		}).Width(fluidui.Px(16)).Height(fluidui.Px(16)).NoShrink(),
		fluidui.Text("").BindText(c.lanHintTextProp).FontSize(12).Color(fluiduiapp.ColorWarning).Grow(1).Truncate(true),
		fluidui.Button("允许局域网投屏").Variant(fluidui.Outline).Small().
			BindEnabled(c.firewallEnProp).
			OnClick(func() {
				c.runAction("正在请求放行局域网防火墙", func(s *airplaysvc.Service) contracts.ActionResult {
					return s.Execute("firewall")
				})
			}),
	).
		Padding(8, 12).
		Gap(10).
		Align(fluidui.AlignCenter).
		Radius(8).
		Background(fluidui.Solid(fluiduiapp.ColorWarningSoft)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		BindVisible(c.showLanHintProp).
		NoShrink()

	// Left Column: Connection Status & Device Info Cards
	startBtn := fluidui.Button("启动投屏").
		Variant(fluidui.Default).
		BindVisible(c.stoppedProp).
		BindEnabled(c.startEnabledProp).
		OnClick(func() {
			c.runAction("正在启动 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
				return s.Start()
			})
		})

	stopBtn := fluidui.Button("停止接收").
		Variant(fluidui.Destructive).
		BindVisible(c.runningProp).
		BindEnabled(c.stopEnabledProp).
		OnClick(func() {
			c.runAction("正在停止 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
				return s.Stop()
			})
		})

	copyNameBtn := fluidui.Button("复制接收名称").Variant(fluidui.Outline).Small().OnClick(func() {
		c.copyText(c.receiverNameProp.Get(), "接收名称")
	})

	copyPinBtn := fluidui.Button("复制配对码").Variant(fluidui.Outline).Small().
		BindVisible(c.hasPinProp).
		OnClick(func() {
			c.copyText(c.pinProp.Get(), "配对码")
		})

	heroCard := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.FlexRow(
				fluidui.NewIcon(lucide.Airplay, fluidui.IconOptions{
					Color:       fluiduiapp.ColorPrimary,
					StrokeWidth: 1.9,
				}).Width(fluidui.Px(20)).Height(fluidui.Px(20)),
			).Width(fluidui.Px(38)).Height(fluidui.Px(38)).Center().Radius(10).Background(fluidui.Solid(fluiduiapp.ColorPrimarySoft)).NoShrink(),
			fluidui.FlexColumn(
				fluidui.Text("").BindText(c.headingProp).FontSize(16).Weight(700).Color(fluiduiapp.ColorForeground).Truncate(true),
				fluidui.Text("").BindText(c.descProp).FontSize(12).Muted().Truncate(true),
			).Gap(2).Grow(1).MinWidth(fluidui.Px(0)),
		).Gap(12).Align(fluidui.AlignCenter),
		fluidui.FlexRow(startBtn, stopBtn, copyNameBtn, copyPinBtn).Gap(8).Align(fluidui.AlignCenter),
	).
		Padding(14, 16).
		Gap(12).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	infoCardsRow1 := fluidui.FlexRow(
		fluiduiapp.StatCard("接收名称", c.receiverNameProp),
		fluiduiapp.StatCard("配对码 (PIN)", c.pinProp),
	).Gap(10).NoShrink()

	infoCardsRow2 := fluidui.FlexRow(
		fluiduiapp.StatCard("设备与画面", c.streamInfoProp),
		fluiduiapp.StatCard("帧率与进程", c.runtimeInfoProp),
	).Gap(10).NoShrink()

	leftCol := fluidui.FlexColumn(
		heroCard,
		infoCardsRow1,
		infoCardsRow2,
	).Gap(10).Grow(1).MinWidth(fluidui.Px(0))

	// Right Column: FPS Selector & iPhone Bluetooth Control Card
	fpsCard := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Monitor, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary, StrokeWidth: 1.9}).
				Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("帧率上限").FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.FlexRow(
			fluidui.Button("30 fps · 省带宽").ID(fps30BtnID).Variant(fluidui.Default).Small().
				BindEnabled(c.notBusyProp).
				Grow(1).
				OnClick(func() {
					c.runAction("正在切换至 30 fps", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.SetFrameRate(30)
					})
				}),
			fluidui.Button("60 fps · 更流畅").ID(fps60BtnID).Variant(fluidui.Outline).Small().
				BindEnabled(c.notBusyProp).
				Grow(1).
				OnClick(func() {
					c.runAction("正在切换至 60 fps", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.SetFrameRate(60)
					})
				}),
		).Gap(8),
		fluidui.Text("运行中切换帧率将自动重启接收并刷新配对码。").FontSize(11).Muted(),
	).
		Padding(12, 14).
		Gap(8).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	controlCard := fluidui.FlexColumn(
		fluidui.FlexRow(
			fluidui.NewIcon(lucide.Smartphone, fluidui.IconOptions{Color: fluiduiapp.ColorPrimary, StrokeWidth: 1.9}).
				Width(fluidui.Px(15)).Height(fluidui.Px(15)).NoShrink(),
			fluidui.Text("iPhone 蓝牙控制").FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground),
		).Gap(6).Align(fluidui.AlignCenter),
		fluidui.Text("").BindText(c.controlPhaseProp).FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).Truncate(true),
		fluidui.Text("").BindText(c.controlDetailProp).FontSize(11.5).Muted().Truncate(true),
		fluidui.Text("").BindText(c.controlErrProp).FontSize(11.5).Color(fluiduiapp.ColorDanger).BindVisible(c.controlErrVisProp).Truncate(true),
		fluidui.Button("打开手机控制").
			Variant(fluidui.Outline).
			Small().
			BindText(c.controlBtnLblProp).
			BindEnabled(c.controlBtnEnProp).
			OnClick(func() {
				c.runAction("正在打开手机控制", func(s *airplaysvc.Service) contracts.ActionResult {
					return s.OpenControl()
				})
			}),
	).
		Padding(12, 14).
		Gap(7).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		NoShrink()

	rightCol := fluidui.FlexColumn(
		fpsCard,
		controlCard,
	).Gap(10).Width(fluidui.Px(290)).NoShrink()

	topColumns := fluidui.FlexRow(leftCol, rightCol).Gap(12).NoShrink()

	// Bottom Live Scrollable Logs View
	logsHeader := fluidui.FlexRow(
		fluidui.NewIcon(lucide.Terminal, fluidui.IconOptions{Color: fluiduiapp.ColorMuted, StrokeWidth: 1.9}).
			Width(fluidui.Px(14)).Height(fluidui.Px(14)).NoShrink(),
		fluidui.Text("接收运行日志").FontSize(12.5).Weight(600).Color(fluiduiapp.ColorForeground).NoShrink(),
		fluidui.Text("").BindText(c.logPathProp).FontSize(11).Muted().Grow(1).Truncate(true),
		fluidui.Button("复制日志").Variant(fluidui.Outline).Small().OnClick(func() {
			c.mu.Lock()
			text := c.lastLogText
			c.mu.Unlock()
			c.copyText(text, "投屏日志")
		}),
	).
		Padding(8, 12).
		Gap(8).
		Align(fluidui.AlignCenter).
		Background(fluidui.Solid(fluiduiapp.ColorSubtleBg)).
		NoShrink()

	logsList := fluidui.List(c.logLinesProp, renderLogRow).
		Key(func(e logEntry) string { return e.Key }).
		Grow(1)

	logsEmpty := fluidui.FlexColumn(
		fluidui.Text("暂无投屏日志（启动接收服务后自动刷新）").FontSize(12).Muted(),
	).Center().Grow(1).BindVisible(c.logEmptyProp)

	logsCard := fluidui.FlexColumn(
		logsHeader,
		fluiduiapp.DividerH(),
		logsList,
		logsEmpty,
	).
		Grow(1).
		MinHeight(fluidui.Px(150)).
		Radius(10).
		Background(fluidui.Solid(fluiduiapp.ColorSurfaceBg)).
		Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
		ClipContent(true)

	body := fluidui.FlexColumn(
		lanHintBanner,
		topColumns,
		logsCard,
	).
		Padding(14, 18).
		Gap(12).
		Grow(1).
		Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
		ClipContent(true)

	footer := fluidui.FlexRow(
		fluidui.Text("关闭此窗口后仍可继续投屏；退出 Fancun 时停止接收。").FontSize(11.5).Muted().Grow(1).Truncate(true),
		fluidui.Text("1.5s 状态同步 · AirPlay").FontSize(11.5).Muted().NoShrink(),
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

func renderLogRow(e logEntry) fluidui.Element {
	return fluidui.FlexRow(
		fluidui.Text(fmt.Sprintf("%3d", e.Line)).
			FontSize(11).
			Muted().
			WithFontFamily(fluidui.MonospaceFont).
			Width(fluidui.Px(34)).
			TextAlign(fluidui.TextAlignEnd).
			NoShrink(),
		fluidui.Text(e.Text).
			FontSize(11.5).
			Color(fluiduiapp.ColorForeground).
			WithFontFamily(fluidui.MonospaceFont).
			Grow(1).
			Truncate(true),
	).Padding(2, 6).Gap(8).Align(fluidui.AlignCenter).Fluid()
}

func describeStatus(status airplaysvc.Status) (string, string) {
	if !status.Ready {
		desc := status.LastError
		if desc == "" {
			desc = "投屏组件缺失，请重新安装 Fancun。"
		}
		return "投屏暂不可用", desc
	}
	if status.Running && status.Phase == "mirroring" {
		title := status.ClientName
		if title == "" {
			title = "iPhone 已连接"
		}
		return title, "画面与声音正在投送。双击视频窗口或按 Alt+Enter 可切换全屏。"
	}
	if status.Running {
		return "在 iPhone 上选择这台电脑", "打开控制中心 → 屏幕镜像，选择下方接收名称并按提示输入配对码。"
	}
	return "将 iPhone 画面带到电脑", "启动接收后，在 iPhone 的「屏幕镜像」中选择本机即可开始投屏。"
}

func formatStreamInfo(status airplaysvc.Status) string {
	if !status.Running {
		return "未连接"
	}
	if status.Phase == "mirroring" {
		parts := []string{}
		if status.ClientName != "" {
			parts = append(parts, status.ClientName)
		}
		if status.Width > 0 && status.Height > 0 {
			parts = append(parts, fmt.Sprintf("%d × %d", status.Width, status.Height))
		}
		if status.ContentTitle != "" {
			parts = append(parts, status.ContentTitle)
		}
		if len(parts) > 0 {
			return strings.Join(parts, " · ")
		}
		return "正在投屏"
	}
	if status.Phase == "disconnected" {
		return "连接已断开，等待重连"
	}
	return "等待 iPhone 连接"
}

func formatRuntimeInfo(status airplaysvc.Status) string {
	fps := status.FrameRate
	if fps <= 0 {
		fps = 30
	}
	if status.Running && status.ProcessID > 0 {
		return fmt.Sprintf("%d fps · PID %d", fps, status.ProcessID)
	}
	if status.Running {
		return fmt.Sprintf("%d fps · 运行中", fps)
	}
	return fmt.Sprintf("%d fps · 未运行", fps)
}

func controlPhaseLabel(status airplaysvc.Status) string {
	switch status.Control.Phase {
	case "not-installed":
		return "控制组件未安装"
	case "stopped":
		if status.Running {
			return "投屏连接后自动启动控制"
		}
		return "控制未启动"
	case "starting":
		return "正在启动蓝牙控制"
	case "waiting":
		return "等待 iPhone 鼠标控制连接"
	case "select-device":
		return "已连接，请在控制窗口选择手机"
	case "touchpad":
		return "触控板已连接"
	case "direct":
		return "可直接操作投屏画面"
	case "closing":
		return "正在关闭控制"
	case "exited":
		return "控制组件异常退出"
	case "error":
		return "蓝牙控制不可用"
	default:
		if status.Control.Phase == "" {
			return "控制未启动"
		}
		return "控制状态：" + status.Control.Phase
	}
}

func controlDetailText(ctrl airplaysvc.ControlStatus) string {
	if !ctrl.Running {
		return "在 iPhone「辅助触控 → 设备 → 蓝牙设备」配对本机即可反控"
	}
	adv := "未广播"
	if ctrl.Advertising {
		adv = "广播中"
	}
	text := fmt.Sprintf("蓝牙%s · 已连接 %d 台设备", adv, ctrl.ConnectedDevices)
	if ctrl.TargetName != "" {
		text += " · " + ctrl.TargetName
	}
	return text
}

func splitLogEntries(raw string) []logEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	out := make([]logEntry, 0, len(lines))
	lineNo := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lineNo++
		out = append(out, logEntry{
			Key:  fmt.Sprintf("log-%d", lineNo),
			Line: lineNo,
			Text: line,
		})
	}
	return out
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
