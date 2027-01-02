package workdocsui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// QuickDropDeps configures the frameless transparent bottom-right Quick Drop corner widget.
type QuickDropDeps struct {
	Service           *wd.Service
	TriggerScreenshot func()
	RevealInExplorer  func(path string) error
	OnClose           func()
	OnDisablePersist  func() // Called when user explicitly hides the corner from its own menu
}

type quickDropMode int

const (
	qdStateIdle quickDropMode = iota
	qdStateDragExpand
	qdStateClickMenu
	qdStateProcessing
	qdStateToast
)

const (
	// Idle corner tab is ultra-slim (14x44 DIPs) tucked flush at the physical bottom-right
	// corner over Windows' "Show Desktop" sliver so it never blocks apps or the clock and
	// prevents accidentally minimizing all windows when dragging files into the corner.
	qdIdleW, qdIdleH   = 14, 44
	qdDragW, qdDragH   = 252, 246
	qdClickW, qdClickH = 252, 286
	qdProcW, qdProcH   = 356, 114
	qdToastW, qdToastH = 356, 92
)

type qdProcSnapshot struct {
	kind      string // "redact" | "restore"
	label     string
	stage     string
	detail    string
	percent   float32
	startedAt time.Time
	detailAt  time.Time
}

type qdToastSnapshot struct {
	ok      bool
	title   string
	detail  string
	outPath string
}

type qdResizeReq struct {
	win    *mygo.Window
	x, y   int
	w, h   int
	grow   bool
}

// QuickDropController manages the live frameless bottom-right corner drop widget,
// allowing external callers (Explorer right-click IPC, global hotkeys) to surface
// animated completion/error bubbles right at the bottom-right corner.
type QuickDropController struct {
	deps QuickDropDeps

	mu              sync.Mutex
	win             *mygo.Window
	uiCtx           *ui.Context
	closed          bool
	state           quickDropMode
	curW, curH      int
	proc            qdProcSnapshot
	toast           qdToastSnapshot
	toastHovered    bool
	dragLeaveTimer  *time.Timer
	toastTimer      *time.Timer
	topmostStopCh   chan struct{}
	resizeStopCh    chan struct{}
	resizeCh        chan qdResizeReq
	offDisplayWatch func()

	// Retained reactive UI signals (mutated only on UI thread via post)
	stateSig       *ui.Signal[quickDropMode]
	procSig        *ui.Signal[qdProcSnapshot]
	toastSig       *ui.Signal[qdToastSnapshot]
	idleHoverSig   *ui.Signal[bool]
	redactDragSig  *ui.Signal[bool]
	restoreDragSig *ui.Signal[bool]
	hubDragSig     *ui.Signal[bool]
	stageDragSig   *ui.Signal[bool]
}

// OpenQuickDropCorner opens the ultra-slim frameless transparent bottom-right corner tab
// with real OS file drag-and-drop, Liquid Glass dual-bubble pop-out (Redact & Copy / AI Restore),
// GPU-animated processing pill, and auto-fading toast receipt.
func OpenQuickDropCorner(deps QuickDropDeps) *QuickDropController {
	if deps.Service == nil {
		return nil
	}
	ctrl := &QuickDropController{
		deps:           deps,
		state:          qdStateIdle,
		curW:           qdIdleW,
		curH:           qdIdleH,
		topmostStopCh:  make(chan struct{}),
		resizeStopCh:   make(chan struct{}),
		resizeCh:       make(chan qdResizeReq, 1),
		stateSig:       ui.NewSignal(qdStateIdle),
		procSig:        ui.NewSignal(qdProcSnapshot{}),
		toastSig:       ui.NewSignal(qdToastSnapshot{}),
		idleHoverSig:   ui.NewSignal(false),
		redactDragSig:  ui.NewSignal(false),
		restoreDragSig: ui.NewSignal(false),
		hubDragSig:     ui.NewSignal(false),
		stageDragSig:   ui.NewSignal(false),
	}

	// Single serialized resize/reanchor worker prevents overlapping SetSize/SetPosition races.
	go ctrl.runResizeWorker()

	initX, initY := cornerOriginForState(qdStateIdle, qdIdleW, qdIdleH)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:           "方寸悬浮投递角",
		Content:         ui.View(ctrl.buildView),
		Width:           qdIdleW,
		Height:          qdIdleH,
		Position:        &mygo.Point{X: initX, Y: initY},
		Frameless:       true,
		Transparent:     true,
		DisableShadow:   true,
		BackgroundColor: "rgba(0,0,0,0)",
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		Panel:           true,
		DisableResize:   true,
		DisableMinimize: true,
		DisableMaximize: true,
	})
	if w == nil {
		ctrl.cleanup()
		return nil
	}
	ctrl.mu.Lock()
	ctrl.win = w
	ctrl.mu.Unlock()

	w.OnBlur(func() {
		ctrl.mu.Lock()
		isClick := ctrl.state == qdStateClickMenu
		ctrl.mu.Unlock()
		if isClick {
			ctrl.setState(qdStateIdle)
		}
	})
	w.OnClose(func(*mygo.CloseEvent) {
		ctrl.cleanup()
		if deps.OnClose != nil {
			deps.OnClose()
		}
	})
	ctrl.offDisplayWatch = mygo.Screen.OnDisplaysChanged(func() {
		ctrl.reanchorCurrent()
	})

	// On Windows, clicking the taskbar raises Shell_TrayWnd above normal topmost windows.
	// Gently reassert HWND_TOPMOST (SWP_NOACTIVATE, zero focus steal) so the 14x44 corner
	// stays cleanly seated over the Show Desktop sliver without ever interrupting user focus.
	if runtime.GOOS == "windows" {
		stopCh := ctrl.topmostStopCh
		go func() {
			ticker := time.NewTicker(4 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopCh:
					return
				case <-ticker.C:
					ctrl.mu.Lock()
					closed := ctrl.closed
					win := ctrl.win
					ctrl.mu.Unlock()
					if closed || win == nil {
						return
					}
					win.SetAlwaysOnTop(true)
				}
			}
		}()
	}

	return ctrl
}

// OpenQuickDropWindow keeps backwards compatibility with callers expecting *mygo.Window.
func OpenQuickDropWindow(deps QuickDropDeps) *mygo.Window {
	ctrl := OpenQuickDropCorner(deps)
	if ctrl == nil {
		return nil
	}
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	return ctrl.win
}

func (q *QuickDropController) runResizeWorker() {
	for {
		select {
		case <-q.resizeStopCh:
			return
		case req := <-q.resizeCh:
			if req.win == nil {
				continue
			}
			if req.grow {
				// Grow before moving so the cursor at the physical bottom-right corner never
				// momentarily falls outside the window during an active OS file drag.
				req.win.SetSize(req.w, req.h)
				req.win.SetPosition(req.x, req.y)
			} else {
				req.win.SetPosition(req.x, req.y)
				req.win.SetSize(req.w, req.h)
			}
			req.win.SetAlwaysOnTop(true)
		}
	}
}

func (q *QuickDropController) enqueueResize(req qdResizeReq) {
	// Drop any stale queued resize so only the latest target geometry is applied.
	select {
	case <-q.resizeCh:
	default:
	}
	select {
	case q.resizeCh <- req:
	default:
	}
}

func (q *QuickDropController) post(fn func()) {
	if fn == nil {
		return
	}
	q.mu.Lock()
	ctx := q.uiCtx
	closed := q.closed
	q.mu.Unlock()
	if closed {
		return
	}
	if ctx != nil {
		ctx.Post(fn)
		return
	}
	fn()
}

// Close closes the Quick Drop corner window cleanly.
func (q *QuickDropController) Close() {
	if q == nil {
		return
	}
	q.mu.Lock()
	w := q.win
	q.mu.Unlock()
	if w != nil {
		w.Close()
	}
}

// ShowProcessing switches the Quick Drop corner into its live progress bubble
// (used by both drag-and-drop and Explorer right-click IPC).
func (q *QuickDropController) ShowProcessing(kind, label string) {
	if q == nil {
		return
	}
	now := time.Now()
	stage := "正在脱敏处理"
	if kind == "restore" {
		stage = "正在还原正式版"
	}
	snap := qdProcSnapshot{
		kind:      kind,
		label:     strings.TrimSpace(label),
		stage:     stage,
		detail:    strings.TrimSpace(label),
		percent:   6,
		startedAt: now,
		detailAt:  now,
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.proc = snap
	q.mu.Unlock()
	q.post(func() {
		q.procSig.Set(snap)
	})
	q.setState(qdStateProcessing)
}

// UpdateProgress updates the live stage, detail text, and progress percentage inside the
// active Quick Drop processing bubble.
func (q *QuickDropController) UpdateProgress(ev wd.RedactProgress) {
	if q == nil {
		return
	}
	now := time.Now()
	q.mu.Lock()
	if q.closed || q.state != qdStateProcessing {
		q.mu.Unlock()
		return
	}
	if st := strings.TrimSpace(ev.Stage); st != "" {
		q.proc.stage = st
	}
	if d := strings.TrimSpace(ev.Detail); d != "" {
		q.proc.detail = d
		q.proc.detailAt = now
	}
	if ev.Percent > q.proc.percent {
		q.proc.percent = ev.Percent
	}
	snap := q.proc
	q.mu.Unlock()
	q.post(func() {
		q.procSig.Set(snap)
	})
}

// Notify surfaces a sleek bottom-right completion or interception error toast bubble
// (used by drop jobs, Explorer right-click IPC, and global hotkeys).
func (q *QuickDropController) Notify(ok bool, title, detail, outPath string) {
	if q == nil {
		return
	}
	snap := qdToastSnapshot{
		ok:      ok,
		title:   strings.TrimSpace(title),
		detail:  strings.TrimSpace(detail),
		outPath: strings.TrimSpace(outPath),
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.toast = snap
	q.mu.Unlock()
	q.post(func() {
		q.toastSig.Set(snap)
	})
	q.setState(qdStateToast)
}

func (q *QuickDropController) cleanup() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	if q.dragLeaveTimer != nil {
		q.dragLeaveTimer.Stop()
		q.dragLeaveTimer = nil
	}
	if q.toastTimer != nil {
		q.toastTimer.Stop()
		q.toastTimer = nil
	}
	if q.topmostStopCh != nil {
		close(q.topmostStopCh)
		q.topmostStopCh = nil
	}
	if q.resizeStopCh != nil {
		close(q.resizeStopCh)
		q.resizeStopCh = nil
	}
	offDisp := q.offDisplayWatch
	q.offDisplayWatch = nil
	q.win = nil
	q.uiCtx = nil
	q.mu.Unlock()
	if offDisp != nil {
		offDisp()
	}
}

// cornerOriginForState anchors the idle tab and drag-expanded fan at the physical bottom-right
// of the primary display (over Windows' Show Desktop sliver so dragging into the corner never
// triggers Show Desktop), while processing/toast bubbles sit cleanly above the taskbar.
func cornerOriginForState(st quickDropMode, w, h int) (int, int) {
	disp := mygo.Screen.PrimaryDisplay()
	bounds := disp.Bounds
	work := disp.WorkArea
	if work.Width <= 0 || work.Height <= 0 {
		work = bounds
	}
	if bounds.Width <= 0 || bounds.Height <= 0 {
		bounds = work
	}
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return 0, 0
	}

	if st == qdStateProcessing || st == qdStateToast || runtime.GOOS != "windows" {
		x := work.X + work.Width - w
		y := work.Y + work.Height - h
		if x < work.X {
			x = work.X
		}
		if y < work.Y {
			y = work.Y
		}
		return x, y
	}

	x := bounds.X + bounds.Width - w
	y := bounds.Y + bounds.Height - h
	if x < bounds.X {
		x = bounds.X
	}
	if y < bounds.Y {
		y = bounds.Y
	}
	return x, y
}

func sizeForQuickDropState(st quickDropMode) (int, int) {
	switch st {
	case qdStateDragExpand:
		return qdDragW, qdDragH
	case qdStateClickMenu:
		return qdClickW, qdClickH
	case qdStateProcessing:
		return qdProcW, qdProcH
	case qdStateToast:
		return qdToastW, qdToastH
	default:
		return qdIdleW, qdIdleH
	}
}

func (q *QuickDropController) reanchorCurrent() {
	q.mu.Lock()
	if q.closed || q.win == nil {
		q.mu.Unlock()
		return
	}
	w := q.win
	st := q.state
	width, height := q.curW, q.curH
	q.mu.Unlock()
	x, y := cornerOriginForState(st, width, height)
	q.enqueueResize(qdResizeReq{win: w, x: x, y: y, w: width, h: height, grow: false})
}

func (q *QuickDropController) setState(next quickDropMode) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.state = next
	if next != qdStateDragExpand && q.dragLeaveTimer != nil {
		q.dragLeaveTimer.Stop()
		q.dragLeaveTimer = nil
	}
	if next != qdStateToast && q.toastTimer != nil {
		q.toastTimer.Stop()
		q.toastTimer = nil
	}

	oldW, oldH := q.curW, q.curH
	targetW, targetH := sizeForQuickDropState(next)
	needResize := targetW != oldW || targetH != oldH
	q.curW, q.curH = targetW, targetH
	w := q.win

	if next == qdStateToast {
		q.scheduleToastDismissLocked()
	}
	q.mu.Unlock()

	q.post(func() {
		q.stateSig.Set(next)
		if next != qdStateDragExpand {
			q.redactDragSig.Set(false)
			q.restoreDragSig.Set(false)
			q.hubDragSig.Set(false)
			q.stageDragSig.Set(false)
		}
	})

	if needResize && w != nil {
		x, y := cornerOriginForState(next, targetW, targetH)
		grow := targetW > oldW || targetH > oldH
		q.enqueueResize(qdResizeReq{win: w, x: x, y: y, w: targetW, h: targetH, grow: grow})
	}
}

func (q *QuickDropController) scheduleToastDismissLocked() {
	if q.toastTimer != nil {
		q.toastTimer.Stop()
	}
	q.toastTimer = time.AfterFunc(4200*time.Millisecond, func() {
		q.mu.Lock()
		if q.closed || q.state != qdStateToast {
			q.mu.Unlock()
			return
		}
		if q.toastHovered {
			q.scheduleToastDismissLocked()
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		q.setState(qdStateIdle)
	})
}

func (q *QuickDropController) updateDragOver(which *ui.Signal[bool], over bool) {
	which.Set(over)
	if q.stateSig.Peek() != qdStateDragExpand {
		return
	}
	anyOver := q.stageDragSig.Peek() || q.redactDragSig.Peek() || q.restoreDragSig.Peek() || q.hubDragSig.Peek()
	if anyOver {
		q.cancelDragCollapse()
	} else {
		q.scheduleDragCollapse()
	}
}

func (q *QuickDropController) scheduleDragCollapse() {
	q.mu.Lock()
	if q.closed || q.state != qdStateDragExpand {
		q.mu.Unlock()
		return
	}
	if q.dragLeaveTimer != nil {
		q.mu.Unlock()
		return
	}
	q.dragLeaveTimer = time.AfterFunc(360*time.Millisecond, func() {
		q.mu.Lock()
		q.dragLeaveTimer = nil
		shouldCollapse := !q.closed && q.state == qdStateDragExpand
		q.mu.Unlock()
		if shouldCollapse {
			q.setState(qdStateIdle)
		}
	})
	q.mu.Unlock()
}

func (q *QuickDropController) cancelDragCollapse() {
	q.mu.Lock()
	if q.dragLeaveTimer != nil {
		q.dragLeaveTimer.Stop()
		q.dragLeaveTimer = nil
	}
	q.mu.Unlock()
}

func (q *QuickDropController) startFileJob(kind string, paths []string) {
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	if len(clean) == 0 {
		return
	}
	label := filepath.Base(clean[0])
	if len(clean) > 1 {
		label = fmt.Sprintf("%s 等 %d 个文件", filepath.Base(clean[0]), len(clean))
	}

	q.ShowProcessing(kind, label)

	go func() {
		if kind == "restore" {
			totalRestored := 0
			lastOutPath := ""
			lastOutName := ""
			var errs []string
			for i, src := range clean {
				q.UpdateProgress(wd.RedactProgress{
					Stage:   fmt.Sprintf("正在还原正式版（%d/%d）", i+1, len(clean)),
					Detail:  filepath.Base(src),
					Percent: 15 + float32(i)*75/float32(max(1, len(clean))),
				})
				outDir := filepath.Join(filepath.Dir(src), wd.RestoredOutputSubdir)
				rep, err := q.deps.Service.RestoreFileToDir(src, outDir, "quick_drop")
				if err != nil {
					errs = append(errs, filepath.Base(src)+": "+err.Error())
					continue
				}
				totalRestored += rep.RestoredTokens
				lastOutPath = rep.OutputPath
				lastOutName = rep.OutputName
			}
			if lastOutPath == "" && len(errs) > 0 {
				q.Notify(false, "还原失败", errs[0], "")
				return
			}
			title := fmt.Sprintf("已还原 %d 处敏感实体", totalRestored)
			detail := lastOutName
			if len(clean) > 1 {
				detail = fmt.Sprintf("已输出至 %s（共 %d 份）", wd.RestoredOutputSubdir, len(clean)-len(errs))
			}
			if len(errs) > 0 {
				detail += fmt.Sprintf(" · %d 份跳过", len(errs))
			}
			q.Notify(true, title, detail, lastOutPath)
			return
		}

		res, err := q.deps.Service.CopyRedactedFilesToClipboardWithProgress(clean, "quick_drop", q.UpdateProgress)
		if err != nil {
			q.Notify(false, "已安全拦截", err.Error(), "")
			return
		}
		out := ""
		if len(res.StagedPaths) > 0 {
			out = res.StagedPaths[0]
		}
		q.Notify(true, "脱敏完成 · 直接 Ctrl+V 上传", res.FormatReceiptSummary(), out)
	}()
}

func (q *QuickDropController) pickAndRun(kind string) {
	q.mu.Lock()
	parent := q.win
	q.mu.Unlock()
	go func() {
		title := "选择要脱敏并复制的文件（支持多选）"
		if kind == "restore" {
			title = "选择 AI 输出的脱敏文件进行还原（支持多选）"
		}
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   parent,
			Title:    title,
			Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		q.startFileJob(kind, paths)
	}()
}

func (q *QuickDropController) runClipboardText(restore bool) {
	if restore {
		q.ShowProcessing("restore", "剪贴板文本")
	} else {
		q.ShowProcessing("redact", "剪贴板文本")
	}

	go func() {
		txt, err := wd.ReadSystemClipboardText()
		if err != nil || strings.TrimSpace(txt) == "" {
			q.Notify(false, "剪贴板为空", "未检测到可处理的文本内容", "")
			return
		}
		if restore {
			res, err := q.deps.Service.SafeRestoreText(txt)
			if err != nil {
				q.Notify(false, "剪贴板还原失败", err.Error(), "")
				return
			}
			if wErr := wd.WriteSystemClipboardText(res.RestoredText); wErr != nil {
				q.Notify(false, "写入剪贴板失败", wErr.Error(), "")
				return
			}
			q.Notify(true, fmt.Sprintf("剪贴板已还原 %d 处", res.RestoredCount), "直接 Ctrl+V 粘贴正式内容", "")
			return
		}
		res, err := q.deps.Service.SafePasteText(txt)
		if err != nil {
			q.Notify(false, "剪贴板脱敏失败", err.Error(), "")
			return
		}
		if wErr := wd.WriteSystemClipboardText(res.RedactedText); wErr != nil {
			q.Notify(false, "写入剪贴板失败", wErr.Error(), "")
			return
		}
		q.Notify(true, fmt.Sprintf("剪贴板已脱敏 %d 处", res.HitCount), "直接 Ctrl+V 安全粘贴给 AI", "")
	}()
}

func (q *QuickDropController) buildView() {
	ctx := ui.Current()
	q.mu.Lock()
	q.uiCtx = ctx
	q.mu.Unlock()

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent)).Children(func() {
		ui.DynamicOn(q.stateSig.Get, func(st quickDropMode) {
			switch st {
			case qdStateIdle:
				q.renderIdleCorner()
			case qdStateDragExpand:
				q.renderDualBubbles(false)
			case qdStateClickMenu:
				q.renderDualBubbles(true)
			case qdStateProcessing:
				q.renderProcessingBubble()
			case qdStateToast:
				q.renderToastBubble()
			}
		})
	})
}

func (q *QuickDropController) renderIdleCorner() {
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent)).Children(func() {
		dock := ui.Row().
			Material(glass.Glass{
				Tint:        s.RGBA(14, 52, 86, 0.78),
				Interactive: true,
			}).
			Style(
				s.Position(s.Absolute), s.Right(0), s.Bottom(0),
				s.Width(qdIdleW), s.Height(qdIdleH),
				s.Radius(7, 0, 0, 0),
				s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
			).
			OnHover(func(in bool) { q.idleHoverSig.Set(in) }).
			OnFileDragOver(func(over bool) {
				if over {
					q.setState(qdStateDragExpand)
				}
			}).
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					q.startFileJob("redact", files)
				}
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && (ev.Button == 0 || ev.Button == 1) {
					q.setState(qdStateClickMenu)
				}
			})

		dock.Children(func() {
			ui.Box().Style(
				s.Width(3.5), s.Height(22), s.Radius(2),
				s.Dynamic(func() s.Attr {
					if q.idleHoverSig.Get() {
						return s.Background(s.RGBA(240, 249, 255, 0.98))
					}
					return s.Background(s.RGBA(56, 189, 248, 0.92))
				}),
			)
		})
	})
}

func (q *QuickDropController) renderDualBubbles(clickMode bool) {
	b1Top := float32(98)
	b2Top := float32(14)
	if clickMode {
		b1Top = 94
		b2Top = 10
	}

	popAnim := s.Of(
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Opacity: true, Pose: true}),
		s.Enter(s.Opacity(0), s.Scale(0.72), s.Y(22)),
		s.Exit(s.Opacity(0), s.Scale(0.78)),
	)

	stage := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent))
	if !clickMode {
		stage.
			OnFileDragOver(func(over bool) { q.updateDragOver(q.stageDragSig, over) }).
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					q.startFileJob("redact", files)
				}
			})
	}

	stage.Children(func() {
		// Orb 1 (Left-Lower Arc): Luminous Sapphire-Cyan Liquid Glass Orb — Redact & Copy
		b1 := ui.Column().
			Material(glass.Glass{
				Tint:        s.RGBA(12, 62, 102, 0.78),
				Interactive: true,
			}).
			Style(
				s.Position(s.Absolute), s.Left(24), s.Top(b1Top), s.Width(96), s.Height(96),
				s.Radius(48), s.Padding(8), s.Gap(4),
				s.Align(s.Center), s.Justify(s.Center),
				s.BorderWidth(1.5),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 26, Color: s.RGBA(14, 165, 233, 0.36)}),
				s.Cursor(s.CursorPointer),
				popAnim,
				s.Hover(s.Scale(1.06), s.BorderColor(s.RGBA(186, 230, 253, 0.96))),
				s.Dynamic(func() s.Attr {
					if q.redactDragSig.Get() {
						return s.Of(
							s.Scale(1.08),
							s.BorderWidth(2),
							s.BorderColor(s.RGBA(186, 230, 253, 0.98)),
							s.Shadow(s.BoxShadow{Blur: 28, Spread: 2, Color: s.RGBA(56, 189, 248, 0.62)}),
						)
					}
					return s.BorderColor(s.RGBA(56, 189, 248, 0.70))
				}),
			).
			OnFileDragOver(func(over bool) { q.updateDragOver(q.redactDragSig, over) }).
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					q.startFileJob("redact", files)
				}
			})
		if clickMode {
			b1.OnClick(func() { q.pickAndRun("redact") })
		}
		b1.Children(func() {
			ui.Row().Style(
				s.Width(36), s.Height(36), s.Radius(18),
				ui.GradientFill(ui.LinearGradient{
					From:  s.RGBA(6, 182, 212, 0.96),
					To:    s.RGBA(59, 130, 246, 0.96),
					Angle: 135,
					Oklab: true,
				}),
				s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.35), Inset: true}),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Icon(lucide.ShieldCheck()).Style(s.Width(19), s.Height(19), s.TextColor(pal.white))
			})
			ui.Text("脱敏复制").Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.RGBA(240, 249, 255, 0.98)), s.NoWrap(true))
			ui.Text(func() string {
				if q.redactDragSig.Get() {
					return "松手脱敏"
				}
				return "CTRL+V"
			}).Style(s.FontSize(9.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(125, 211, 252, 0.95)), s.NoWrap(true))
		})

		// Orb 2 (Top-Right Arc): Luminous Aurora Emerald-Teal Liquid Glass Orb — AI Output Restore
		b2 := ui.Column().
			Material(glass.Glass{
				Tint:        s.RGBA(10, 74, 68, 0.78),
				Interactive: true,
			}).
			Style(
				s.Position(s.Absolute), s.Left(134), s.Top(b2Top), s.Width(96), s.Height(96),
				s.Radius(48), s.Padding(8), s.Gap(4),
				s.Align(s.Center), s.Justify(s.Center),
				s.BorderWidth(1.5),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 26, Color: s.RGBA(16, 185, 129, 0.34)}),
				s.Cursor(s.CursorPointer),
				popAnim,
				s.Hover(s.Scale(1.06), s.BorderColor(s.RGBA(167, 243, 208, 0.96))),
				s.Dynamic(func() s.Attr {
					if q.restoreDragSig.Get() {
						return s.Of(
							s.Scale(1.08),
							s.BorderWidth(2),
							s.BorderColor(s.RGBA(167, 243, 208, 0.98)),
							s.Shadow(s.BoxShadow{Blur: 28, Spread: 2, Color: s.RGBA(52, 211, 153, 0.62)}),
						)
					}
					return s.BorderColor(s.RGBA(52, 211, 153, 0.70))
				}),
			).
			OnFileDragOver(func(over bool) { q.updateDragOver(q.restoreDragSig, over) }).
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					q.startFileJob("restore", files)
				}
			})
		if clickMode {
			b2.OnClick(func() { q.pickAndRun("restore") })
		}
		b2.Children(func() {
			ui.Row().Style(
				s.Width(36), s.Height(36), s.Radius(18),
				ui.GradientFill(ui.LinearGradient{
					From:  s.RGBA(16, 185, 129, 0.96),
					To:    s.RGBA(20, 184, 166, 0.96),
					Angle: 135,
					Oklab: true,
				}),
				s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.35), Inset: true}),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Icon(lucide.RotateCcw()).Style(s.Width(18), s.Height(18), s.TextColor(pal.white))
			})
			ui.Text("AI 还原").Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.RGBA(236, 253, 245, 0.98)), s.NoWrap(true))
			ui.Text(func() string {
				if q.restoreDragSig.Get() {
					return "松手还原"
				}
				return "正式版"
			}).Style(s.FontSize(9.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(110, 231, 183, 0.95)), s.NoWrap(true))
		})

		// Click-mode Liquid Glass utility capsule
		if clickMode {
			g := glass.NewGroup(glass.Group{
				Radius: 15,
				Merge:  18,
				Tint:   s.RGBA(14, 42, 72, 0.80),
			})
			g.Style(
				s.Position(s.Absolute), s.Left(16), s.Bottom(54), s.Width(196), s.Height(30),
				s.Radius(15), s.Padding(0, 6), s.Gap(2),
				s.Align(s.Center), s.Justify(s.SpaceEvenly),
				s.BorderWidth(1), s.BorderColor(s.RGBA(56, 189, 248, 0.42)),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 20, Color: s.RGBA(14, 165, 233, 0.24)}),
				popAnim,
			).Children(func() {
				miniBtn := func(label string, danger bool, onClick func()) {
					fg := s.RGBA(224, 242, 254, 0.94)
					if danger {
						fg = s.RGBA(253, 164, 175, 0.95)
					}
					b := g.Pane(ui.Row().Style(
						s.Height(22), s.Padding(0, 6), s.Radius(11),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(s.RGBA(56, 189, 248, 0.24))),
					).OnClick(onClick))
					b.Children(func() {
						ui.Text(label).Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
					})
				}
				miniBtn("脱敏", false, func() { q.runClipboardText(false) })
				miniBtn("还原", false, func() { q.runClipboardText(true) })
				if q.deps.TriggerScreenshot != nil {
					miniBtn("截图", false, func() {
						q.setState(qdStateIdle)
						q.deps.TriggerScreenshot()
					})
				}
				miniBtn("隐藏", true, func() {
					if q.deps.OnDisablePersist != nil {
						q.deps.OnDisablePersist()
					}
					q.Close()
				})
			})
		}

		// Bottom-right corner anchor hub (Liquid Glass)
		hubTint := s.RGBA(2, 132, 199, 0.86)
		if clickMode {
			hubTint = s.RGBA(14, 38, 66, 0.88)
		}
		hub := ui.Row().
			Material(glass.Glass{Tint: hubTint, Interactive: true}).
			Style(
				s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(34), s.Height(44),
				s.Radius(10, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
			).
			OnFileDragOver(func(over bool) { q.updateDragOver(q.hubDragSig, over) }).
			OnFileDrop(func(files []string) {
				if len(files) > 0 {
					q.startFileJob("redact", files)
				}
			})
		if clickMode {
			hub.OnClick(func() { q.setState(qdStateIdle) })
		}
		hub.Children(func() {
			if clickMode {
				ui.Icon(lucide.X()).Style(s.Width(15), s.Height(15), s.TextColor(s.RGBA(224, 242, 254, 0.96)))
			} else {
				ui.Icon(lucide.ShieldCheck()).Style(s.Width(17), s.Height(17), s.TextColor(pal.white))
			}
		})
	})
}

var redactReassureHints = []string{
	"别急，正在逐字精检图片中的敏感信息，确保零遗漏",
	"复杂表格截图字数较多，系统会自动分片并发扫描",
	"你可以先切去做别的，脱敏完成后会自动写入剪贴板",
	"正在为命中的敏感区域绘制像素级遮罩，马上就好",
	"全程本地受控校验，识别完后还将自动执行二次回扫",
}

func formatProcessingSubtitle(kind, label, liveDetail string, sinceDetail time.Duration) string {
	base := strings.TrimSpace(liveDetail)
	if base == "" {
		base = strings.TrimSpace(label)
	}
	if kind == "restore" || sinceDetail < 5500*time.Millisecond {
		return base
	}
	slot := int(sinceDetail.Milliseconds()/5500) - 1
	if slot%3 == 2 && base != "" {
		return base
	}
	hintIdx := (slot - slot/3) % len(redactReassureHints)
	if hintIdx < 0 {
		hintIdx = 0
	}
	return redactReassureHints[hintIdx]
}

func (q *QuickDropController) renderProcessingBubble() {
	const bubbleW = float32(336)

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent)).Children(func() {
		bubble := ui.Row().
			Material(glass.Glass{
				Tint: s.RGBA(14, 50, 82, 0.84),
			}).
			Style(
				s.Position(s.Absolute), s.Right(10), s.Bottom(10), s.Width(bubbleW), s.Height(94),
				s.Radius(22), s.Padding(12, 14), s.Gap(12), s.Align(s.Center),
				s.BorderWidth(1.5),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 26, Color: s.RGBA(14, 165, 233, 0.30)}),
				ui.Animate(&ui.Transition{Animation: ui.Snappy, Opacity: true, Pose: true}),
				s.Enter(s.Opacity(0), s.Y(20)),
				s.Dynamic(func() s.Attr {
					if q.procSig.Get().kind == "restore" {
						return s.BorderColor(s.RGBA(52, 211, 153, 0.72))
					}
					return s.BorderColor(s.RGBA(56, 189, 248, 0.72))
				}),
			)

		bubble.Children(func() {
			// Spinning GPU badge (zero 33ms Go ticker!)
			ui.Box().Style(
				s.Width(38), s.Height(38), s.Radius(19),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					if q.procSig.Get().kind == "restore" {
						return ui.GradientFill(ui.LinearGradient{
							From: s.RGBA(16, 185, 129, 0.92), To: s.RGBA(20, 184, 166, 0.92), Angle: 135, Oklab: true,
						})
					}
					return ui.GradientFill(ui.LinearGradient{
						From: s.RGBA(6, 182, 212, 0.92), To: s.RGBA(59, 130, 246, 0.92), Angle: 135, Oklab: true,
					})
				}),
			).Children(func() {
				mygoui.Spinner(22, pal.white)
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center)).Children(func() {
						ui.Text(func() string {
							st := q.procSig.Get()
							if strings.TrimSpace(st.stage) != "" {
								return st.stage
							}
							if st.kind == "restore" {
								return "正在还原正式版"
							}
							return "正在脱敏处理"
						}).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(s.RGBA(240, 249, 255, 0.98)), s.NoWrap(true), s.Ellipsis("…"))
						mygoui.LoadingDots(10, s.RGBA(125, 211, 252, 0.95))
					})

					// GPU-drawn elapsed seconds badge (2 Hz repaint via Painter, zero Go ticker)
					var elapsedBox ui.Element
					elapsedBox = ui.Box().Style(s.Width(36), s.Height(18), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
						snap := q.procSig.Peek()
						if snap.startedAt.IsZero() {
							return
						}
						secs := int(p.Now().Sub(snap.startedAt).Seconds())
						if secs >= 1 {
							p.Fill(r, s.RGBA(255, 255, 255, 0.12), 8)
							p.Border(r, s.RGBA(255, 255, 255, 0.16), 1, 8)
							lbl := fmt.Sprintf("%ds", secs)
							tl := p.ShapeText(lbl, s.Of(s.FontSize(10), s.FontWeight(s.Semibold)), r.W)
							if tl != nil {
								p.Text(tl, r.X+(r.W-tl.Width)*0.5, r.Y+(r.H-tl.Height)*0.5, s.RGBA(224, 242, 254, 0.92))
							}
						}
						if !p.ReduceMotion() {
							p.AnimationFrameRate(2)
						}
					})
					ui.Effect(func() {
						_ = q.procSig.Get()
						elapsedBox.Repaint()
					})
				})

				// GPU-drawn live subtitle (rotates calm reassuring copy during long OCR waits)
				var subBox ui.Element
				subBox = ui.Box().Style(s.Width(s.Fill), s.Height(16)).Draw(func(p *ui.Painter, r ui.Rect) {
					snap := q.procSig.Peek()
					detailAt := snap.detailAt
					if detailAt.IsZero() {
						detailAt = snap.startedAt
					}
					var since time.Duration
					if !detailAt.IsZero() {
						since = p.Now().Sub(detailAt)
					}
					subText := formatProcessingSubtitle(snap.kind, snap.label, snap.detail, since)
					if subText != "" {
						tl := p.ShapeText(subText, s.Of(s.FontSize(11), s.NoWrap(true), s.Ellipsis("…")), r.W)
						if tl != nil {
							p.Text(tl, r.X, r.Y+(r.H-tl.Height)*0.5, s.RGBA(186, 230, 253, 0.92))
						}
					}
					if !p.ReduceMotion() {
						p.AnimationFrameRate(2)
					}
				})
				ui.Effect(func() {
					_ = q.procSig.Get()
					subBox.Repaint()
				})

				// Slim luminous GPU progress bar with gentle OCR-wait creep
				var progBox ui.Element
				progBox = ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(2)).Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W <= 0 || r.H <= 0 {
						return
					}
					snap := q.procSig.Peek()
					displayPct := snap.percent
					if displayPct < 6 {
						displayPct = 6
					}
					detailAt := snap.detailAt
					if detailAt.IsZero() {
						detailAt = snap.startedAt
					}
					if displayPct < 92 && !detailAt.IsZero() {
						creep := float32(p.Now().Sub(detailAt).Seconds()) * 0.45
						capPct := displayPct + 16
						if capPct > 92 {
							capPct = 92
						}
						if displayPct+creep < capPct {
							displayPct += creep
						} else {
							displayPct = capPct
						}
					}
					if displayPct > 100 {
						displayPct = 100
					}

					p.Fill(r, s.RGBA(255, 255, 255, 0.14), 2)
					fillW := r.W * (displayPct / 100.0)
					if fillW < 10 {
						fillW = 10
					}
					if fillW > r.W {
						fillW = r.W
					}
					barCol := s.RGBA(56, 189, 248, 1)
					if snap.kind == "restore" {
						barCol = s.RGBA(52, 211, 153, 1)
					}
					p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barCol, 2)
					if !p.ReduceMotion() {
						p.AnimationFrameRate(4)
					}
				})
				ui.Effect(func() {
					_ = q.procSig.Get()
					progBox.Repaint()
				})
			})
		})
	})
}

func (q *QuickDropController) renderToastBubble() {
	stage := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent)).
		OnFileDragOver(func(over bool) {
			if over {
				q.setState(qdStateDragExpand)
			}
		}).
		OnFileDrop(func(files []string) {
			if len(files) > 0 {
				q.startFileJob("redact", files)
			}
		})

	stage.Children(func() {
		ui.Dynamic(func() {
			snap := q.toastSig.Get()
			tint := s.RGBA(11, 64, 78, 0.86)
			badgeFrom := s.RGBA(16, 185, 129, 1)
			badgeTo := s.RGBA(6, 182, 212, 1)
			borderCol := s.RGBA(52, 211, 153, 0.72)
			shadowCol := s.RGBA(16, 185, 129, 0.30)
			icon := lucide.Check()
			if !snap.ok {
				tint = s.RGBA(88, 22, 38, 0.88)
				badgeFrom = s.RGBA(239, 68, 68, 1)
				badgeTo = s.RGBA(244, 63, 94, 1)
				borderCol = s.RGBA(251, 113, 133, 0.75)
				shadowCol = s.RGBA(244, 63, 94, 0.30)
				icon = lucide.ShieldAlert()
			}

			bubble := ui.Row().
				Material(glass.Glass{Tint: tint}).
				Style(
					s.Position(s.Absolute), s.Right(10), s.Bottom(10), s.Width(336), s.Height(72),
					s.Radius(22), s.Padding(0, 12), s.Gap(10), s.Align(s.Center),
					s.BorderWidth(1.5), s.BorderColor(borderCol),
					s.Shadow(s.BoxShadow{Y: 10, Blur: 26, Color: shadowCol}),
					ui.Animate(&ui.Transition{Animation: ui.Snappy, Opacity: true, Pose: true}),
					s.Enter(s.Opacity(0), s.Y(18)),
				).
				OnHover(func(in bool) {
					q.mu.Lock()
					q.toastHovered = in
					q.mu.Unlock()
				})

			bubble.Children(func() {
				ui.Row().Style(
					s.Width(34), s.Height(34), s.Radius(17),
					ui.GradientFill(ui.LinearGradient{From: badgeFrom, To: badgeTo, Angle: 135, Oklab: true}),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Icon(icon).Style(s.Width(17), s.Height(17), s.TextColor(pal.white))
				})

				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(snap.title).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(s.RGBA(240, 249, 255, 0.98)), s.NoWrap(true), s.Ellipsis("…"))
					if snap.detail != "" {
						ui.Text(snap.detail).Style(s.FontSize(10.5), s.TextColor(s.RGBA(203, 232, 248, 0.88)), s.NoWrap(true), s.Ellipsis("…"))
					}
				})

				if snap.outPath != "" && q.deps.RevealInExplorer != nil {
					outPath := snap.outPath
					ui.Row().Style(
						s.Height(24), s.Padding(0, 8), s.Radius(12),
						s.Background(s.RGBA(255, 255, 255, 0.14)),
						s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.20)),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Hover(s.Background(s.RGBA(255, 255, 255, 0.24))),
					).OnClick(func() {
						_ = q.deps.RevealInExplorer(outPath)
					}).Children(func() {
						ui.Text("定位").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
					})
				}

				ui.Row().Style(
					s.Width(22), s.Height(22), s.Radius(11),
					s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.Hover(s.Background(s.RGBA(255, 255, 255, 0.16))),
				).OnClick(func() {
					q.setState(qdStateIdle)
				}).Children(func() {
					ui.Icon(lucide.X()).Style(s.Width(13), s.Height(13), s.TextColor(s.RGBA(224, 242, 254, 0.85)))
				})
			})
		})
	})
}
