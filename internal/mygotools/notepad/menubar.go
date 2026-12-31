package notepadui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"fancun/assets"
	"fancun/internal/mygoui"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

type menuAnchor int

const (
	menuAnchorBottomLeft menuAnchor = iota
	menuAnchorTopLeft
	menuAnchorTopRight
)

func (c *controller) closeAllMenuPopovers() {
	c.menuFileOpen = false
	c.menuEditOpen = false
	c.menuSearchOpen = false
	c.menuEncodingOpen = false
	c.menuLangOpen = false
}

func (c *controller) anyTopMenuOpen() bool {
	return c.menuFileOpen || c.menuEditOpen || c.menuSearchOpen || c.menuEncodingOpen || c.menuLangOpen
}

func (c *controller) openOnlyTopMenu(target *bool) {
	c.closeAllMenuPopovers()
	*target = true
}

// desktopMenuPopup renders a compact, flush-aligned native desktop dropdown menu
// (tight 4px padding, crisp 1px border, subtle shadow, click-outside & Escape close).
func desktopMenuPopup(
	ctx *ui.Context,
	anchor ui.Element,
	open *bool,
	tk *theme.Tokens,
	pal *notepadPalette,
	width float32,
	maxHeight float32,
	anchorMode menuAnchor,
	content func(),
) {
	if anchor.Clicked() {
		*open = !*open
	}
	ui.PopoverBase(ctx, anchor, open, func(panel ui.Element) {
		switch anchorMode {
		case menuAnchorTopLeft:
			panel.AttachTo(anchor, ui.AnchorTopLeft, ui.AnchorBottomLeft).Margin(0, 0, 4, 0)
			panel.Transition(motion.Toward(motion.Popup(), motion.Top))
		case menuAnchorTopRight:
			panel.AttachTo(anchor, ui.AnchorTopRight, ui.AnchorBottomRight).Margin(0, 0, 4, 0)
			panel.Transition(motion.Toward(motion.Popup(), motion.Top))
		default:
			panel.AttachTo(anchor, ui.AnchorBottomLeft, ui.AnchorTopLeft).Margin(2, 0, 0, 0)
			panel.Transition(motion.Toward(motion.Popup(), motion.Bottom))
		}
		panel.AttachedOrigin().
			Width(width).
			Padding(4).
			Radius(6).
			Background(pal.editorBg).
			Border(1, pal.border).
			TextColor(pal.text)
		tk.Elevate(panel, theme.BoxShadowSecondary)
		panel.Children(func() {
			if maxHeight > 0 {
				ui.Scroll(ctx).MaxHeight(maxHeight).AlignSelf(ui.Stretch).Children(func() {
					ui.Column(ctx).Gap(1).AlignSelf(ui.Stretch).Children(content)
				})
			} else {
				ui.Column(ctx).Gap(1).AlignSelf(ui.Stretch).Children(content)
			}
		})
	})
}

var (
	winBrandSVG        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round"><path d="M4 2.5h5.5L13 6v7.5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-10a1 1 0 0 1 1-1Z"/><path d="M9.5 2.5V6H13"/><path d="M5.5 8.5h5"/><path d="M5.5 11h3.5"/></svg>`))
	winMinSVG          = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><line x1="1.5" y1="6" x2="10.5" y2="6"/></svg>`))
	winMaxSVG          = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.2"><rect x="1.75" y="1.75" width="8.5" height="8.5" rx="1"/></svg>`))
	winRestSVG         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.15"><rect x="1.75" y="3.5" width="6.75" height="6.75" rx="0.9"/><path d="M3.75 3.5V2.25a.75.75 0 0 1 .75-.75h5a.75.75 0 0 1 .75.75v5a.75.75 0 0 1-.75.75H8.5"/></svg>`))
	winCloseSVG        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round"><line x1="2.2" y1="2.2" x2="9.8" y2="9.8"/><line x1="9.8" y1="2.2" x2="2.2" y2="9.8"/></svg>`))
	notepadBrandOnce   sync.Once
	notepadBrandBitmap *ui.Bitmap
)

func getNotepadBrandBitmap() *ui.Bitmap {
	notepadBrandOnce.Do(func() {
		notepadBrandBitmap = mygoui.DecodeImageBytes(assets.NotepadLogoPNG)
	})
	return notepadBrandBitmap
}

func (c *controller) renderTitleMenuBar(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	anyOpen := c.anyTopMenuOpen()
	titleText := c.windowTitleText()
	isMax := c.isMaximized()

	bar := ui.Row(ctx).
		Height(34).
		Padding(0, 0, 0, 8).
		AlignItems(ui.Center).
		Background(pal.chromeBg).
		Shrink(0)
	barW := bar.Bounds().W

	bar.Children(func() {
		// App icon + Menu cluster (left)
		leftCluster := ui.Row(ctx).Gap(1).AlignItems(ui.Center).Shrink(0)
		leftCluster.Children(func() {
			ui.Box(ctx).
				Width(22).
				Height(22).
				Margin(0, 4, 0, 0).
				AlignItems(ui.Center).
				Justify(ui.Center).
				Shrink(0).
				DragWindow().
				Children(func() {
					if bmp := getNotepadBrandBitmap(); bmp != nil {
						ui.Image(ctx, bmp).Size(18, 18).Fit(ui.Contain)
					} else {
						ui.Icon(ctx, winBrandSVG).Size(15, 15).TextColor(pal.synLink)
					}
				})

			// 文件(F)
			fileBtn := menuBarItem(ctx, pal, "文件(F)", c.menuFileOpen)
			if anyOpen && !c.menuFileOpen && fileBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuFileOpen)
			}
			desktopMenuPopup(ctx, fileBtn, &c.menuFileOpen, tk, pal, 320, 520, menuAnchorBottomLeft, func() {
				c.renderFileMenu(ctx, pal)
			})

			// 编辑(E)
			editBtn := menuBarItem(ctx, pal, "编辑(E)", c.menuEditOpen)
			if anyOpen && !c.menuEditOpen && editBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuEditOpen)
			}
			desktopMenuPopup(ctx, editBtn, &c.menuEditOpen, tk, pal, 210, 0, menuAnchorBottomLeft, func() {
				c.renderEditMenu(ctx, pal)
			})

			// 搜索(S)
			searchBtn := menuBarItem(ctx, pal, "搜索(S)", c.menuSearchOpen)
			if anyOpen && !c.menuSearchOpen && searchBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuSearchOpen)
			}
			desktopMenuPopup(ctx, searchBtn, &c.menuSearchOpen, tk, pal, 200, 0, menuAnchorBottomLeft, func() {
				c.renderSearchMenu(ctx, pal)
			})

			// 编码(N)
			encBtn := menuBarItem(ctx, pal, "编码(N)", c.menuEncodingOpen)
			if anyOpen && !c.menuEncodingOpen && encBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuEncodingOpen)
			}
			desktopMenuPopup(ctx, encBtn, &c.menuEncodingOpen, tk, pal, 200, 440, menuAnchorBottomLeft, func() {
				if tab, ok := c.activeTabCopy(); ok {
					c.renderEncodingMenuItems(ctx, pal, tab, &c.menuEncodingOpen)
				}
			})

			// 语言(L)
			langBtn := menuBarItem(ctx, pal, "语言(L)", c.menuLangOpen)
			if anyOpen && !c.menuLangOpen && langBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuLangOpen)
			}
			desktopMenuPopup(ctx, langBtn, &c.menuLangOpen, tk, pal, 176, 360, menuAnchorBottomLeft, func() {
				if tab, ok := c.activeTabCopy(); ok {
					c.renderLanguageMenuItems(ctx, pal, tab.Language, &c.menuLangOpen)
				}
			})

			// 设置(T) — opens dedicated Notepad Settings dialog
			settingsBtn := menuBarItem(ctx, pal, "设置(T)", c.settingsModalOpen)
			if settingsBtn.Clicked() {
				c.closeAllMenuPopovers()
				c.refreshShellAssocStatus()
				c.settingsModalOpen = true
			}
		})

		leftW := leftCluster.Bounds().W + 8
		const rightW float32 = 46 * 3
		sideMax := max(leftW, rightW)
		centeredMaxW := barW - 2*sideMax - 24
		trueCenter := barW <= 0 || centeredMaxW >= 140

		// Draggable window region (drag to move, double-click to maximize/restore)
		dragSpacer := ui.Row(ctx).
			Grow(1).
			MinWidth(24).
			FillHeight().
			Padding(0, 12).
			AlignItems(ui.Center).
			Justify(ui.Center).
			DragWindow()
		if !trueCenter {
			// Narrow window fallback: stay strictly between menus and caption buttons without overlapping
			dragSpacer.Children(func() {
				ui.Text(ctx, titleText).
					FontSize(12).
					FontWeight(500).
					TextColor(pal.textMuted).
					SingleLine().
					Ellipsis("…")
			})
		}

		// Custom Windows 11-style caption controls (right)
		ui.Row(ctx).FillHeight().AlignItems(ui.Stretch).Shrink(0).Children(func() {
			// Minimize
			minBtn := captionControlBtn(ctx, pal, winMinSVG, "最小化", false)
			if minBtn.Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Minimize()
				}
			}

			// Maximize / Restore (with Windows 11 Snap Layouts support via MaximizeButton())
			maxIcon := winMaxSVG
			maxLabel := "最大化"
			if isMax {
				maxIcon = winRestSVG
				maxLabel = "还原"
			}
			maxBtn := captionControlBtn(ctx, pal, maxIcon, maxLabel, false).MaximizeButton()
			if maxBtn.Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					if isMax {
						win.Unmaximize()
						c.setMaximized(false)
					} else {
						win.Maximize()
						c.setMaximized(true)
					}
				}
			}

			// Close
			closeBtn := captionControlBtn(ctx, pal, winCloseSVG, "关闭", true)
			if closeBtn.Clicked() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Close()
				}
			}
		})

		// True window-centered title overlay (PassThrough keeps DragWindow drag & double-click working)
		if trueCenter {
			titleLayer := ui.Row(ctx).
				Absolute().
				Top(0).Bottom(0).Left(0).Right(0).
				AlignItems(ui.Center).
				Justify(ui.Center).
				PassThrough()
			titleLayer.Children(func() {
				t := ui.Text(ctx, titleText).
					FontSize(12).
					FontWeight(500).
					TextColor(pal.textMuted).
					SingleLine().
					Ellipsis("…").
					PassThrough()
				if barW > 0 && centeredMaxW > 0 {
					t.MaxWidth(centeredMaxW)
				}
			})
		}
	})
}

func captionControlBtn(ctx *ui.Context, pal *notepadPalette, icon *ui.SVG, label string, danger bool) ui.Element {
	btn := ui.ButtonBase(ctx).
		Width(46).
		FillHeight().
		Label(label).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0)
	fg := pal.text
	if btn.Hovered() {
		if danger {
			btn.Background(ui.RGB(0xE8, 0x11, 0x23))
			fg = ui.RGB(0xFF, 0xFF, 0xFF)
		} else {
			btn.Background(pal.hoverBg)
		}
	}
	btn.Children(func() {
		ui.Icon(ctx, icon).Size(11, 11).TextColor(fg)
	})
	return btn
}

func menuBarItem(ctx *ui.Context, pal *notepadPalette, label string, active bool) ui.Element {
	el := ui.Row(ctx).
		Height(22).
		Padding(0, 8).
		Radius(4).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	if active {
		el.Background(pal.hoverBg)
	} else if el.Hovered() {
		el.Background(pal.hoverBg)
	}
	el.Children(func() {
		ui.Text(ctx, label).
			FontSize(12).
			FontWeight(boolWeight(active, 600, 400)).
			TextColor(pal.text).
			SingleLine()
	})
	return el
}

func menuSeparator(ctx *ui.Context, pal *notepadPalette) {
	ui.Box(ctx).Height(1).Margin(4, 4).AlignSelf(ui.Stretch).Background(pal.border).Shrink(0)
}

func menuSectionLabel(ctx *ui.Context, pal *notepadPalette, label string) {
	ui.Text(ctx, label).
		FontSize(11).
		FontWeight(600).
		TextColor(pal.textMuted).
		Padding(4, 10, 2, 10).
		SingleLine()
}

func menuActionRow(ctx *ui.Context, pal *notepadPalette, label, shortcut string, disabled bool) ui.Element {
	return menuRowCore(ctx, pal, label, shortcut, false, false, disabled)
}

func menuCheckRow(ctx *ui.Context, pal *notepadPalette, label string, checked bool, disabled bool) ui.Element {
	return menuRowCore(ctx, pal, label, "", true, checked, disabled)
}

func menuRowCore(ctx *ui.Context, pal *notepadPalette, label, shortcut string, checkable, checked, disabled bool) ui.Element {
	el := ui.Row(ctx).
		Height(26).
		Padding(0, 10).
		Gap(8).
		Radius(4).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch)
	if !disabled {
		el.Cursor(ui.CursorPointer)
		if el.Hovered() {
			el.Background(pal.hoverBg)
		} else if checkable && checked {
			el.Background(pal.activeBg)
		}
	}
	fg := pal.text
	scCol := pal.textMuted
	if checkable && checked && !disabled {
		fg = pal.cleanDot
	}
	if disabled {
		fg = pal.lineNum
		scCol = pal.lineNum
	}
	el.Children(func() {
		ui.Text(ctx, label).
			FontSize(12).
			FontWeight(boolWeight(checkable && checked, 600, 400)).
			TextColor(fg).
			SingleLine().
			Ellipsis("…").
			Grow(1).
			MinWidth(0)
		if shortcut != "" {
			ui.Text(ctx, shortcut).
				Font(mygoui.MonoFont).
				FontSize(11).
				TextColor(scCol).
				SingleLine().
				Shrink(0)
		}
		if checkable && checked && !disabled {
			ui.Icon(ctx, lucide.Check()).Size(13, 13).TextColor(pal.cleanDot).Shrink(0)
		}
	})
	return el
}

func langMenuLabel(lang notepad.Language) string {
	switch lang {
	case notepad.LangText:
		return "纯文本"
	case notepad.LangJSON:
		return "JSON"
	case notepad.LangSQL:
		return "SQL"
	case notepad.LangMarkdown:
		return "Markdown"
	case notepad.LangHTML:
		return "HTML"
	case notepad.LangXML:
		return "XML"
	case notepad.LangYAML:
		return "YAML"
	case notepad.LangPython:
		return "Python"
	case notepad.LangGo:
		return "Go"
	case notepad.LangJS:
		return "JavaScript / TS"
	case notepad.LangShell:
		return "Shell / Script"
	case notepad.LangINI:
		return "INI / Config"
	default:
		return lang.Label()
	}
}

func (c *controller) renderFileMenu(ctx *ui.Context, pal *notepadPalette) {
	tab, hasTab := c.activeTabCopy()
	hasFilePath := hasTab && strings.TrimSpace(tab.FilePath) != ""
	c.mu.Lock()
	recent := append([]notepad.RecentFile(nil), c.recentFiles...)
	canReopen := c.canReopenClosed
	c.mu.Unlock()

	// Group 1: 新建 / 打开 / 打开所在文件夹
	if menuActionRow(ctx, pal, "新建(N)", "Ctrl+N", false).Clicked() {
		c.menuFileOpen = false
		c.createNewTab()
	}
	if menuActionRow(ctx, pal, "打开(O)...", "Ctrl+O", false).Clicked() {
		c.menuFileOpen = false
		c.openFileDialog()
	}
	if menuActionRow(ctx, pal, "打开所在文件夹", "", !hasFilePath).Clicked() && hasFilePath {
		c.menuFileOpen = false
		c.showActiveFileInFolder(tab.FilePath)
	}

	menuSeparator(ctx, pal)

	// Group 2: 保存 / 另存为 / 拷贝另存为 / 全部保存 / 重命名 / 关闭 / 全部关闭
	if menuActionRow(ctx, pal, "保存(S)", "Ctrl+S", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.saveActiveTab()
	}
	if menuActionRow(ctx, pal, "另存为(A)...", "Ctrl+Alt+S", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.saveActiveTabAsDialog()
	}
	if menuActionRow(ctx, pal, "拷贝另存为...", "", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.saveActiveTabCopyDialog()
	}
	if menuActionRow(ctx, pal, "全部保存(E)", "Ctrl+Shift+S", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.saveAllTabs()
	}
	if menuActionRow(ctx, pal, "重命名...", "", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.openRenameModal(tab)
	}
	if menuActionRow(ctx, pal, "关闭(C)", "Ctrl+W", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.closeTab(tab.ID)
	}
	if menuActionRow(ctx, pal, "全部关闭", "Ctrl+Shift+W", !hasTab).Clicked() && hasTab {
		c.menuFileOpen = false
		c.closeAllTabs()
	}

	// Group 3: 编号最近文件列表 + 恢复最近关闭 + 打开全部最近文件 + 清除历史
	if len(recent) > 0 {
		menuSeparator(ctx, pal)
		limit := len(recent)
		if limit > 10 {
			limit = 10
		}
		for i := 0; i < limit; i++ {
			item := recent[i]
			label := fmt.Sprintf("%d: %s", i+1, item.Path)
			if menuActionRow(ctx, pal, label, "", false).Clicked() {
				c.menuFileOpen = false
				c.openFilePath(item.Path)
			}
		}
	}

	menuSeparator(ctx, pal)

	if menuActionRow(ctx, pal, "恢复最近关闭的文件", "Ctrl+Shift+T", !canReopen).Clicked() && canReopen {
		c.menuFileOpen = false
		c.reopenLastClosed()
	}
	if menuActionRow(ctx, pal, "打开全部最近文件", "", len(recent) == 0).Clicked() && len(recent) > 0 {
		c.menuFileOpen = false
		c.openAllRecentFiles(recent)
	}
	if menuActionRow(ctx, pal, "清除历史记录", "", len(recent) == 0).Clicked() && len(recent) > 0 {
		c.menuFileOpen = false
		if c.deps.Notepad != nil {
			c.deps.Notepad.ClearRecentFiles()
			c.refreshFromService()
			c.toasts.Info(c.currentWindow(), "已清除最近文件历史")
		}
	}

	menuSeparator(ctx, pal)

	if menuActionRow(ctx, pal, "退出窗口(X)", "Alt+F4", false).Clicked() {
		c.menuFileOpen = false
		if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
			win.Close()
		}
	}
}

func (c *controller) renderEditMenu(ctx *ui.Context, pal *notepadPalette) {
	tab, hasTab := c.activeTabCopy()
	if menuActionRow(ctx, pal, "复制全部文本", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		if c.deps.CopyText != nil && c.deps.CopyText(c.activeContent) {
			c.toasts.Success(c.currentWindow(), "已复制全部文本")
		}
	}
	if tab.Large {
		if menuActionRow(ctx, pal, "复制当前行", "", false).Clicked() {
			c.menuEditOpen = false
			if doc := c.ensureLargeState(tab); doc != nil && c.deps.CopyText != nil {
				if line, _ := doc.LineText(c.large.selectedLine, false); c.deps.CopyText(line) {
					c.toasts.Success(c.currentWindow(), fmt.Sprintf("已复制第 %d 行", c.large.selectedLine+1))
				}
			}
		}
	}
	if menuCheckRow(ctx, pal, "自动换行", tab.WordWrap, !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.toggleWordWrap()
	}
	menuSeparator(ctx, pal)
	if menuActionRow(ctx, pal, "JSON 无损格式化", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.formatActiveJSON()
	}
	if menuActionRow(ctx, pal, "JSON 压缩", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.minifyActiveJSON()
	}
	if menuActionRow(ctx, pal, "SQL 格式化", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.formatActiveSQL()
	}
	if menuActionRow(ctx, pal, "SQL 压缩", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.minifyActiveSQL()
	}
	if menuActionRow(ctx, pal, "XML 格式化", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.formatActiveXML()
	}
	if menuActionRow(ctx, pal, "XML 压缩", "", !hasTab || tab.Large).Clicked() && hasTab && !tab.Large {
		c.menuEditOpen = false
		c.minifyActiveXML()
	}
}

func (c *controller) renderSearchMenu(ctx *ui.Context, pal *notepadPalette) {
	tab, hasTab := c.activeTabCopy()
	if menuActionRow(ctx, pal, "查找...", "Ctrl+F", !hasTab).Clicked() && hasTab {
		c.menuSearchOpen = false
		c.findOpen = true
		c.focusFindNext = true
	}
	if menuActionRow(ctx, pal, "下一个匹配", "Enter", !hasTab || c.findQuery == "").Clicked() && hasTab && c.findQuery != "" {
		c.menuSearchOpen = false
		if tab.Large {
			c.jumpLargeFindMatch(1)
		} else {
			c.jumpFindMatch(1)
		}
	}
	if menuActionRow(ctx, pal, "上一个匹配", "", !hasTab || c.findQuery == "").Clicked() && hasTab && c.findQuery != "" {
		c.menuSearchOpen = false
		if tab.Large {
			c.jumpLargeFindMatch(-1)
		} else {
			c.jumpFindMatch(-1)
		}
	}
	if tab.Large {
		menuSeparator(ctx, pal)
		if menuActionRow(ctx, pal, "跳转到行...", "Ctrl+G", false).Clicked() {
			c.menuSearchOpen = false
			c.large.gotoOpen = true
			c.large.focusGotoNext = true
		}
	}
}

func (c *controller) renderEncodingMenuItems(ctx *ui.Context, pal *notepadPalette, tab notepad.Tab, openFlag *bool) {
	menuSectionLabel(ctx, pal, "转换为编码")
	for _, enc := range notepad.AllEncodings {
		enc := enc
		if menuCheckRow(ctx, pal, string(enc), enc == tab.Encoding, false).Clicked() {
			*openFlag = false
			c.convertActiveEncoding(enc)
		}
	}
	if tab.FilePath != "" {
		menuSeparator(ctx, pal)
		menuSectionLabel(ctx, pal, "以编码重新打开")
		for _, enc := range notepad.AllEncodings {
			enc := enc
			if menuActionRow(ctx, pal, "按 "+string(enc)+" 读取", "", false).Clicked() {
				*openFlag = false
				c.reloadActiveEncoding(enc)
			}
		}
	}
	menuSeparator(ctx, pal)
	menuSectionLabel(ctx, pal, "换行符格式")
	if menuCheckRow(ctx, pal, "Windows (CR LF)", tab.EOL == notepad.EOLCRLF, false).Clicked() {
		*openFlag = false
		c.setActiveEOL(notepad.EOLCRLF)
	}
	if menuCheckRow(ctx, pal, "Unix (LF)", tab.EOL == notepad.EOLLF, false).Clicked() {
		*openFlag = false
		c.setActiveEOL(notepad.EOLLF)
	}
}

func (c *controller) renderLanguageMenuItems(ctx *ui.Context, pal *notepadPalette, current notepad.Language, openFlag *bool) {
	for _, lang := range notepad.AllLanguages {
		lang := lang
		if menuCheckRow(ctx, pal, langMenuLabel(lang), lang == current, false).Clicked() {
			*openFlag = false
			c.setActiveLanguage(lang)
		}
	}
}

func (c *controller) renderSettingsModal(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	if !c.assocStatusLoaded {
		c.refreshShellAssocStatus()
	}
	st := c.assocStatus
	zoomPct := int((c.currentFontSize()/notepad.DefaultFontSize)*100 + 0.5)
	curTheme := c.currentTheme()

	backdrop := ui.Column(ctx).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(tk.BgMask)

	backdrop.Children(func() {
		card := ui.Column(ctx).
			Width(500).
			Padding(20).
			Gap(14).
			Radius(10).
			Background(pal.editorBg).
			Border(1, pal.border)

		card.Children(func() {
			// Header
			ui.Row(ctx).AlignItems(ui.Center).Children(func() {
				ui.Text(ctx, "记事本设置").FontSize(15).FontWeight(700).TextColor(pal.text).Grow(1)
				if toolBtn(ctx, pal, lucide.X(), "", false).Clicked() {
					c.settingsModalOpen = false
				}
			})
			notepadDividerH(ctx, pal)

			// Section 1: Independent Theme Setting (default GitHub Light)
			ui.Column(ctx).Gap(8).Children(func() {
				ui.Text(ctx, "外观与主题").FontSize(13).FontWeight(600).TextColor(pal.textMuted)
				ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
					ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(ctx, "记事本独立配色").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
						ui.Text(ctx, "独立于方寸全局主题，默认 GitHub 亮色").FontSize(12).TextColor(pal.textMuted).SingleLine()
					})
					for _, opt := range []notepad.Theme{
						notepad.ThemeGitHubLight,
						notepad.ThemeGitHubDark,
						notepad.ThemeFollowApp,
					} {
						opt := opt
						if action.Button(ctx, opt.Label(), action.ButtonProps{
							Size:    theme.Small,
							Variant: boolButtonVariant(curTheme == opt),
						}).Clicked() {
							c.setTheme(opt)
						}
					}
				})
			})

			notepadDividerH(ctx, pal)

			// Section 2: Windows Shell Integration
			ui.Column(ctx).Gap(8).Children(func() {
				ui.Text(ctx, "系统打开方式与右键菜单").FontSize(13).FontWeight(600).TextColor(pal.textMuted)
				if !st.Supported {
					ui.Text(ctx, "仅在 Windows 系统上支持注册资源管理器右键菜单与默认打开方式。").FontSize(12).TextColor(pal.textMuted)
				} else {
					ui.Row(ctx).Padding(8, 10).Gap(10).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
						ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
							ui.Text(ctx, "资源管理器右键菜单").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
							ui.Text(ctx, "任意文件右键显示「使用 Fancun 记事本打开」").FontSize(12).TextColor(pal.textMuted).SingleLine()
						})
						label := "启用"
						variant := action.Primary
						if st.ContextMenuRegistered {
							label = "移除"
							variant = action.Default
						}
						if action.Button(ctx, label, action.ButtonProps{Size: theme.Small, Variant: variant}).Clicked() {
							c.toggleContextMenuAssoc()
						}
					})

					ui.Row(ctx).Padding(8, 10).Gap(10).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
						ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
							ui.Text(ctx, "打开方式 / 默认应用注册").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
							ui.Text(ctx, "注册到 Windows「打开方式」与「默认应用」列表").FontSize(12).TextColor(pal.textMuted).SingleLine()
						})
						label := "注册"
						variant := action.Primary
						if st.DefaultAppRegistered {
							label = "移除"
							variant = action.Default
						}
						if action.Button(ctx, label, action.ButtonProps{Size: theme.Small, Variant: variant}).Clicked() {
							c.toggleDefaultAppAssoc()
						}
					})

					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
						if action.Button(ctx, "打开 Windows 默认应用设置", action.ButtonProps{
							Size:    theme.Small,
							Variant: action.Default,
						}).Clicked() {
							if !st.DefaultAppRegistered {
								_ = notepad.RegisterShellIntegration("", "", false, true)
								c.refreshShellAssocStatus()
							}
							c.openExternalURL("ms-settings:defaultapps")
						}
						ui.Text(ctx, "可在系统设置中将 .txt/.md/.json/.sql 等设为默认").FontSize(11).TextColor(pal.textMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
				}
			})

			notepadDividerH(ctx, pal)

			// Section 3: Editor Defaults
			ui.Column(ctx).Gap(8).Children(func() {
				ui.Text(ctx, "编辑与显示").FontSize(13).FontWeight(600).TextColor(pal.textMuted)

				// Font size control
				ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
					ui.Column(ctx).Gap(2).Grow(1).Children(func() {
						ui.Text(ctx, "正文字号（支持 Ctrl + 滚轮缩放）").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
						ui.Text(ctx, fmt.Sprintf("当前 %.0f px（%d%%）", c.currentFontSize(), zoomPct)).FontSize(12).TextColor(pal.textMuted).SingleLine()
					})
					if action.Button(ctx, "A-", action.ButtonProps{Size: theme.Small, Variant: action.Default}).Clicked() {
						c.adjustFontSize(-1)
					}
					if action.Button(ctx, "100%", action.ButtonProps{Size: theme.Small, Variant: action.Default}).Clicked() {
						c.resetFontSize()
					}
					if action.Button(ctx, "A+", action.ButtonProps{Size: theme.Small, Variant: action.Default}).Clicked() {
						c.adjustFontSize(1)
					}
				})

				// Default word wrap for new tabs
				ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
					ui.Column(ctx).Gap(2).Grow(1).Children(func() {
						ui.Text(ctx, "新建标签默认自动换行").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
						ui.Text(ctx, "影响之后新建的标签页").FontSize(12).TextColor(pal.textMuted).SingleLine()
					})
					wrapLabel := "已关闭"
					wrapVar := action.Default
					if c.defaultWordWrap {
						wrapLabel = "已开启"
						wrapVar = action.Primary
					}
					if action.Button(ctx, wrapLabel, action.ButtonProps{Size: theme.Small, Variant: wrapVar}).Clicked() {
						c.defaultWordWrap = !c.defaultWordWrap
						if c.deps.Notepad != nil {
							c.deps.Notepad.SetDefaultWordWrap(c.defaultWordWrap)
						}
					}
				})

				// Default EOL for new tabs
				ui.Row(ctx).Padding(8, 10).Gap(8).Radius(6).Background(pal.toolbarBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
					ui.Column(ctx).Gap(2).Grow(1).Children(func() {
						ui.Text(ctx, "新建标签默认换行符").FontSize(13).FontWeight(600).TextColor(pal.text).SingleLine()
						ui.Text(ctx, c.defaultEOL.Label()).FontSize(12).TextColor(pal.textMuted).SingleLine()
					})
					if action.Button(ctx, "CR LF", action.ButtonProps{
						Size:    theme.Small,
						Variant: boolButtonVariant(c.defaultEOL == notepad.EOLCRLF),
					}).Clicked() {
						c.defaultEOL = notepad.EOLCRLF
						if c.deps.Notepad != nil {
							c.deps.Notepad.SetDefaultEOL(notepad.EOLCRLF)
						}
					}
					if action.Button(ctx, "LF", action.ButtonProps{
						Size:    theme.Small,
						Variant: boolButtonVariant(c.defaultEOL == notepad.EOLLF),
					}).Clicked() {
						c.defaultEOL = notepad.EOLLF
						if c.deps.Notepad != nil {
							c.deps.Notepad.SetDefaultEOL(notepad.EOLLF)
						}
					}
				})
			})

			ui.Row(ctx).Justify(ui.End).Children(func() {
				if action.Button(ctx, "完成", action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
					c.settingsModalOpen = false
				}
			})
		})
	})
}

func (c *controller) renderRenameModal(ctx *ui.Context, tk *theme.Tokens, pal *notepadPalette) {
	backdrop := ui.Column(ctx).
		Absolute().
		Top(0).Left(0).Right(0).Bottom(0).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Background(tk.BgMask)

	backdrop.Children(func() {
		ui.Column(ctx).
			Width(380).
			Padding(18).
			Gap(12).
			Radius(10).
			Background(pal.editorBg).
			Border(1, pal.border).
			Children(func() {
				ui.Text(ctx, "重命名文件").FontSize(15).FontWeight(700).TextColor(pal.text)
				inp := field.Input(ctx, &c.renameDraft, field.InputProps{
					Placeholder: "输入新文件名…",
					Size:        theme.Small,
				}).AlignSelf(ui.Stretch)
				if c.focusRenameNext {
					inp.Focus()
					c.focusRenameNext = false
				}
				if inp.Submitted() {
					c.commitRename()
				}
				ui.Row(ctx).Gap(8).Justify(ui.End).Children(func() {
					if action.Button(ctx, "取消", action.ButtonProps{Size: theme.Small, Variant: action.Default}).Clicked() {
						c.renameModalOpen = false
					}
					if action.Button(ctx, "确定", action.ButtonProps{Size: theme.Small, Variant: action.Primary}).Clicked() {
						c.commitRename()
					}
				})
			})
	})
}

func (c *controller) toggleContextMenuAssoc() {
	var err error
	if c.assocStatus.ContextMenuRegistered {
		err = notepad.UnregisterShellIntegration(true, false)
	} else {
		err = notepad.RegisterShellIntegration("", "", true, false)
	}
	if err != nil {
		c.toasts.Error(c.currentWindow(), "更新右键菜单失败："+err.Error())
		return
	}
	c.refreshShellAssocStatus()
	if c.assocStatus.ContextMenuRegistered {
		c.toasts.Success(c.currentWindow(), "已添加右键「使用 Fancun 记事本打开」")
	} else {
		c.toasts.Info(c.currentWindow(), "已移除右键菜单入口")
	}
}

func (c *controller) toggleDefaultAppAssoc() {
	var err error
	if c.assocStatus.DefaultAppRegistered {
		err = notepad.UnregisterShellIntegration(false, true)
	} else {
		err = notepad.RegisterShellIntegration("", "", false, true)
	}
	if err != nil {
		c.toasts.Error(c.currentWindow(), "更新默认应用注册失败："+err.Error())
		return
	}
	c.refreshShellAssocStatus()
	if c.assocStatus.DefaultAppRegistered {
		c.toasts.Success(c.currentWindow(), "已注册到 Windows 打开方式与默认应用")
	} else {
		c.toasts.Info(c.currentWindow(), "已取消默认应用注册")
	}
}

func (c *controller) showActiveFileInFolder(path string) {
	go func() {
		mygo.Shell.ShowItemInFolder(path)
	}()
}

func (c *controller) saveActiveTabCopyDialog() {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	defaultName := tab.Title
	if tab.FilePath != "" {
		ext := filepath.Ext(tab.FilePath)
		base := strings.TrimSuffix(tab.FilePath, ext)
		defaultName = base + "_copy" + ext
	}
	win := c.currentWindow()
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "拷贝另存为",
			DefaultPath: defaultName,
			Filters: []mygo.FileFilter{
				{Name: "所有文件", Extensions: []string{"*"}},
			},
		})
		if err != nil || strings.TrimSpace(path) == "" {
			return
		}
		c.deps.Notepad.Flush()
		if err := c.deps.Notepad.SaveTabCopy(tab.ID, path); err != nil {
			c.toasts.Error(win, "拷贝另存失败："+err.Error())
			return
		}
		c.toasts.Success(win, "已保存副本到 "+filepath.Base(path))
	}()
}

func (c *controller) saveAllTabs() {
	if c.deps.Notepad == nil {
		return
	}
	c.deps.Notepad.Flush()
	saved, skipped, err := c.deps.Notepad.SaveAll()
	if err != nil {
		c.toasts.Error(c.currentWindow(), "全部保存失败："+err.Error())
		return
	}
	c.refreshFromService()
	switch {
	case saved > 0 && skipped > 0:
		c.toasts.Success(c.currentWindow(), fmt.Sprintf("已保存 %d 个文件（跳过 %d 个未命名草稿）", saved, skipped))
	case saved > 0:
		c.toasts.Success(c.currentWindow(), fmt.Sprintf("已全部保存（%d 个文件）", saved))
	case skipped > 0:
		c.toasts.Info(c.currentWindow(), fmt.Sprintf("当前有 %d 个未命名草稿，已自动存档", skipped))
	default:
		c.toasts.Info(c.currentWindow(), "所有文件均已保存")
	}
}

func (c *controller) reopenLastClosed() {
	if c.deps.Notepad == nil {
		return
	}
	_, ok, err := c.deps.Notepad.ReopenLastClosed()
	if err != nil {
		c.toasts.Error(c.currentWindow(), "恢复文件失败："+err.Error())
		return
	}
	if !ok {
		c.toasts.Info(c.currentWindow(), "没有可恢复的最近关闭文件")
		return
	}
	c.refreshFromService()
}

func (c *controller) openAllRecentFiles(recent []notepad.RecentFile) {
	if c.deps.Notepad == nil || len(recent) == 0 {
		return
	}
	limit := len(recent)
	if limit > 10 {
		limit = 10
	}
	opened := 0
	for i := 0; i < limit; i++ {
		if _, err := c.deps.Notepad.OpenFile(recent[i].Path); err == nil {
			opened++
		}
	}
	if opened > 0 {
		c.refreshFromService()
		c.toasts.Success(c.currentWindow(), fmt.Sprintf("已打开 %d 个最近文件", opened))
	} else {
		c.toasts.Warning(c.currentWindow(), "最近文件均无法打开")
	}
}

func (c *controller) openRenameModal(tab notepad.Tab) {
	c.renameTabID = tab.ID
	c.renameDraft = tab.Title
	c.renameModalOpen = true
	c.focusRenameNext = true
}

func (c *controller) commitRename() {
	if c.deps.Notepad == nil {
		c.renameModalOpen = false
		return
	}
	if _, err := c.deps.Notepad.RenameTab(c.renameTabID, c.renameDraft); err != nil {
		c.toasts.Error(c.currentWindow(), "重命名失败："+err.Error())
		return
	}
	c.renameModalOpen = false
	c.refreshFromService()
	c.toasts.Success(c.currentWindow(), "已重命名")
}

func (c *controller) setActiveEOL(eol notepad.EOL) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetEOL(tab.ID, eol); ok {
		c.replaceCachedTab(updated)
		c.toasts.Info(c.currentWindow(), "换行符已切换为 "+eol.Label())
	}
}

func boolButtonVariant(active bool) action.ButtonVariant {
	if active {
		return action.Primary
	}
	return action.Default
}
