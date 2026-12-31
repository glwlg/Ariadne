package workdocsui

import (
	"fmt"
	"strings"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

func (c *controller) closeAllTopMenus() {
	c.menuWSOpen = false
	c.menuDocOpen = false
}

func (c *controller) anyTopMenuOpen() bool {
	return c.menuWSOpen || c.menuDocOpen
}

func (c *controller) openOnlyTopMenu(target *bool) {
	c.closeAllTopMenus()
	*target = true
}

func (c *controller) appTitle() string {
	if t := strings.TrimSpace(c.deps.AppTitle); t != "" {
		return t
	}
	return "Fancun 工作文档"
}

func (c *controller) windowHeaderTitle(workspaces []wd.Workspace) string {
	appName := c.appTitle()
	if c.page == pageSettings {
		return "设置 · " + settingsTabTitle(c.settingsTab) + " - " + appName
	}
	for _, ws := range workspaces {
		if ws.ID == c.activeWorkspaceID {
			lbl := ws.Name
			if ws.IsOneDrive {
				lbl += " · OneDrive"
			}
			return lbl + " - " + appName
		}
	}
	return appName
}

func wdMenuBarItem(ctx *ui.Context, label string, active bool) ui.Element {
	el := ui.Row(ctx).
		Height(22).
		Padding(0, 8).
		Radius(4).
		AlignItems(ui.Center).
		Shrink(0).
		Cursor(ui.CursorPointer)
	if active || el.Hovered() {
		el.Background(pal.hover)
	}
	fw := 400
	if active {
		fw = 600
	}
	el.Children(func() {
		ui.Text(ctx, label).
			FontSize(12).
			FontWeight(fw).
			TextColor(pal.inkPrimary).
			SingleLine()
	})
	return el
}

func wdMenuPopup(ctx *ui.Context, anchor ui.Element, open *bool, width float32, content func()) {
	if anchor.Clicked() {
		*open = !*open
	}
	ui.PopoverBase(ctx, anchor, open, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomLeft, ui.AnchorTopLeft).
			Margin(2, 0, 0, 0).
			AttachedOrigin().
			Width(width).
			Padding(5).
			Radius(7).
			Background(pal.canvas).
			Border(1, pal.borderStrong).
			Shadow(0, 8, 24, 0, ui.RGBA(28, 25, 23, 0.12)).
			Transition(motion.Toward(motion.Popup(), motion.Bottom))
		panel.Children(func() {
			ui.Column(ctx).Gap(1).AlignSelf(ui.Stretch).Children(content)
		})
	})
}

func wdMenuSep(ctx *ui.Context) {
	ui.Box(ctx).Height(1).Margin(4, 4).AlignSelf(ui.Stretch).Background(pal.border).Shrink(0)
}

func wdMenuActionRow(ctx *ui.Context, key, label, shortcut string, checked, disabled bool) ui.Element {
	el := ui.Row(ctx.Key(key)).
		Height(27).
		Padding(0, 10).
		Gap(8).
		Radius(4).
		AlignItems(ui.Center).
		AlignSelf(ui.Stretch)
	if !disabled {
		el.Cursor(ui.CursorPointer)
		if el.Hovered() {
			el.Background(pal.hover)
		} else if checked {
			el.Background(pal.selected)
		}
	}
	fg := pal.inkPrimary
	scCol := pal.inkMuted
	fw := 400
	if checked && !disabled {
		fg = pal.accentText
		fw = 600
	}
	if disabled {
		fg = pal.inkMuted
	}
	el.Children(func() {
		ui.Text(ctx, label).
			FontSize(12).
			FontWeight(fw).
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
		if checked && !disabled {
			ui.Icon(ctx, lucide.Check()).Size(13, 13).TextColor(pal.accent).Shrink(0)
		}
	})
	return el
}

func wdCaptionBtn(ctx *ui.Context, key string, icon *ui.SVG, label string, danger bool) ui.Element {
	btn := ui.ButtonBase(ctx.Key(key)).
		Width(46).
		FillHeight().
		Label(label).
		AlignItems(ui.Center).
		Justify(ui.Center).
		Shrink(0)
	fg := pal.inkSecondary
	if btn.Hovered() {
		if danger {
			btn.Background(ui.RGB(0xE8, 0x11, 0x23))
			fg = pal.white
		} else {
			btn.Background(pal.hover)
			fg = pal.inkPrimary
		}
	}
	btn.Children(func() {
		ui.Icon(ctx, icon).Size(11, 11).TextColor(fg)
	})
	return btn
}

// renderTitleBar renders a clean 34px custom Title & Menu Bar (100% draggable blank
// space, centered window title, crisp Win11 caption controls) with only 2 focused
// desktop menus (工作区 / 文档). All configuration lives in the unified Settings center.
func (c *controller) renderTitleBar(ctx *ui.Context, rev uint64) {
	isMax := c.isMaximized()
	workspaces, mcpRunning := c.ensureHeaderCache(rev)
	anyOpen := c.anyTopMenuOpen()
	titleText := c.windowHeaderTitle(workspaces)

	// 1. 34px Custom Title & Minimal Menu Bar
	bar := ui.Row(ctx).
		Height(34).
		Padding(0, 0, 0, 8).
		AlignItems(ui.Center).
		Background(pal.chrome).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.border).
		Shrink(0)
	barW := bar.Bounds().W

	bar.Children(func() {
		// Left: App Logo + 2 Clean Desktop Menus (工作区 / 文档)
		leftCluster := ui.Row(ctx).Gap(1).AlignItems(ui.Center).Shrink(0)
		leftCluster.Children(func() {
			ui.Box(ctx).
				Width(22).Height(22).Margin(0, 4, 0, 0).
				AlignItems(ui.Center).Justify(ui.Center).
				Shrink(0).DragWindow().
				Children(func() {
					if bmp := getWorkDocsBrandBitmap(); bmp != nil {
						ui.Image(ctx, bmp).Size(18, 18).Fit(ui.Contain)
					} else {
						ui.Icon(ctx, lucide.FolderLock()).Size(15, 15).TextColor(pal.accent)
					}
				})

			// 工作区(W)
			wsMenuBtn := wdMenuBarItem(ctx.Key("wd-m-ws"), "工作区(W)", c.menuWSOpen)
			if anyOpen && !c.menuWSOpen && wsMenuBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuWSOpen)
			}
			wdMenuPopup(ctx, wsMenuBtn, &c.menuWSOpen, 286, func() {
				c.renderWorkspaceMenuItems(ctx, workspaces, &c.menuWSOpen)
			})

			// 文档(D)
			docMenuBtn := wdMenuBarItem(ctx.Key("wd-m-doc"), "文档(D)", c.menuDocOpen)
			if anyOpen && !c.menuDocOpen && docMenuBtn.Hovered() {
				c.openOnlyTopMenu(&c.menuDocOpen)
			}
			wdMenuPopup(ctx, docMenuBtn, &c.menuDocOpen, 272, func() {
				c.renderDocumentMenuItems(ctx)
			})
		})

		leftW := leftCluster.Bounds().W + 8
		const rightW float32 = 46 * 3
		sideMax := max(leftW, rightW)
		centeredMaxW := barW - 2*sideMax - 24
		trueCenter := barW <= 0 || centeredMaxW >= 140

		// Entire remaining space between menu bar and Win11 caption controls is 100% draggable.
		dragSpacer := ui.Row(ctx).
			Grow(1).
			MinWidth(24).
			FillHeight().
			Padding(0, 12).
			AlignItems(ui.Center).
			Justify(ui.Center).
			DragWindow()
		if !trueCenter {
			dragSpacer.Children(func() {
				ui.Text(ctx, titleText).
					FontSize(12).
					FontWeight(500).
					TextColor(pal.inkMuted).
					SingleLine().
					Ellipsis("…")
			})
		}

		// Right: Pure Windows 11 caption controls
		ui.Row(ctx).FillHeight().AlignItems(ui.Stretch).Shrink(0).Children(func() {
			minBtn := wdCaptionBtn(ctx, "wd-win-min", winMinSVG, "最小化", false)
			if minBtn.Clicked() {
				if w := c.currentWindow(); w != nil {
					w.Minimize()
				}
			}

			maxIcon := winMaxSVG
			maxLabel := "最大化"
			if isMax {
				maxIcon = winRestSVG
				maxLabel = "还原"
			}
			maxBtn := wdCaptionBtn(ctx, "wd-win-max", maxIcon, maxLabel, false).MaximizeButton()
			if maxBtn.Clicked() {
				if w := c.currentWindow(); w != nil {
					if w.IsMaximized() {
						w.Unmaximize()
					} else {
						w.Maximize()
					}
				}
			}

			closeBtn := wdCaptionBtn(ctx, "wd-win-close", winCloseSVG, "关闭", true)
			if closeBtn.Clicked() {
				if w := c.currentWindow(); w != nil {
					w.Close()
				}
			}
		})

		// True window-centered title overlay (PassThrough keeps full bar draggable & double-clickable)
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
					TextColor(pal.inkSecondary).
					SingleLine().
					Ellipsis("…").
					PassThrough()
				if barW > 0 && centeredMaxW > 0 {
					t.MaxWidth(centeredMaxW)
				}
			})
		}
	})

	// 2. Clean 38px Workspace Sub-Toolbar (omitted on Settings page — Settings has its own full-height shell)
	if c.page == pageWorkspace {
		c.renderSubToolbar(ctx, workspaces, mcpRunning)
	}
}

func (c *controller) renderSubToolbar(ctx *ui.Context, workspaces []wd.Workspace, mcpRunning bool) {
	ui.Row(ctx).
		Height(38).
		Padding(0, 12).
		Gap(8).
		AlignItems(ui.Center).
		Background(pal.toolbar).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.border).
		Shrink(0).
		Children(func() {
			// Workspace quick switcher
			wsLabel := "挂载工作目录"
			for _, ws := range workspaces {
				if ws.ID == c.activeWorkspaceID {
					wsLabel = ws.Name
					if ws.IsOneDrive {
						wsLabel += " · OneDrive"
					}
					break
				}
			}
			wsBtn := ui.Row(ctx.Key("ws-switch")).
				Height(26).Padding(0, 9).Gap(5).Radius(6).
				Background(pal.canvas).Border(1, pal.borderStrong).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if wsBtn.Hovered() {
				wsBtn.Background(pal.subtle).BorderColor(pal.accentBorder)
			}
			wsBtn.Children(func() {
				if len(workspaces) > 0 {
					ui.Box(ctx).Size(6, 6).Radius(3).Background(pal.accent)
				}
				ui.Text(ctx, wsLabel).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
				ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkMuted)
			})
			wdMenuPopup(ctx, wsBtn, &c.wsMenuOpen, 286, func() {
				c.renderWorkspaceMenuItems(ctx, workspaces, &c.wsMenuOpen)
			})

			if c.activeWorkspaceID != "" {
				refBtn := ui.ButtonBase(ctx.Key("ws-quick-refresh")).
					Size(26, 26).Radius(6).Background(pal.canvas).Border(1, pal.borderStrong).
					AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if refBtn.Hovered() {
					refBtn.Background(pal.subtle).BorderColor(pal.accentBorder)
				}
				refBtn.Children(func() {
					ui.Icon(ctx, lucide.RefreshCw()).Size(13, 13).TextColor(pal.inkSecondary)
				})
				if refBtn.Clicked() && c.deps.Service != nil {
					go func(wsID string) {
						_ = c.deps.Service.IndexWorkspace(wsID)
						c.showToast("已刷新当前工作区文件")
					}(c.activeWorkspaceID)
				}
			}

			ui.Box(ctx).Width(1).Height(16).Background(pal.border).Shrink(0)

			// Full-featured search input
			inp := field.Input(ctx.Key("wd-global-search"), &c.query, field.InputProps{
				Size:        theme.Small,
				Placeholder: "搜索文件名、文档正文、拼音或标签…  (Ctrl+K)",
				Prefix:      lucide.Search(),
			}).Width(360)
			if c.focusSearchNext {
				inp.Focus()
				c.focusSearchNext = false
			}
			if inp.Changed() {
				c.invalidate()
			}
			if strings.TrimSpace(c.query) != "" {
				clr := ui.ButtonBase(ctx.Key("wd-search-clear")).
					Size(22, 22).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if clr.Hovered() {
					clr.Background(pal.hover)
				}
				clr.Children(func() {
					ui.Icon(ctx, lucide.X()).Size(12, 12).TextColor(pal.inkMuted)
				})
				if clr.Clicked() {
					c.query = ""
					c.invalidate()
				}
			}

			ui.Box(ctx).Grow(1).MinWidth(8)

			// Pending WeChat / external share inbox pill
			if pending := c.ensurePendingShares(c.wsCacheRev); len(pending) > 0 {
				inboxBtn := ui.Row(ctx.Key("tb-share-inbox")).
					Height(26).Padding(0, 9).Gap(5).Radius(6).
					Background(pal.amberBg).Border(1, pal.amberBorder).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if inboxBtn.Hovered() {
					inboxBtn.BorderColor(pal.amber)
				}
				inboxBtn.Children(func() {
					ui.Icon(ctx, lucide.Inbox()).Size(13, 13).TextColor(pal.amber)
					ui.Text(ctx, fmt.Sprintf("待归档转发 (%d)", len(pending))).FontSize(12).FontWeight(600).TextColor(pal.amber).SingleLine()
				})
				if inboxBtn.Clicked() {
					c.openShareArchiveModal("")
				}
			}

			// Compact quick-access buttons: Screenshot Redact & Floating Quick Drop
			if c.deps.TriggerScreenshot != nil {
				shotBtn := ui.Row(ctx.Key("tb-safe-shot")).
					Height(26).Padding(0, 9).Gap(5).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if shotBtn.Hovered() {
					shotBtn.Background(pal.accentBg).Border(1, pal.accentBorder)
				}
				shotBtn.Children(func() {
					ui.Icon(ctx, lucide.Scissors()).Size(13, 13).TextColor(pal.accent)
					ui.Text(ctx, "打码截图").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
				})
				if shotBtn.Clicked() {
					c.deps.TriggerScreenshot()
				}
			}
			if c.deps.ToggleQuickDrop != nil {
				qdBtn := ui.Row(ctx.Key("tb-quick-drop")).
					Height(26).Padding(0, 9).Gap(5).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if qdBtn.Hovered() {
					qdBtn.Background(pal.hover)
				}
				qdBtn.Children(func() {
					ui.Icon(ctx, lucide.Inbox()).Size(13, 13).TextColor(pal.inkSecondary)
					ui.Text(ctx, "投递角").FontSize(12).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
				})
				if qdBtn.Clicked() {
					c.deps.ToggleQuickDrop(true)
				}
			}

			// Right view toggle (Outline)
			outlineBtn := ui.Row(ctx.Key("tb-toggle-outline")).
				Height(26).Padding(0, 9).Gap(5).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if c.showOutline {
				outlineBtn.Background(pal.selected).Border(1, pal.accentBorder)
			} else if outlineBtn.Hovered() {
				outlineBtn.Background(pal.hover)
			}
			outlineBtn.Children(func() {
				fg := pal.inkSecondary
				if c.showOutline {
					fg = pal.accentText
				}
				ui.Icon(ctx, lucide.PanelRight()).Size(13, 13).TextColor(fg)
				ui.Text(ctx, "大纲").FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
			})
			if outlineBtn.Clicked() {
				c.showOutline = !c.showOutline
				c.invalidate()
			}

			ui.Box(ctx).Width(1).Height(16).Background(pal.border).Shrink(0)

			// Direct 1-click unified Settings button (with live MCP indicator dot)
			settingsBtn := ui.Row(ctx.Key("tb-open-settings")).
				Height(26).Padding(0, 10).Gap(6).Radius(6).
				Background(pal.canvas).Border(1, pal.borderStrong).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if settingsBtn.Hovered() {
				settingsBtn.Background(pal.accentBg).BorderColor(pal.accentBorder)
			}
			settingsBtn.Children(func() {
				if mcpRunning {
					ui.Box(ctx).Size(6, 6).Radius(3).Background(pal.statusDot).Shrink(0)
				}
				ui.Icon(ctx, lucide.Settings()).Size(13, 13).TextColor(pal.inkSecondary)
				ui.Text(ctx, "设置").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
			})
			if settingsBtn.Clicked() {
				c.openSettings("")
			}
		})
}

func (c *controller) renderWorkspaceMenuItems(ctx *ui.Context, workspaces []wd.Workspace, openFlag *bool) {
	for _, ws := range workspaces {
		ws := ws
		selected := ws.ID == c.activeWorkspaceID
		row := ui.Row(ctx.Key("wsm-opt-"+ws.ID)).
			Height(30).Padding(0, 10).Radius(5).Gap(6).
			AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
		if selected {
			row.Background(pal.selected)
		} else if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			fg := pal.inkPrimary
			fw := 400
			if selected {
				fg = pal.accentText
				fw = 600
			}
			ui.Text(ctx, ws.Name).FontSize(12).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			ui.Text(ctx, fmt.Sprintf("%d", ws.DocCount)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()
			if selected {
				ui.Icon(ctx, lucide.Check()).Size(13, 13).TextColor(pal.accent).Shrink(0)
			}

			if c.unmountConfirmID == ws.ID {
				confirmRm := ui.Row(ctx.Key("wsm-rm-ok-"+ws.ID)).Height(20).Padding(0, 6).Radius(4).Background(pal.crimson).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				confirmRm.Children(func() {
					ui.Text(ctx, "确认解绑").FontSize(10).FontWeight(500).TextColor(pal.white).SingleLine()
				})
				if confirmRm.Clicked() {
					c.unmountConfirmID = ""
					*openFlag = false
					_ = c.deps.Service.RemoveWorkspace(ws.ID)
					if c.activeWorkspaceID == ws.ID {
						c.switchWorkspaceTabs(ws.ID, "")
						c.activeWorkspaceID = ""
						c.persistUIState()
					}
					c.showToast("已解绑工作区（本地文件完好保留）")
				}
			} else {
				rmBtn := ui.ButtonBase(ctx.Key("wsm-rm-"+ws.ID)).Size(20, 20).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if rmBtn.Hovered() {
					rmBtn.Background(pal.crimsonBg)
				}
				rmBtn.Children(func() {
					ui.Icon(ctx, lucide.X()).Size(11, 11).TextColor(pal.inkMuted)
				})
				if rmBtn.Clicked() {
					c.unmountConfirmID = ws.ID
					c.invalidate()
				}
			}
		})
		if row.Clicked() {
			c.switchWorkspaceTabs(c.activeWorkspaceID, ws.ID)
			c.activeWorkspaceID = ws.ID
			c.page = pageWorkspace
			c.unmountConfirmID = ""
			*openFlag = false
			c.persistUIState()
			c.invalidate()
		}
	}

	if len(workspaces) > 0 {
		wdMenuSep(ctx)
	}

	addRow := ui.Row(ctx.Key("wsm-add")).
		Height(27).Padding(0, 10).Radius(4).Gap(6).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
	if addRow.Hovered() {
		addRow.Background(pal.selected)
	}
	addRow.Children(func() {
		ui.Text(ctx, "挂载新的工作文件夹…").FontSize(12).FontWeight(500).TextColor(pal.accentText).SingleLine()
	})
	if addRow.Clicked() {
		*openFlag = false
		c.pickAndMountWorkspace()
	}

	if c.activeWorkspaceID != "" {
		if wdMenuActionRow(ctx, "wsm-rescan", "立即增量刷新索引", "", false, false).Clicked() {
			*openFlag = false
			if c.deps.Service != nil {
				go func(wsID string) {
					_ = c.deps.Service.IndexWorkspace(wsID)
					c.showToast("工作区索引已刷新")
				}(c.activeWorkspaceID)
			}
		}
	}

	wdMenuSep(ctx)
	if c.page == pageSettings {
		if wdMenuActionRow(ctx, "wsm-back", "返回文档台", "Esc", false, false).Clicked() {
			*openFlag = false
			c.page = pageWorkspace
			c.invalidate()
		}
	} else {
		if wdMenuActionRow(ctx, "wsm-settings", "打开设置…", "Ctrl+,", false, false).Clicked() {
			*openFlag = false
			c.openSettings("")
		}
	}
}

func (c *controller) renderDocumentMenuItems(ctx *ui.Context) {
	hasWS := c.activeWorkspaceID != ""
	if wdMenuActionRow(ctx, "dm-new-file", "新建 Markdown 文档…", "", false, !hasWS).Clicked() && hasWS {
		c.menuDocOpen = false
		c.page = pageWorkspace
		c.beginCreateInDir("file", c.activeDirRel)
	}
	if wdMenuActionRow(ctx, "dm-new-dir", "新建子文件夹…", "", false, !hasWS).Clicked() && hasWS {
		c.menuDocOpen = false
		c.page = pageWorkspace
		c.beginCreateInDir("folder", c.activeDirRel)
	}
	hasSel := len(c.selectedDocIDList()) > 0
	if wdMenuActionRow(ctx, "dm-move-doc", "移动所选文档到目录…", "Ctrl+M", false, !hasSel).Clicked() && hasSel {
		c.menuDocOpen = false
		c.page = pageWorkspace
		c.beginMoveDocs(c.selectedDocIDList())
	}
	wdMenuSep(ctx)
	curRedacted := c.isDocRedactedView(c.selectedDocID)
	if wdMenuActionRow(ctx, "dm-redacted", "脱敏视角预览", "Ctrl+Shift+M", curRedacted, c.selectedDocID == "").Clicked() && c.selectedDocID != "" {
		c.menuDocOpen = false
		c.page = pageWorkspace
		c.setDocRedactedView(c.selectedDocID, !curRedacted)
		c.inspectedToken = ""
		c.invalidate()
	}
	var activeDoc wd.Document
	hasActiveLocal := false
	if c.deps.Service != nil && c.selectedDocID != "" {
		if d, ok := c.deps.Service.GetDocument(c.selectedDocID); ok && !d.CloudOnly {
			activeDoc = d
			hasActiveLocal = true
		}
	}
	if wdMenuActionRow(ctx, "dm-ai-scan", "AI 扫描当前文档…", "", false, !hasActiveLocal).Clicked() && hasActiveLocal {
		c.menuDocOpen = false
		c.page = pageWorkspace
		c.openSmartScanForDoc(activeDoc)
	}
	if wdMenuActionRow(ctx, "dm-quick-dict", "新增敏感词…", "Ctrl+Shift+D", false, false).Clicked() {
		c.menuDocOpen = false
		c.openQuickDictPrefilled("")
	}
	if wdMenuActionRow(ctx, "dm-export-redacted", "导出脱敏副本…", "", false, !hasActiveLocal).Clicked() && hasActiveLocal {
		c.menuDocOpen = false
		c.exportRedactedDocumentDialog(activeDoc)
	}
	wdMenuSep(ctx)
	if wdMenuActionRow(ctx, "dm-outline", "显示右侧目录大纲", "", c.showOutline, false).Clicked() {
		c.menuDocOpen = false
		c.showOutline = !c.showOutline
		c.invalidate()
	}
	if wdMenuActionRow(ctx, "dm-fold", "同名版本自动折叠", "", c.foldVersion, false).Clicked() {
		c.menuDocOpen = false
		c.foldVersion = !c.foldVersion
		c.invalidate()
	}
	if wdMenuActionRow(ctx, "dm-collapse-all", "全部收起目录树", "", false, len(c.expandedDirs) == 0).Clicked() && len(c.expandedDirs) > 0 {
		c.menuDocOpen = false
		c.collapseAllDirs()
	}
	wdMenuSep(ctx)
	if wdMenuActionRow(ctx, "dm-close-tab", "关闭当前标签", "Ctrl+W", false, c.selectedDocID == "").Clicked() && c.selectedDocID != "" {
		c.menuDocOpen = false
		c.closeActiveTab()
	}
	if wdMenuActionRow(ctx, "dm-close-all", "关闭全部未固定标签", "", false, c.countClosableAll() == 0).Clicked() && c.countClosableAll() > 0 {
		c.menuDocOpen = false
		c.closeAllTabs()
	}
}
