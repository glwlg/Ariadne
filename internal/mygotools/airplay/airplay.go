package airplay

import (
	"fmt"
	"strings"
	"sync"
	"time"

	airplaysvc "fancun/internal/airplay"
	"fancun/internal/contracts"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const activeLogSyncInterval = 3 * time.Second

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
	deps   Deps
	toasts mygoui.ToastQueue

	mu              sync.Mutex
	win             *mygo.Window
	ctx             *ui.Context
	status          airplaysvc.Status
	hasStatus       bool
	lastLogText     string
	logEntries      []logEntry
	busy            bool
	inFlight        bool
	watcherStarted  bool
	stopped         bool
	stopOnce        sync.Once
	stopCh          chan struct{}
	unsubStatus     func()
	lastNotifiedErr string
	nameDirty       bool

	// Reactive signals
	statusSig       *ui.Signal[airplaysvc.Status]
	hasStatusSig    *ui.Signal[bool]
	busySig         *ui.Signal[bool]
	logsExpandedSig *ui.Signal[bool]
	hasLogsSig      *ui.Signal[bool]
	receiverNameSig *ui.Signal[string]

	// Read-only searchable log viewer
	logBuf     *editor.Buffer
	logEdState *editor.State
}

// NewView builds the retained mygo 1.0 iPhone AirPlay mirror & BLE control center view.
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
		ctrl.ensureSubscribed()
		ctrl.refresh()
	}
	refresh = ctrl.refresh
	cleanup = ctrl.cleanup
	return content, bindWindow, refresh, cleanup
}

func newController(deps Deps) *controller {
	logBuf := editor.NewBuffer("")
	logEdState := &editor.State{
		Buffer:          logBuf,
		ReadOnly:        true,
		SoftWrap:        true,
		LineNumbers:     editor.LineNumbersOn,
		GutterDigits:    3,
		NoFolding:       true,
		NoIndentGuides:  true,
		NoStickyScroll:  true,
		NoScrollPastEnd: true,
		Font:            editor.Font{Family: mygoui.MonoFont, Size: 11.5},
		LineHeight:      1.5,
		Placeholder:     "暂无投屏日志（启动接收服务后自动刷新）",
		Label:           "投屏运行日志",
	}

	c := &controller{
		deps:            deps,
		stopCh:          make(chan struct{}),
		statusSig:       ui.NewSignalFunc(airplaysvc.Status{Phase: "stopped", FrameRate: 30}, nil),
		hasStatusSig:    ui.NewSignal(false),
		busySig:         ui.NewSignal(false),
		logsExpandedSig: ui.NewSignal(true),
		hasLogsSig:      ui.NewSignal(false),
		receiverNameSig: ui.NewSignal(""),
		logBuf:          logBuf,
		logEdState:      logEdState,
	}
	c.ensureSubscribed()
	return c
}

func (c *controller) ensureSubscribed() {
	c.mu.Lock()
	if c.stopped || c.watcherStarted {
		c.mu.Unlock()
		return
	}
	c.watcherStarted = true
	svc := c.deps.AirPlay
	stopCh := c.stopCh
	c.mu.Unlock()

	if svc != nil {
		unsub := svc.RegisterStatusHandler(func(st airplaysvc.Status) {
			logs, logErr := svc.Logs()
			if logErr != nil && logs == "" {
				logs = "读取日志失败：" + logErr.Error()
			}
			c.applyState(st, logs)
		})
		c.mu.Lock()
		if c.stopped {
			c.mu.Unlock()
			unsub()
			return
		}
		c.unsubStatus = unsub
		c.mu.Unlock()
	}

	// Lightweight background sync ONLY while UxPlay or BLE Control is actively running,
	// so logs and external BLE pipe readiness stay fresh with zero idle wakeups/redraws.
	go func() {
		ticker := time.NewTicker(activeLogSyncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				c.mu.Lock()
				active := !c.stopped && (c.status.Running || c.status.Control.Running)
				c.mu.Unlock()
				if active {
					c.pollAsync()
				}
			}
		}
	}()
}

func (c *controller) cleanup() {
	c.mu.Lock()
	c.stopped = true
	c.win = nil
	c.ctx = nil
	unsub := c.unsubStatus
	c.unsubStatus = nil
	c.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
}

func (c *controller) window() *mygo.Window {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	return w
}

func (c *controller) postUI(fn func()) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	ctx := c.ctx
	c.mu.Unlock()
	if ctx != nil {
		ctx.Post(fn)
		return
	}
	fn()
}

func (c *controller) refresh() {
	c.pollAsync()
}

func (c *controller) pollAsync() {
	c.mu.Lock()
	if c.inFlight || c.stopped {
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
			status := airplaysvc.Status{
				Ready:     false,
				LastError: "当前实例未注入 AirPlay 接收服务。",
				Phase:     "stopped",
				FrameRate: 30,
			}
			c.applyState(status, "")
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
	entries := splitLogEntries(logs)

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	statusChanged := !c.hasStatus || c.status != status
	logsChanged := c.lastLogText != logs
	nameDirty := c.nameDirty
	c.status = status
	c.hasStatus = true
	c.lastLogText = logs
	c.logEntries = entries

	var toastErr string
	if status.LastError != "" && c.lastNotifiedErr != status.LastError {
		c.lastNotifiedErr = status.LastError
		toastErr = status.LastError
	} else if status.LastError == "" {
		c.lastNotifiedErr = ""
	}
	w := c.win
	c.mu.Unlock()

	if toastErr != "" {
		c.toasts.Error(w, toastErr)
	}
	if !statusChanged && !logsChanged {
		return
	}

	c.postUI(func() {
		if statusChanged {
			c.statusSig.Set(status)
			c.hasStatusSig.Set(true)
			if !nameDirty && status.ReceiverName != "" && c.receiverNameSig.Peek() != status.ReceiverName {
				c.receiverNameSig.Set(status.ReceiverName)
			}
		}
		if logsChanged {
			c.syncLogBufferUI(logs)
		}
	})
}

func (c *controller) syncLogBufferUI(logs string) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(logs, "\r\n", "\n"), "\r", "\n")
	c.logBuf.Reset(normalized)
	c.hasLogsSig.Set(strings.TrimSpace(normalized) != "")
	c.logEdState.Refresh()
	if lc := c.logBuf.LineCount(); lc > 0 {
		c.logEdState.ScrollTo(lc - 1)
	}
}

func (c *controller) openLogSearchUI() {
	if !c.logsExpandedSig.Peek() {
		c.logsExpandedSig.Set(true)
	}
	if cmd, ok := editor.CommandNamed("find"); ok {
		c.logEdState.Run(cmd)
		return
	}
	c.logEdState.Find("")
}

func (c *controller) runAction(label string, fn func(*airplaysvc.Service) contracts.ActionResult) {
	c.mu.Lock()
	if c.busy || c.stopped {
		c.mu.Unlock()
		return
	}
	svc := c.deps.AirPlay
	w := c.win
	if svc == nil {
		c.mu.Unlock()
		c.toasts.Error(w, "AirPlay 服务未初始化")
		return
	}
	c.busy = true
	c.mu.Unlock()

	c.postUI(func() { c.busySig.Set(true) })
	c.toasts.Info(w, label+"...")

	go func() {
		res := fn(svc)

		c.mu.Lock()
		c.busy = false
		stopped := c.stopped
		win := c.win
		c.mu.Unlock()

		if stopped {
			return
		}
		c.postUI(func() { c.busySig.Set(false) })
		if res.Message != "" {
			if res.OK {
				c.toasts.Success(win, res.Message)
			} else {
				c.toasts.Error(win, res.Message)
			}
		}
		c.pollAsync()
	}()
}

func (c *controller) saveReceiverName() {
	name := strings.TrimSpace(c.receiverNameSig.Peek())
	if name == "" {
		c.toasts.Warning(c.window(), "接收名称不能为空")
		return
	}
	c.mu.Lock()
	c.nameDirty = false
	c.mu.Unlock()
	c.runAction("正在更新接收名称", func(s *airplaysvc.Service) contracts.ActionResult {
		return s.SetReceiverName(name)
	})
}

func (c *controller) copyText(text, label string) {
	w := c.window()
	if strings.TrimSpace(text) == "" {
		c.toasts.Warning(w, label+"为空，无可复制内容")
		return
	}
	if c.deps.CopyText == nil {
		c.toasts.Error(w, "当前环境未接入剪贴板复制能力")
		return
	}
	if c.deps.CopyText(text) {
		c.toasts.Success(w, "已复制"+label)
	} else {
		c.toasts.Error(w, "复制"+label+"失败")
	}
}

func (c *controller) copyDiagnostics() {
	c.mu.Lock()
	svc := c.deps.AirPlay
	w := c.win
	c.mu.Unlock()
	if svc == nil {
		c.toasts.Error(w, "AirPlay 服务未初始化")
		return
	}
	c.toasts.Info(w, "正在收集诊断信息...")

	go func() {
		text, err := svc.Diagnostics()
		if err != nil {
			c.toasts.Error(c.window(), "读取诊断信息失败："+err.Error())
			return
		}
		c.copyText(text, "投屏诊断信息")
	}()
}

func (c *controller) render() {
	mygoui.Apply()
	c.toasts.Bind()
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.MarginTop(s.AutoMargin), s.MarginRight(16), s.MarginBottom(16))
	})

	ctx := ui.Current()
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	ui.OnCleanup(func() {
		c.mu.Lock()
		if c.ctx == ctx {
			c.ctx = nil
		}
		c.mu.Unlock()
	})

	stateBadgeMemo := ui.NewMemo(func() string {
		if !c.hasStatusSig.Get() {
			return "读取中"
		}
		return c.statusSig.Get().StateLabel()
	})

	stateToneMemo := ui.NewMemo(func() mygoui.TagColor {
		if !c.hasStatusSig.Get() {
			return mygoui.TagDefault
		}
		return statusTagColor(c.statusSig.Get())
	})

	// RippleSpinner runs ONLY while listening/waiting for iPhone connection;
	// auto-paused when mirroring or stopped (zero idle GPU/CPU cost).
	indicatorModeMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		if !st.Running {
			return "stopped"
		}
		if st.Phase == "mirroring" {
			return "mirroring"
		}
		return "discovering"
	})

	runningMemo := ui.NewMemo(func() bool {
		return c.statusSig.Get().Running
	})

	startDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || !c.statusSig.Get().Ready
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(s.Palette.Background),
	).Children(func() {
		mygoui.PageHeader("iPhone 投屏", "AirPlay 屏幕镜像、音频接收与蓝牙反控中心", func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.DynamicOn(indicatorModeMemo.Get, func(mode string) {
					switch mode {
					case "discovering":
						mygoui.RippleSpinner(16, s.Palette.Accent)
					case "mirroring":
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(s.Palette.Success), s.NoShrink(true))
					default:
						ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(s.Palette.TextMuted), s.Opacity(0.45), s.NoShrink(true))
					}
				})
				ui.DynamicOn(stateToneMemo.Get, func(tone mygoui.TagColor) {
					reactiveTag(stateBadgeMemo, tone)
				})
			})

			ui.Show(runningMemo, func() {
				airplayButton(ui.NewMemo(func() string { return "停止接收" }), apBtnDangerText, c.busySig.Get, func() {
					c.runAction("正在停止 AirPlay 接收服务", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.Stop()
					})
				})
			}, func() {
				airplayButton(ui.NewMemo(func() string { return "启动接收" }), apBtnPrimary, startDisabledMemo.Get, func() {
					c.runAction("正在启动 AirPlay 接收服务", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.Start()
					})
				})
			})

			airplayButton(ui.NewMemo(func() string { return "刷新状态" }), apBtnDefault, c.busySig.Get, func() {
				c.refresh()
			})

			airplayButton(ui.NewMemo(func() string { return "复制诊断" }), apBtnDefault, c.busySig.Get, func() {
				c.copyDiagnostics()
			})
		})

		mygoui.ShimmerBar(c.busySig, s.Palette.Accent)

		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Padding(14, 18), s.Gap(12), s.Width(s.Fill)).Children(func() {
				c.renderLanHint()
				ui.Row().Style(s.Gap(12), s.Width(s.Fill), s.Align(s.Start)).Children(func() {
					c.renderLeftColumn()
					c.renderRightColumn()
				})
			})
		})

		mygoui.DividerH()
		ui.Row().Style(
			s.Padding(8, 18),
			s.Gap(10),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.NoShrink(true),
		).Children(func() {
			ui.Text("关闭此窗口后仍可继续投屏；退出 Fancun 或停止接收时同步停止蓝牙反控。").Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Text("事件实时推送 · AirPlay").Style(
				s.FontSize(11.5),
				s.TextColor(s.Palette.TextMuted),
				s.Opacity(0.8),
				s.NoShrink(true),
				s.NoWrap(true),
			)
		})
	})
}

func (c *controller) renderLanHint() {
	showHintMemo := ui.NewMemo(func() bool {
		if !c.hasStatusSig.Get() {
			return true
		}
		st := c.statusSig.Get()
		return !(st.Ready && st.Running && st.Phase == "mirroring")
	})

	hintTextMemo := ui.NewMemo(func() string {
		if c.hasStatusSig.Get() {
			st := c.statusSig.Get()
			if st.UnsupportedPlatform {
				return "当前仅支持 Windows 端 AirPlay 接收，macOS / Linux 端暂不提供内置接收服务。"
			}
			if !st.Ready {
				return "投屏接收组件缺失或未就绪，请检查安装包中的 uxplay 运行时。"
			}
		}
		return "确保 iPhone 与本机处于同一局域网；若控制中心搜不到此电脑，可点击右侧放行 Windows 防火墙。"
	})

	firewallDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || !c.statusSig.Get().Ready
	})

	showFirewallBtnMemo := ui.NewMemo(func() bool {
		return !c.statusSig.Get().UnsupportedPlatform
	})

	ui.Show(showHintMemo, func() {
		ui.Row().Style(
			s.Padding(9, 12),
			s.Gap(10),
			s.Align(s.Center),
			s.Radius(8),
			s.Background(s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))),
			s.BorderWidth(1),
			s.BorderColor(s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))),
			s.Width(s.Fill),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.ShieldCheck()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Warning), s.NoShrink(true))
			ui.Text(hintTextMemo).Style(
				s.FontSize(12),
				s.TextColor(s.Palette.Warning),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Show(showFirewallBtnMemo, func() {
				airplayButton(ui.NewMemo(func() string { return "允许局域网投屏" }), apBtnDefault, firewallDisabledMemo.Get, func() {
					c.runAction("正在请求放行局域网防火墙", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.Execute("firewall")
					})
				})
			})
		})
	})
}

func (c *controller) renderLeftColumn() {
	headingMemo := ui.NewMemo(func() string {
		if !c.hasStatusSig.Get() {
			return "正在读取接收状态..."
		}
		h, _ := describeStatus(c.statusSig.Get())
		return mygoui.SingleLineText(h)
	})
	descMemo := ui.NewMemo(func() string {
		if !c.hasStatusSig.Get() {
			return "请稍候，正在检查 AirPlay 接收组件状态。"
		}
		_, d := describeStatus(c.statusSig.Get())
		return mygoui.SingleLineText(d)
	})
	receiverNameMemo := ui.NewMemo(func() string {
		name := c.statusSig.Get().ReceiverName
		if name == "" {
			return "-"
		}
		return name
	})
	pinValMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		if st.Running && st.PIN != "" {
			return st.PIN
		}
		return "-"
	})
	hasPinMemo := ui.NewMemo(func() bool {
		st := c.statusSig.Get()
		return st.Running && st.PIN != ""
	})
	runningMemo := ui.NewMemo(func() bool {
		return c.statusSig.Get().Running
	})
	startDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || !c.statusSig.Get().Ready
	})
	streamInfoMemo := ui.NewMemo(func() string {
		return formatStreamInfo(c.statusSig.Get())
	})
	runtimeInfoMemo := ui.NewMemo(func() string {
		return formatRuntimeInfo(c.statusSig.Get())
	})
	resolutionMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		if st.Running && st.Phase == "mirroring" {
			if st.Width > 0 && st.Height > 0 {
				return fmt.Sprintf("%d × %d", st.Width, st.Height)
			}
			return "自适应画面"
		}
		return "等待视频流"
	})
	avStateMemo := ui.NewMemo(func() string {
		st := c.statusSig.Get()
		if st.Running && st.Phase == "mirroring" {
			return "D3D11 视频 + WASAPI 音频同步"
		}
		if st.Running {
			return "接收就绪 · 等待镜像流"
		}
		return "未连接"
	})
	step2Memo := ui.NewMemo(func() string {
		return "2. 在 iPhone 右上角下滑打开控制中心，点按「屏幕镜像」并选择 " + receiverNameMemo.Get() + "。"
	})

	ui.Column().Style(s.Gap(12), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
		// Receiver Status Card
		mygoui.SectionCard("", "", func() {
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Row().Style(
					s.Width(40),
					s.Height(40),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Radius(8),
					s.Background(s.Palette.Accent.Alpha(0.12)),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(lucide.Airplay()).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Accent))
				})
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(headingMemo).Style(
						s.FontSize(15.5),
						s.FontWeight(s.Bold),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)
					ui.Text(descMemo).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				})
			})

			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				ui.Show(runningMemo, func() {
					airplayButton(ui.NewMemo(func() string { return "停止投屏" }), apBtnDangerText, c.busySig.Get, func() {
						c.runAction("正在停止 AirPlay 接收服务", func(svc *airplaysvc.Service) contracts.ActionResult {
							return svc.Stop()
						})
					})
				}, func() {
					airplayButton(ui.NewMemo(func() string { return "启动投屏" }), apBtnPrimary, startDisabledMemo.Get, func() {
						c.runAction("正在启动 AirPlay 接收服务", func(svc *airplaysvc.Service) contracts.ActionResult {
							return svc.Start()
						})
					})
				})

				airplayButton(ui.NewMemo(func() string { return "复制接收名称" }), apBtnDefault, nil, func() {
					c.copyText(c.statusSig.Peek().ReceiverName, "接收名称")
				})

				ui.Show(hasPinMemo, func() {
					airplayButton(ui.NewMemo(func() string { return "复制配对码" }), apBtnDefault, nil, func() {
						c.copyText(c.statusSig.Peek().PIN, "配对码")
					})
				})
			})

			ui.Row().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
				mygoui.StatCard("接收名称", receiverNameMemo)
				mygoui.StatCard("配对码 (PIN)", pinValMemo)
			})
			ui.Row().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
				mygoui.StatCard("设备与画面", streamInfoMemo)
				mygoui.StatCard("帧率与进程", runtimeInfoMemo)
			})

			ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				mygoui.MetaRow("画面分辨率", resolutionMemo)
				mygoui.MetaRow("音视频通道", avStateMemo)
			})
		})

		// Connection Steps Guide Card
		mygoui.SectionCard("连接步骤指引", "在 iPhone 控制中心快速开启屏幕镜像", func() {
			ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				stepRow("1. 确保 iPhone 与本机连接同一 Wi-Fi / 局域网，点击上方「启动接收」。")
				stepRow(step2Memo)
				stepRow("3. 若弹出配对码提示，输入上方显示的 4 位 PIN；双击画面或按 Alt+Enter 可切换全屏。")
			})
		})

		// Selectable, Searchable Read-Only Editor Logs Card
		c.renderLogsCard()
	})
}

func stepRow[V ui.StringValue](text V) {
	ui.Row().Style(
		s.Padding(6, 10),
		s.Radius(5),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.035))),
		s.Width(s.Fill),
	).Children(func() {
		ui.Text(text).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
	})
}

func (c *controller) renderLogsCard() {
	logPathMemo := ui.NewMemo(func() string {
		return mygoui.SingleLineText(c.statusSig.Get().LogPath)
	})
	toggleLabelMemo := ui.NewMemo(func() string {
		if c.logsExpandedSig.Get() {
			return "收起日志"
		}
		return "展开日志"
	})

	ui.Column().Style(
		s.Radius(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
		s.Overflow(s.Clip),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(
			s.Padding(9, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.025))),
			s.Width(s.Fill),
			s.NoShrink(true),
		).Children(func() {
			ui.ButtonBase().OnClick(func() {
				c.logsExpandedSig.Set(!c.logsExpandedSig.Peek())
			}).Style(
				s.Gap(6),
				s.Align(s.Center),
				s.Background(s.Transparent),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
			).Children(func() {
				ui.Show(c.logsExpandedSig, func() {
					ui.Icon(lucide.ChevronDown()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				}, func() {
					ui.Icon(lucide.ChevronRight()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				})
				ui.Icon(lucide.Terminal()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				ui.Text("接收运行日志").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
			})

			ui.Text(logPathMemo).Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)

			airplayButton(ui.NewMemo(func() string { return "搜索日志" }), apBtnText, nil, func() {
				c.openLogSearchUI()
			})

			airplayButton(toggleLabelMemo, apBtnText, nil, func() {
				c.logsExpandedSig.Set(!c.logsExpandedSig.Peek())
			})

			airplayButton(ui.NewMemo(func() string { return "复制日志" }), apBtnDefault, nil, func() {
				c.mu.Lock()
				raw := c.lastLogText
				c.mu.Unlock()
				c.copyText(raw, "投屏日志")
			})
		})

		ui.Show(c.logsExpandedSig, func() {
			mygoui.DividerH()
			ui.Show(c.hasLogsSig, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(210), s.Background(s.Palette.Background)).Children(func() {
					editor.View(c.logEdState).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			}, func() {
				ui.Column().Style(s.Padding(16), s.Align(s.Center), s.Justify(s.Center), s.Width(s.Fill)).Children(func() {
					ui.Text("暂无投屏日志（启动接收服务后自动刷新，支持选中复制与 Ctrl+F 搜索）").Style(
						s.FontSize(12),
						s.TextColor(s.Palette.TextMuted),
					)
				})
			})
		})
	})
}

func (c *controller) renderRightColumn() {
	isFPS30Memo := ui.NewMemo(func() bool {
		return c.statusSig.Get().FrameRate != 60
	})
	isFPS60Memo := ui.NewMemo(func() bool {
		return c.statusSig.Get().FrameRate == 60
	})
	nameDisabledMemo := ui.NewMemo(func() bool {
		return c.busySig.Get() || c.statusSig.Get().UnsupportedPlatform
	})
	ctrlPhaseMemo := ui.NewMemo(func() string {
		return mygoui.SingleLineText(controlPhaseLabel(c.statusSig.Get()))
	})
	ctrlDetailMemo := ui.NewMemo(func() string {
		return mygoui.SingleLineText(controlDetailText(c.statusSig.Get().Control))
	})
	ctrlShortMemo := ui.NewMemo(func() string {
		return controlShortBadge(c.statusSig.Get().Control)
	})
	ctrlToneMemo := ui.NewMemo(func() mygoui.TagColor {
		return controlTagColor(c.statusSig.Get().Control)
	})
	btStateMemo := ui.NewMemo(func() string {
		ctrl := c.statusSig.Get().Control
		if !ctrl.Running {
			return "未运行"
		}
		if ctrl.Advertising {
			return "广播中"
		}
		return "已启动（未广播）"
	})
	connectedMemo := ui.NewMemo(func() string {
		ctrl := c.statusSig.Get().Control
		text := fmt.Sprintf("%d 台", ctrl.ConnectedDevices)
		if ctrl.TargetName != "" {
			text += " · " + ctrl.TargetName
		}
		return text
	})
	ctrlHasErrorMemo := ui.NewMemo(func() bool {
		return c.statusSig.Get().Control.LastError != ""
	})
	ctrlErrorMemo := ui.NewMemo(func() string {
		return c.statusSig.Get().Control.LastError
	})
	ctrlBtnLabelMemo := ui.NewMemo(func() string {
		if c.statusSig.Get().Control.Running {
			return "打开手机控制设置"
		}
		return "启动蓝牙控制"
	})
	ctrlBtnDisabledMemo := ui.NewMemo(func() bool {
		st := c.statusSig.Get()
		return c.busySig.Get() || !st.ControlReady || st.Control.Phase == "closing"
	})

	ui.Column().Style(s.Gap(12), s.Width(316), s.NoShrink(true)).Children(func() {
		// Custom Receiver Name Card
		mygoui.SectionCard("接收器名称", "自定义 iPhone 屏幕镜像列表中显示的名称", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.TextInput(c.receiverNameSig).
					Placeholder("例如：Fancun · 书房电脑").
					ReadOnly(nameDisabledMemo).
					OnChange(func() {
						c.mu.Lock()
						c.nameDirty = true
						c.mu.Unlock()
					}).
					OnSubmit(c.saveReceiverName).
					Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.FontSize(12.5))

				airplayButton(ui.NewMemo(func() string { return "保存名称" }), apBtnDefault, nameDisabledMemo.Get, c.saveReceiverName)
			})
		})

		// Frame Rate Selector Card
		mygoui.SectionCard("帧率上限", "运行中切换帧率将自动重启接收并刷新配对码", func() {
			ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
				airplayToggleButton("30 fps · 省带宽", isFPS30Memo.Get, c.busySig.Get, func() {
					c.runAction("正在切换至 30 fps", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.SetFrameRate(30)
					})
				})
				airplayToggleButton("60 fps · 更流畅", isFPS60Memo.Get, c.busySig.Get, func() {
					c.runAction("正在切换至 60 fps", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.SetFrameRate(60)
					})
				})
			})
		})

		// iPhone BLE HID Remote Control Card
		mygoui.SectionCard("", "", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
				ui.Icon(lucide.Bluetooth()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Text("iPhone 蓝牙反控 (BLE HID)").Style(
					s.FontSize(13.5),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
				)
				ui.DynamicOn(ctrlToneMemo.Get, func(tone mygoui.TagColor) {
					reactiveTag(ctrlShortMemo, tone)
				})
			})

			ui.Text(ctrlPhaseMemo).Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Text(ctrlDetailMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))

			ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				mygoui.MetaRow("蓝牙状态", btStateMemo)
				mygoui.MetaRow("已配对连接", connectedMemo)
			})

			ui.Show(ctrlHasErrorMemo, func() {
				ui.Column().Style(
					s.Padding(9, 11),
					s.Gap(3),
					s.Radius(8),
					s.Background(s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))),
					s.BorderWidth(1),
					s.BorderColor(s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))),
					s.Width(s.Fill),
				).Children(func() {
					ui.Text("蓝牙控制异常").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger))
					ui.Text(ctrlErrorMemo).Style(s.FontSize(11.5), s.TextColor(s.Palette.Text))
				})
			})

			ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
				airplayButton(ctrlBtnLabelMemo, s.Of(apBtnPrimary, s.Width(s.Fill)), ctrlBtnDisabledMemo.Get, func() {
					c.runAction("正在打开手机控制", func(svc *airplaysvc.Service) contracts.ActionResult {
						return svc.OpenControl()
					})
				})

				ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
					airplayButton(ui.NewMemo(func() string { return "刷新蓝牙状态" }), s.Of(apBtnDefault, s.Grow(1), s.Basis(0)), c.busySig.Get, func() {
						c.refresh()
					})
					airplayButton(ui.NewMemo(func() string { return "复制控制诊断" }), s.Of(apBtnDefault, s.Grow(1), s.Basis(0)), c.busySig.Get, func() {
						ctrlDiag := c.statusSig.Peek().Control.Diagnostics
						if strings.TrimSpace(ctrlDiag) != "" {
							c.copyText(ctrlDiag, "蓝牙控制诊断")
						} else {
							c.copyDiagnostics()
						}
					})
				})
			})

			ui.Text("配对提示：在 iPhone「设置 → 辅助功能 → 触控 → 辅助触控 → 设备 → 蓝牙设备」中配对本机。").Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.Opacity(0.85),
			)
		})
	})
}

var (
	apBtnDefault = s.Of(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	apBtnPrimary = s.Of(
		s.Background(s.Palette.Accent),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Accent),
		s.TextColor(s.Palette.AccentText),
		s.Hover(s.Background(s.Palette.AccentHover)),
		s.Pressed(s.Background(s.Palette.AccentPressed)),
	)
	apBtnText = s.Of(
		s.Background(s.Transparent),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	apBtnDangerText = s.Of(
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))),
		s.TextColor(s.Palette.Danger),
		s.Hover(s.Background(s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16)))),
	)
)

func airplayButton[V ui.StringValue](label V, variant s.Attr, disabled func() bool, onClick func()) ui.Element {
	btn := ui.ButtonBase()
	if disabled != nil {
		btn.Disabled(disabled)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Style(
		s.Padding(4, 10),
		s.Gap(5),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		variant,
	).Children(func() {
		ui.Text(label).Style(s.NoWrap(true))
	})
	return btn
}

func airplayToggleButton(label string, active func() bool, disabled func() bool, onClick func()) ui.Element {
	btn := ui.ButtonBase()
	if disabled != nil {
		btn.Disabled(disabled)
	}
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Style(
		s.Padding(5, 10),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.Grow(1),
		s.Basis(0),
		s.Cursor(s.CursorPointer),
		apBtnDefault,
		s.When(active, apBtnPrimary),
	).Children(func() {
		ui.Text(label).Style(s.NoWrap(true))
	})
	return btn
}

func reactiveTag[V ui.StringValue](label V, color mygoui.TagColor) ui.Element {
	var bg, bdr, fg s.Color
	switch color {
	case mygoui.TagPrimary, mygoui.TagInfo:
		bg = s.Palette.Accent.Alpha(0.12)
		bdr = s.Palette.Accent.Alpha(0.32)
		fg = s.Palette.Accent
	case mygoui.TagSuccess:
		bg = s.LightDark(s.RGB(0xEC, 0xFD, 0xF5), s.RGB(0x0F, 0x29, 0x20))
		bdr = s.LightDark(s.RGB(0xA7, 0xF3, 0xD0), s.RGB(0x16, 0x65, 0x34))
		fg = s.Palette.Success
	case mygoui.TagWarning:
		bg = s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))
		bdr = s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))
		fg = s.Palette.Warning
	case mygoui.TagError:
		bg = s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))
		bdr = s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))
		fg = s.Palette.Danger
	default:
		bg = s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.07))
		bdr = s.Palette.Border
		fg = s.Palette.TextMuted
	}
	return ui.Row().Style(
		s.Padding(2, 7),
		s.Gap(4),
		s.Radius(5),
		s.Background(bg),
		s.BorderWidth(1),
		s.BorderColor(bdr),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(11),
			s.FontWeight(s.Medium),
			s.TextColor(fg),
			s.NoWrap(true),
		)
	})
}

func statusTagColor(status airplaysvc.Status) mygoui.TagColor {
	if !status.Ready {
		if status.UnsupportedPlatform {
			return mygoui.TagWarning
		}
		return mygoui.TagError
	}
	if !status.Running {
		return mygoui.TagDefault
	}
	switch status.Phase {
	case "mirroring":
		return mygoui.TagSuccess
	case "disconnected":
		return mygoui.TagWarning
	default:
		return mygoui.TagPrimary
	}
}

func controlTagColor(ctrl airplaysvc.ControlStatus) mygoui.TagColor {
	switch ctrl.Phase {
	case "direct", "touchpad":
		return mygoui.TagSuccess
	case "waiting", "starting", "select-device":
		return mygoui.TagPrimary
	case "error", "exited", "not-installed", "unavailable":
		return mygoui.TagError
	default:
		return mygoui.TagDefault
	}
}

func controlShortBadge(ctrl airplaysvc.ControlStatus) string {
	switch ctrl.Phase {
	case "direct":
		return "直控中"
	case "touchpad":
		return "触控板"
	case "waiting", "starting":
		return "等待配对"
	case "select-device":
		return "待选设备"
	case "not-installed":
		return "未安装"
	case "error", "exited", "unavailable":
		return "异常"
	default:
		if ctrl.Running {
			return "运行中"
		}
		return "未启动"
	}
}

func describeStatus(status airplaysvc.Status) (string, string) {
	if !status.Ready {
		if status.UnsupportedPlatform {
			return "当前仅支持 Windows 端 AirPlay 接收", "请在 Windows 端 Fancun 中使用 iPhone 投屏与蓝牙反控功能。"
		}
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
