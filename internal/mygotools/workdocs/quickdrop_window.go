package workdocsui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

// QuickDropDeps configures the compact always-on-top Quick Drop floating corner window.
type QuickDropDeps struct {
	Service           *wd.Service
	TriggerScreenshot func()
	RevealInExplorer  func(path string) error
	OnClose           func()
}

// OpenQuickDropWindow opens a lightweight always-on-top floating corner widget allowing
// 2-second file redaction-to-clipboard, AI output restoration, text safe paste/restore,
// and redacted screenshot capture on both Windows and macOS.
func OpenQuickDropWindow(deps QuickDropDeps) *mygo.Window {
	if deps.Service == nil {
		return nil
	}
	var (
		mu         sync.Mutex
		win        *mygo.Window
		mode       = "redact" // "redact" | "restore"
		statusText = "选择文件即可 2 秒脱敏写入剪贴板，切到 AI 直接 Ctrl+V"
		statusOK   = true
		lastOut    = ""
	)

	setStatus := func(ok bool, msg, outPath string) {
		mu.Lock()
		statusOK = ok
		statusText = msg
		lastOut = outPath
		w := win
		mu.Unlock()
		if w != nil {
			w.Invalidate()
		}
	}

	pickAndRun := func() {
		mu.Lock()
		curMode := mode
		parent := win
		mu.Unlock()
		go func() {
			title := "选择要脱敏并复制的文件（支持多选）"
			if curMode == "restore" {
				title = "选择 AI 输出的脱敏文件进行还原"
			}
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:   parent,
				Title:    title,
				Multiple: curMode == "redact",
			})
			if err != nil || len(paths) == 0 {
				return
			}
			if curMode == "redact" {
				res, err := deps.Service.CopyRedactedFilesToClipboard(paths, "quick_drop")
				if err != nil {
					setStatus(false, "安全拦截："+err.Error(), "")
					return
				}
				out := ""
				if len(res.StagedPaths) > 0 {
					out = res.StagedPaths[0]
				}
				setStatus(true, "✓ "+res.FormatReceiptSummary(), out)
				return
			}
			src := paths[0]
			outDir := filepath.Join(filepath.Dir(src), wd.RestoredOutputSubdir)
			rep, err := deps.Service.RestoreFileToDir(src, outDir, "quick_drop")
			if err != nil {
				setStatus(false, "还原失败："+err.Error(), "")
				return
			}
			setStatus(true, fmt.Sprintf("✓ 已还原 %d 处 → %s", rep.RestoredTokens, rep.OutputName), rep.OutputPath)
		}()
	}

	content := func(ctx *ui.Context) {
		mu.Lock()
		curMode := mode
		msg := statusText
		okFlag := statusOK
		outPath := lastOut
		mu.Unlock()

		isRestore := curMode == "restore"

		ui.Column(ctx).Fill().Background(pal.canvas).Padding(12, 14).Gap(10).Children(func() {
			// Mode switcher header
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				seg := ui.Row(ctx).Padding(2).Radius(6).Background(pal.subtle).Border(1, pal.border).Gap(2).Grow(1)
				seg.Children(func() {
					b1 := ui.Row(ctx.Key("qd-m-red")).Height(24).Grow(1).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if !isRestore {
						b1.Background(pal.accent)
					}
					b1.Children(func() {
						fg := pal.inkSecondary
						if !isRestore {
							fg = pal.white
						}
						ui.Text(ctx, "脱敏并复制").FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
					})
					if b1.Clicked() {
						mu.Lock()
						mode = "redact"
						statusOK = true
						statusText = "选择文件即可脱敏写入剪贴板，切到 AI 直接 Ctrl+V"
						lastOut = ""
						mu.Unlock()
						if win != nil {
							win.Invalidate()
						}
					}

					b2 := ui.Row(ctx.Key("qd-m-res")).Height(24).Grow(1).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if isRestore {
						b2.Background(pal.emerald)
					}
					b2.Children(func() {
						fg := pal.inkSecondary
						if isRestore {
							fg = pal.white
						}
						ui.Text(ctx, "AI 输出还原").FontSize(11.5).FontWeight(600).TextColor(fg).SingleLine()
					})
					if b2.Clicked() {
						mu.Lock()
						mode = "restore"
						statusOK = true
						statusText = "选择 AI 修改后的脱敏文件，自动吐出正式还原版"
						lastOut = ""
						mu.Unlock()
						if win != nil {
							win.Invalidate()
						}
					}
				})
			})

			// Main Drop / Pick Zone
			zoneBg, zoneBr, zoneFg := pal.accentBg, pal.accentBorder, pal.accentText
			zoneIcon := lucide.ShieldCheck()
			zoneTitle := "点击选择文件 · 脱敏并复制"
			if isRestore {
				zoneBg, zoneBr, zoneFg = pal.emeraldBg, pal.emeraldBorder, pal.emerald
				zoneIcon = lucide.RotateCcw()
				zoneTitle = "点击选择脱敏文件 · 一键还原"
			}
			drop := ui.Column(ctx.Key("qd-drop-zone")).
				Grow(1).AlignSelf(ui.Stretch).Radius(10).
				Background(zoneBg).Border(1, zoneBr).
				AlignItems(ui.Center).Justify(ui.Center).Gap(6).
				Cursor(ui.CursorPointer)
			drop.Children(func() {
				ui.Icon(ctx, zoneIcon).Size(22, 22).TextColor(zoneFg)
				ui.Text(ctx, zoneTitle).FontSize(12.5).FontWeight(600).TextColor(zoneFg).SingleLine()
			})
			if drop.Clicked() {
				pickAndRun()
			}

			// Receipt status strip
			stCol := pal.inkSecondary
			if !okFlag {
				stCol = pal.crimson
			} else if strings.HasPrefix(msg, "✓") {
				stCol = pal.emerald
			}
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, msg).FontSize(11).TextColor(stCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if outPath != "" && deps.RevealInExplorer != nil {
					if obsidianButton(ctx.Key("qd-reveal"), "定位", false).Height(22).Clicked() {
						_ = deps.RevealInExplorer(outPath)
					}
				}
			})

			// Bottom 1-click utility row
			ui.Row(ctx).Gap(6).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				if obsidianButton(ctx.Key("qd-txt-red"), "剪贴板脱敏", false).Height(26).Grow(1).Clicked() {
					go func() {
						txt, err := wd.ReadSystemClipboardText()
						if err != nil || strings.TrimSpace(txt) == "" {
							setStatus(false, "剪贴板无文字内容", "")
							return
						}
						res, err := deps.Service.SafePasteText(txt)
						if err != nil {
							setStatus(false, err.Error(), "")
							return
						}
						_ = wd.WriteSystemClipboardText(res.RedactedText)
						setStatus(true, fmt.Sprintf("✓ 剪贴板文字已脱敏 %d 处，直接 Ctrl+V", res.HitCount), "")
					}()
				}
				if obsidianButton(ctx.Key("qd-txt-res"), "剪贴板还原", false).Height(26).Grow(1).Clicked() {
					go func() {
						txt, err := wd.ReadSystemClipboardText()
						if err != nil || strings.TrimSpace(txt) == "" {
							setStatus(false, "剪贴板无文字内容", "")
							return
						}
						res, err := deps.Service.SafeRestoreText(txt)
						if err != nil {
							setStatus(false, err.Error(), "")
							return
						}
						_ = wd.WriteSystemClipboardText(res.RestoredText)
						setStatus(true, fmt.Sprintf("✓ 剪贴板文字已还原 %d 处，直接 Ctrl+V", res.RestoredCount), "")
					}()
				}
				if deps.TriggerScreenshot != nil {
					if obsidianButton(ctx.Key("qd-shot"), "打码截图", true).Height(26).Clicked() {
						deps.TriggerScreenshot()
					}
				}
			})
		})
	}

	w := mygo.NewWindow(mygo.WindowOptions{
		Title:       "方寸悬浮投递角",
		Content:     ui.View(content),
		Width:       340,
		Height:      248,
		MinWidth:    300,
		MinHeight:   220,
		AlwaysOnTop: true,
	})
	if w == nil {
		return nil
	}
	mu.Lock()
	win = w
	mu.Unlock()
	w.OnClose(func(*mygo.CloseEvent) {
		if deps.OnClose != nil {
			deps.OnClose()
		}
	})
	return w
}
