package airplay

import (
	"fmt"
	"strings"
	"sync"
	"time"

	airplaysvc "fancun/internal/airplay"
	"fancun/internal/contracts"
	"fancun/internal/mygoui"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

const pollInterval = 1500 * time.Millisecond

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

	mu              sync.Mutex
	win             *mygo.Window
	status          airplaysvc.Status
	hasStatus       bool
	lastLogText     string
	logEntries      []logEntry
	busy            bool
	inFlight        bool
	started         bool
	stopped         bool
	stopOnce        sync.Once
	stopCh          chan struct{}
	lastNotifiedErr string

	// UI state
	logsExpanded bool

	toasts mygoui.ToastQueue
}

// NewView builds the MyGo + Lobe MyGo iPhone AirPlay mirror & BLE control center view.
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
	return &controller{
		deps:         deps,
		stopCh:       make(chan struct{}),
		logsExpanded: true,
	}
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
				c.pollAsync()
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
			c.mu.Lock()
			if c.stopped {
				c.mu.Unlock()
				return
			}
			c.hasStatus = true
			c.status = airplaysvc.Status{
				Ready:     false,
				LastError: "当前实例未注入 AirPlay 接收服务。",
				Phase:     "stopped",
				FrameRate: 30,
			}
			notify := c.lastNotifiedErr != "nil-airplay"
			c.lastNotifiedErr = "nil-airplay"
			w := c.win
			c.mu.Unlock()
			if notify {
				c.toasts.Error(w, "AirPlay 服务未初始化")
			}
			mygoui.Invalidate(w)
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
	mygoui.Invalidate(w)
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

	c.toasts.Info(w, label+"...")
	mygoui.Invalidate(w)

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

func (c *controller) render(ctx *ui.Context) {
	mygoui.Apply(ctx)
	tk := mygoui.Tokens(ctx)

	c.mu.Lock()
	status := c.status
	hasStatus := c.hasStatus
	busy := c.busy
	logEntries := c.logEntries
	lastLogText := c.lastLogText
	c.mu.Unlock()

	stateBadge := "读取中"
	stateColor := display.TagColor("")
	if hasStatus {
		stateBadge = status.StateLabel()
		stateColor = statusTagColor(status)
	}

	ui.Column(ctx).Fill().Background(tk.BgLayout).Children(func() {
		mygoui.PageHeader(ctx, "iPhone 投屏", "AirPlay 屏幕镜像、音频接收与蓝牙反控中心", func() {
			ui.Row(ctx).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				dotCol := tk.TextTertiary
				if status.Running && status.Phase == "mirroring" {
					dotCol = tk.Success
				} else if status.Running {
					dotCol = tk.Primary
				}
				mygoui.PulseDot(ctx, "airplay-live", dotCol, status.Running)
				display.Tag(ctx, stateBadge, display.TagProps{
					Color: stateColor,
					Size:  theme.Middle,
				})
			})
			if status.Running {
				if action.Button(ctx, "停止接收", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
					TextColor(tk.Error).
					Disabled(busy).
					Clicked() {
					c.runAction("正在停止 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.Stop()
					})
				}
			} else {
				if action.Button(ctx, "启动接收", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
					Disabled(busy || !status.Ready).
					Clicked() {
					c.runAction("正在启动 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.Start()
					})
				}
			}
			if action.Button(ctx, "刷新状态", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
				Disabled(busy).
				Clicked() {
				c.refresh()
			}
			if action.Button(ctx, "复制诊断", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
				Disabled(busy).
				Clicked() {
				c.copyDiagnostics()
			}
		})
		mygoui.ShimmerBar(ctx, "airplay-busy", busy, tk.Primary)

		layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
			ui.Column(ctx).Padding(14, 18).Gap(12).AlignSelf(ui.Stretch).Children(func() {
				c.renderLanHint(ctx, tk, status, hasStatus, busy)
				ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).AlignItems(ui.Start).Children(func() {
					c.renderLeftColumn(ctx, tk, status, hasStatus, busy, logEntries, lastLogText)
					c.renderRightColumn(ctx, tk, status, busy)
				})
			})
		}).Grow(1).MinHeight(0).AlignSelf(ui.Stretch)

		mygoui.DividerH(ctx)
		ui.Row(ctx).Padding(8, 18).Gap(10).AlignItems(ui.Center).Background(tk.BgContainer).Shrink(0).Children(func() {
			ui.Text(ctx, "关闭此窗口后仍可继续投屏；退出 Fancun 时停止接收。").FontSize(11.5).TextColor(tk.TextSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, "1.5s 状态同步 · AirPlay").FontSize(11.5).TextColor(tk.TextTertiary).Shrink(0).SingleLine()
		})

		c.toasts.FlushAndRender(ctx)
	})
}

func (c *controller) renderLanHint(ctx *ui.Context, tk *theme.Tokens, status airplaysvc.Status, hasStatus, busy bool) {
	if hasStatus && status.Ready && status.Running && status.Phase == "mirroring" {
		return
	}
	hint := "确保 iPhone 与本机处于同一局域网；若控制中心搜不到此电脑，可点击右侧放行 Windows 防火墙。"
	if hasStatus && !status.Ready {
		hint = "投屏接收组件缺失或未就绪，请检查安装包中的 uxplay 运行时。"
	}
	ui.Row(ctx).
		Padding(9, 12).
		Gap(10).
		AlignItems(ui.Center).
		Radius(tk.BorderRadius).
		Background(tk.WarningBg).
		Border(1, tk.WarningBorder).
		AlignSelf(ui.Stretch).
		Shrink(0).
		Children(func() {
			ui.Icon(ctx, lucide.ShieldCheck()).FontSize(16).TextColor(tk.Warning).Shrink(0)
			ui.Text(ctx, mygoui.SingleLineText(hint)).FontSize(12).TextColor(tk.WarningText).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if action.Button(ctx, "允许局域网投屏", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
				Disabled(busy || !status.Ready).
				Clicked() {
				c.runAction("正在请求放行局域网防火墙", func(s *airplaysvc.Service) contracts.ActionResult {
					return s.Execute("firewall")
				})
			}
		})
}

func (c *controller) renderLeftColumn(ctx *ui.Context, tk *theme.Tokens, status airplaysvc.Status, hasStatus, busy bool, logEntries []logEntry, lastLogText string) {
	heading, desc := "正在读取接收状态...", "请稍候，正在检查 AirPlay 接收组件状态。"
	if hasStatus {
		heading, desc = describeStatus(status)
	}

	receiverName := "-"
	if status.ReceiverName != "" {
		receiverName = status.ReceiverName
	}
	pinVal := "-"
	hasPin := status.Running && status.PIN != ""
	if hasPin {
		pinVal = status.PIN
	}
	resolution := "等待视频流"
	audioVideoState := "未连接"
	if status.Running && status.Phase == "mirroring" {
		if status.Width > 0 && status.Height > 0 {
			resolution = fmt.Sprintf("%d × %d", status.Width, status.Height)
		} else {
			resolution = "自适应画面"
		}
		audioVideoState = "D3D11 视频 + WASAPI 音频同步"
	} else if status.Running {
		audioVideoState = "接收就绪 · 等待镜像流"
	}

	ui.Column(ctx).Gap(12).Grow(1).Basis(0).MinWidth(0).Children(func() {
		// Receiver Status Card
		mygoui.SectionCard(ctx, "", "", func() {
			ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).Size(40, 40).Center().Radius(tk.BorderRadius).Background(tk.PrimaryBg).Shrink(0).Children(func() {
					ui.Icon(ctx, lucide.Airplay()).FontSize(20).TextColor(tk.Primary)
				})
				ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(ctx, mygoui.SingleLineText(heading)).FontSize(15.5).FontWeight(700).TextColor(tk.Text).SingleLine().Ellipsis("…")
					ui.Text(ctx, mygoui.SingleLineText(desc)).FontSize(12).TextColor(tk.TextSecondary)
				})
			})

			ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				if status.Running {
					if action.Button(ctx, "停止投屏", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
						TextColor(tk.Error).
						Disabled(busy).
						Clicked() {
						c.runAction("正在停止 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
							return s.Stop()
						})
					}
				} else {
					if action.Button(ctx, "启动投屏", action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
						Disabled(busy || !status.Ready).
						Clicked() {
						c.runAction("正在启动 AirPlay 接收服务", func(s *airplaysvc.Service) contracts.ActionResult {
							return s.Start()
						})
					}
				}
				if action.Button(ctx, "复制接收名称", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
					c.copyText(status.ReceiverName, "接收名称")
				}
				if hasPin {
					if action.Button(ctx, "复制配对码", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
						c.copyText(status.PIN, "配对码")
					}
				}
			})

			ui.Row(ctx).Gap(10).AlignSelf(ui.Stretch).Children(func() {
				mygoui.StatCard(ctx, "接收名称", receiverName)
				mygoui.StatCard(ctx, "配对码 (PIN)", pinVal)
			})
			ui.Row(ctx).Gap(10).AlignSelf(ui.Stretch).Children(func() {
				mygoui.StatCard(ctx, "设备与画面", formatStreamInfo(status))
				mygoui.StatCard(ctx, "帧率与进程", formatRuntimeInfo(status))
			})

			ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
				mygoui.MetaRow(ctx, "画面分辨率", resolution)
				mygoui.MetaRow(ctx, "音视频通道", audioVideoState)
			})
		})

		// Connection Steps Guide Card
		mygoui.SectionCard(ctx, "连接步骤指引", "在 iPhone 控制中心快速开启屏幕镜像", func() {
			steps := []string{
				"1. 确保 iPhone 与本机连接同一 Wi-Fi / 局域网，点击上方「启动接收」。",
				"2. 在 iPhone 右上角下滑打开控制中心，点按「屏幕镜像」并选择 " + receiverName + "。",
				"3. 若弹出配对码提示，输入上方显示的 4 位 PIN；双击画面或按 Alt+Enter 可切换全屏。",
			}
			ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
				for i, step := range steps {
					ui.Row(ctx.Key(i)).Padding(6, 10).Radius(tk.BorderRadiusSM).Background(tk.FillQuaternary).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, step).FontSize(12).TextColor(tk.Text)
					})
				}
			})
		})

		// Expandable Receiver Logs Card
		c.renderLogsCard(ctx, tk, status.LogPath, logEntries, lastLogText)
	})
}

func (c *controller) renderLogsCard(ctx *ui.Context, tk *theme.Tokens, logPath string, entries []logEntry, rawLogs string) {
	ui.Column(ctx).
		Radius(tk.BorderRadiusLG).
		Background(tk.BgContainer).
		Border(1, tk.BorderSecondary).
		AlignSelf(ui.Stretch).
		Clip().
		Children(func() {
			ui.Row(ctx).
				Padding(9, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(tk.BgContainerSecondary).
				AlignSelf(ui.Stretch).
				Shrink(0).
				Children(func() {
					chevron := lucide.ChevronRight()
					toggleLbl := "展开日志"
					if c.logsExpanded {
						chevron = lucide.ChevronDown()
						toggleLbl = "收起日志"
					}
					toggleBtn := ui.ButtonBase(ctx).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if toggleBtn.Clicked() {
						c.logsExpanded = !c.logsExpanded
					}
					toggleBtn.Children(func() {
						ui.Icon(ctx, chevron).FontSize(14).TextColor(tk.TextSecondary)
						ui.Icon(ctx, lucide.Terminal()).FontSize(14).TextColor(tk.TextSecondary)
						ui.Text(ctx, "接收运行日志").FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine()
					})
					ui.Text(ctx, mygoui.SingleLineText(logPath)).FontSize(11).TextColor(tk.TextTertiary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if action.Button(ctx, toggleLbl, action.ButtonProps{Variant: action.Text, Size: theme.Small}).Clicked() {
						c.logsExpanded = !c.logsExpanded
					}
					if action.Button(ctx, "复制日志", action.ButtonProps{Variant: action.Default, Size: theme.Small}).Clicked() {
						c.copyText(rawLogs, "投屏日志")
					}
				})

			if !c.logsExpanded {
				return
			}
			mygoui.DividerH(ctx)
			if len(entries) == 0 {
				ui.Column(ctx).Padding(16).Center().Children(func() {
					ui.Text(ctx, "暂无投屏日志（启动接收服务后自动刷新）").FontSize(12).TextColor(tk.TextSecondary)
				})
				return
			}
			layout.ScrollArea(ctx, layout.ScrollAreaProps{}, func() {
				ui.Column(ctx).Padding(6, 8).Gap(2).AlignSelf(ui.Stretch).Children(func() {
					for _, e := range entries {
						ui.Row(ctx.Key(e.Key)).Padding(2, 4).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, fmt.Sprintf("%3d", e.Line)).Font("monospace").FontSize(11).TextColor(tk.TextTertiary).Width(32).TextAlign(ui.End).Shrink(0).SingleLine()
							ui.Text(ctx, mygoui.SingleLineText(e.Text)).Font("monospace").FontSize(11.5).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
					}
				})
			}).Height(190).AlignSelf(ui.Stretch)
		})
}

func (c *controller) renderRightColumn(ctx *ui.Context, tk *theme.Tokens, status airplaysvc.Status, busy bool) {
	ui.Column(ctx).Gap(12).Width(310).Shrink(0).Children(func() {
		// Frame rate selector
		mygoui.SectionCard(ctx, "帧率上限", "运行中切换帧率将自动重启接收并刷新配对码", func() {
			fps30Var := action.Primary
			fps60Var := action.Default
			if status.FrameRate == 60 {
				fps30Var = action.Default
				fps60Var = action.Primary
			}
			ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				if action.Button(ctx, "30 fps · 省带宽", action.ButtonProps{Variant: fps30Var, Size: theme.Small}).
					Grow(1).Basis(0).
					Disabled(busy).
					Clicked() {
					c.runAction("正在切换至 30 fps", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.SetFrameRate(30)
					})
				}
				if action.Button(ctx, "60 fps · 更流畅", action.ButtonProps{Variant: fps60Var, Size: theme.Small}).
					Grow(1).Basis(0).
					Disabled(busy).
					Clicked() {
					c.runAction("正在切换至 60 fps", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.SetFrameRate(60)
					})
				}
			})
		})

		// iPhone BLE HID Remote Control Card
		ctrl := status.Control
		ctrlLabel := controlPhaseLabel(status)
		ctrlTone := controlTagColor(ctrl)
		btState := "未运行"
		if ctrl.Running {
			if ctrl.Advertising {
				btState = "广播中"
			} else {
				btState = "已启动（未广播）"
			}
		}
		connectedText := fmt.Sprintf("%d 台", ctrl.ConnectedDevices)
		if ctrl.TargetName != "" {
			connectedText += " · " + ctrl.TargetName
		}

		mygoui.SectionCard(ctx, "", "", func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Icon(ctx, lucide.Bluetooth()).FontSize(16).TextColor(tk.Primary).Shrink(0)
				ui.Text(ctx, "iPhone 蓝牙反控 (BLE HID)").FontSize(13.5).FontWeight(600).TextColor(tk.Text).Grow(1).MinWidth(0).SingleLine()
				display.Tag(ctx, controlShortBadge(ctrl), display.TagProps{
					Color: ctrlTone,
					Size:  theme.Small,
				})
			})

			ui.Text(ctx, mygoui.SingleLineText(ctrlLabel)).FontSize(12.5).FontWeight(600).TextColor(tk.Text).SingleLine().Ellipsis("…")
			ui.Text(ctx, mygoui.SingleLineText(controlDetailText(ctrl))).FontSize(11.5).TextColor(tk.TextSecondary)

			ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
				mygoui.MetaRow(ctx, "蓝牙状态", btState)
				mygoui.MetaRow(ctx, "已配对连接", connectedText)
			})

			if ctrl.LastError != "" {
				feedback.Alert(ctx, "蓝牙控制异常", feedback.AlertProps{
					Type:        feedback.Error,
					Variant:     feedback.Soft,
					Description: ctrl.LastError,
				})
			}

			ctrlBtnLabel := "启动蓝牙控制"
			if ctrl.Running {
				ctrlBtnLabel = "打开手机控制设置"
			}
			ctrlEnabled := !busy && status.ControlReady && ctrl.Phase != "closing"

			ui.Column(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				if action.Button(ctx, ctrlBtnLabel, action.ButtonProps{Variant: action.Primary, Size: theme.Small}).
					AlignSelf(ui.Stretch).
					Disabled(!ctrlEnabled).
					Clicked() {
					c.runAction("正在打开手机控制", func(s *airplaysvc.Service) contracts.ActionResult {
						return s.OpenControl()
					})
				}
				ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
					if action.Button(ctx, "刷新蓝牙状态", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
						Grow(1).Basis(0).
						Disabled(busy).
						Clicked() {
						c.refresh()
					}
					if action.Button(ctx, "复制控制诊断", action.ButtonProps{Variant: action.Default, Size: theme.Small}).
						Grow(1).Basis(0).
						Disabled(busy).
						Clicked() {
						if strings.TrimSpace(ctrl.Diagnostics) != "" {
							c.copyText(ctrl.Diagnostics, "蓝牙控制诊断")
						} else {
							c.copyDiagnostics()
						}
					}
				})
			})

			ui.Text(ctx, "配对提示：在 iPhone「设置 → 辅助功能 → 触控 → 辅助触控 → 设备 → 蓝牙设备」中配对本机。").
				FontSize(11).
				TextColor(tk.TextTertiary)
		})
	})
}

func statusTagColor(status airplaysvc.Status) display.TagColor {
	if !status.Ready {
		return display.TagError
	}
	if !status.Running {
		return ""
	}
	switch status.Phase {
	case "mirroring":
		return display.TagSuccess
	case "disconnected":
		return display.TagWarning
	default:
		return display.TagProcessing
	}
}

func controlTagColor(ctrl airplaysvc.ControlStatus) display.TagColor {
	switch ctrl.Phase {
	case "direct", "touchpad":
		return display.TagSuccess
	case "waiting", "starting", "select-device":
		return display.TagProcessing
	case "error", "exited", "not-installed", "unavailable":
		return display.TagError
	default:
		return ""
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
