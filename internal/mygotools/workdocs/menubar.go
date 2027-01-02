package workdocsui

import (
	"fmt"
	"runtime"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *controller) closeAllTopMenus() {
	c.menuWSOpen.Set(false)
	c.menuDocOpen.Set(false)
}

func (c *controller) anyTopMenuOpenPeek() bool {
	return c.menuWSOpen.Peek() || c.menuDocOpen.Peek()
}

func (c *controller) openOnlyTopMenu(target *ui.Signal[bool]) {
	c.closeAllTopMenus()
	target.Set(true)
}

func (c *controller) appTitle() string {
	if t := strings.TrimSpace(c.deps.AppTitle); t != "" {
		return t
	}
	return "Fancun 工作文档"
}

func (c *controller) windowHeaderTitle(workspaces []wd.Workspace) string {
	appName := c.appTitle()
	if c.page.Get() == pageSettings {
		return "设置 · " + settingsTabTitle(c.settingsTab.Get()) + " - " + appName
	}
	curWS := c.activeWorkspaceID.Get()
	for _, ws := range workspaces {
		if ws.ID == curWS {
			lbl := ws.Name
			if ws.IsOneDrive {
				lbl += " · OneDrive"
			}
			return lbl + " - " + appName
		}
	}
	return appName
}

func wdMenuBarItem(label string, openSig *ui.Signal[bool], onHoverOpen func()) ui.Element {
	el := ui.Row().Style(
		s.Height(22), s.Padding(0, 8), s.Radius(4),
		s.Align(s.Center), s.NoShrink(true), s.Cursor(s.CursorPointer),
		s.Dynamic(func() s.Attr {
			if openSig.Get() {
				return s.Background(pal.hover)
			}
			return s.Hover(s.Background(pal.hover))
		}),
	).OnClick(func() {
		openSig.Set(!openSig.Peek())
	}).OnHover(func(in bool) {
		if in && onHoverOpen != nil {
			onHoverOpen()
		}
	})
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12), s.TextColor(pal.inkPrimary), s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				if openSig.Get() {
					return s.FontWeight(s.Semibold)
				}
				return s.FontWeight(s.Regular)
			}),
		)
	})
	return el
}

func wdMenuPopup(anchor ui.Element, openSig *ui.Signal[bool], width float32, content func()) {
	ui.PopoverBase(anchor, openSig, func(panel ui.Element) {
		panel.Style(
			s.Width(width),
			s.Padding(5),
			s.Radius(7),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(28, 25, 23, 0.14)}),
			mygoui.PopupMotion(true),
		)
		panel.Children(func() {
			ui.Column().Style(s.Gap(1), s.AlignSelf(s.Stretch)).Children(content)
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 2, SwallowOutside: true})
}

func wdMenuSep() {
	ui.Box().Style(s.Height(1), s.Margin(4, 4), s.AlignSelf(s.Stretch), s.Background(pal.border), s.NoShrink(true))
}

func wdMenuActionRow(label, shortcut string, checked, disabled bool, onClick func()) ui.Element {
	attrs := []s.Attr{
		s.Height(27), s.Padding(0, 10), s.Gap(8), s.Radius(4),
		s.Align(s.Center), s.AlignSelf(s.Stretch),
	}
	if !disabled {
		attrs = append(attrs, s.Cursor(s.CursorPointer))
		if checked {
			attrs = append(attrs, s.Background(pal.selected), s.Hover(s.Background(pal.hover)))
		} else {
			attrs = append(attrs, s.Hover(s.Background(pal.hover)))
		}
	}
	fg := pal.inkPrimary
	fw := s.Regular
	if checked && !disabled {
		fg = pal.accentText
		fw = s.Semibold
	}
	if disabled {
		fg = pal.inkMuted
	}
	el := ui.Row().Style(attrs...)
	if !disabled && onClick != nil {
		el.OnClick(onClick)
	}
	el.Children(func() {
		ui.Text(label).Style(
			s.FontSize(12), s.FontWeight(fw), s.TextColor(fg),
			s.NoWrap(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
		)
		if shortcut != "" {
			ui.Text(shortcut).Style(
				s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted),
				s.NoWrap(true), s.NoShrink(true),
			)
		}
		if checked && !disabled {
			ui.Icon(lucide.Check()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent), s.NoShrink(true))
		}
	})
	return el
}

func wdCaptionBtn(icon func() *ui.SVG, label func() string, danger bool, onClick func()) ui.Element {
	var hoverStyle s.Attr
	if danger {
		hoverStyle = s.Hover(s.Background(s.RGB(0xE8, 0x11, 0x23)), s.TextColor(pal.white))
	} else {
		hoverStyle = s.Hover(s.Background(pal.hover), s.TextColor(pal.inkPrimary))
	}
	btn := ui.ButtonBase().Label(label).Style(
		s.Width(46), s.Height(s.Fill),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.TextColor(pal.inkSecondary),
		hoverStyle,
	)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		ui.Icon(icon).Style(s.Width(11), s.Height(11))
	})
	return btn
}

// renderTitleBar renders a cross-platform Title & Menu Bar respecting native macOS
// traffic lights (via ctx.TitleBar()) while keeping crisp Win11 caption controls on
// frameless Windows windows, plus the workspace sub-toolbar.
func (c *controller) renderTitleBar() {
	ctx := ui.Current()
	tbSig := ctx.TitleBar()

	workspacesMemo := ui.NewMemoFunc(func() []wd.Workspace {
		_ = c.svcRev.Get()
		if c.deps.Service == nil {
			return nil
		}
		return c.deps.Service.Workspaces()
	}, nil)

	titleMemo := ui.NewMemo(func() string {
		return c.windowHeaderTitle(workspacesMemo.Get())
	})

	// 1. Custom Title & Minimal Menu Bar (cross-platform aware via ctx.TitleBar())
	ui.Row().Style(
		s.Align(s.Center),
		s.Background(pal.chrome),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(pal.border),
		s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			b := tbSig.Get()
			h := b.Height
			if h < 34 {
				h = 34
			}
			padLeft := float32(8)
			if b.Left > 0 {
				padLeft = b.Left + 8
			}
			padRight := float32(0)
			if b.Right > 0 {
				padRight = b.Right
			}
			return s.Of(s.Height(h), s.Padding(0, padRight, 0, padLeft))
		}),
	).Children(func() {
		// Left: App Logo + 2 Clean Desktop Menus (工作区 / 文档)
		ui.Row().Style(s.Gap(1), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().DragWindow().Style(
				s.Width(22), s.Height(22), s.Margin(0, 4, 0, 0),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				if bmp := getWorkDocsBrandBitmap(); bmp != nil {
					ui.Image(bmp).Fit(ui.Contain).Style(s.Width(18), s.Height(18))
				} else {
					ui.Icon(lucide.FolderLock()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
				}
			})

			wsMenuBtn := wdMenuBarItem("工作区(W)", c.menuWSOpen, func() {
				if c.anyTopMenuOpenPeek() && !c.menuWSOpen.Peek() {
					c.openOnlyTopMenu(c.menuWSOpen)
				}
			})
			wdMenuPopup(wsMenuBtn, c.menuWSOpen, 286, func() {
				c.renderWorkspaceMenuItems(workspacesMemo, c.menuWSOpen)
			})

			docMenuBtn := wdMenuBarItem("文档(D)", c.menuDocOpen, func() {
				if c.anyTopMenuOpenPeek() && !c.menuDocOpen.Peek() {
					c.openOnlyTopMenu(c.menuDocOpen)
				}
			})
			wdMenuPopup(docMenuBtn, c.menuDocOpen, 272, func() {
				c.renderDocumentMenuItems()
			})
		})

		// Draggable center area with centered window title
		ui.Row().DragWindow().Style(
			s.Grow(1), s.MinWidth(24), s.Height(s.Fill),
			s.Padding(0, 12), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Text(titleMemo).PassThrough(true).Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary),
				s.NoWrap(true), s.Ellipsis("…"),
			)
		})

		// Right: Frameless Windows 11 caption controls (ONLY when on Windows without native caption buttons)
		showWinCaption := ui.NewMemo(func() bool {
			if runtime.GOOS != "windows" {
				return false
			}
			b := tbSig.Get()
			return b.Left == 0 && b.Right == 0
		})
		ui.Show(showWinCaption, func() {
			ui.Row().Style(s.Height(s.Fill), s.Align(s.Stretch), s.NoShrink(true)).Children(func() {
				wdCaptionBtn(func() *ui.SVG { return winMinSVG }, func() string { return "最小化" }, false, func() {
					if w := c.currentWindow(); w != nil {
						w.Minimize()
					}
				})
				wdCaptionBtn(func() *ui.SVG {
					if c.windowMaximized.Get() {
						return winRestSVG
					}
					return winMaxSVG
				}, func() string {
					if c.windowMaximized.Get() {
						return "还原"
					}
					return "最大化"
				}, false, func() {
					if w := c.currentWindow(); w != nil {
						if w.IsMaximized() {
							w.Unmaximize()
						} else {
							w.Maximize()
						}
						c.windowMaximized.Set(w.IsMaximized())
					}
				}).MaximizeButton()
				wdCaptionBtn(func() *ui.SVG { return winCloseSVG }, func() string { return "关闭" }, true, func() {
					if w := c.currentWindow(); w != nil {
						w.Close()
					}
				})
			})
		})
	})

	// 2. Clean 38px Workspace Sub-Toolbar (omitted on Settings page)
	inWorkspace := ui.NewMemo(func() bool { return c.page.Get() == pageWorkspace })
	ui.Show(inWorkspace, func() {
		c.renderSubToolbar(workspacesMemo)
	})
}

func (c *controller) renderSubToolbar(workspacesMemo *ui.Memo[[]wd.Workspace]) {
	pendingSharesMemo := ui.NewMemoFunc(func() []wd.ShareInboxItem {
		_ = c.svcRev.Get()
		if c.deps.Service == nil {
			return nil
		}
		return c.deps.Service.PendingShareItems()
	}, nil)

	wsLabelMemo := ui.NewMemo(func() string {
		wsList := workspacesMemo.Get()
		curID := c.activeWorkspaceID.Get()
		for _, ws := range wsList {
			if ws.ID == curID {
				lbl := ws.Name
				if ws.IsOneDrive {
					lbl += " · OneDrive"
				}
				return lbl
			}
		}
		return "挂载工作目录"
	})

	ui.Row().Style(
		s.Height(38), s.Padding(0, 12), s.Gap(8),
		s.Align(s.Center), s.Background(pal.toolbar),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
	).Children(func() {
		// Workspace quick switcher
		wsBtn := ui.Row().Style(
			s.Height(26), s.Padding(0, 9), s.Gap(5), s.Radius(6),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.subtle), s.BorderColor(pal.accentBorder)),
		).OnClick(func() {
			c.wsMenuOpen.Set(!c.wsMenuOpen.Peek())
		})
		wsBtn.Children(func() {
			hasWS := ui.NewMemo(func() bool { return len(workspacesMemo.Get()) > 0 })
			ui.Show(hasWS, func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(pal.accent), s.NoShrink(true))
			})
			ui.Text(wsLabelMemo).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
			ui.Icon(lucide.ChevronDown()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkMuted))
		})
		wdMenuPopup(wsBtn, c.wsMenuOpen, 286, func() {
			c.renderWorkspaceMenuItems(workspacesMemo, c.wsMenuOpen)
		})

		hasActiveWS := ui.NewMemo(func() bool { return c.activeWorkspaceID.Get() != "" })
		ui.Show(hasActiveWS, func() {
			ui.ButtonBase().Tooltip("刷新当前工作区索引").Style(
				s.Width(26), s.Height(26), s.Radius(6),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.subtle), s.BorderColor(pal.accentBorder)),
			).OnClick(func() {
				wsID := c.activeWorkspaceID.Peek()
				if wsID != "" && c.deps.Service != nil {
					go func() {
						_ = c.deps.Service.IndexWorkspace(wsID)
						c.showToast("已刷新当前工作区文件")
					}()
				}
			}).Children(func() {
				ui.Icon(lucide.RefreshCw()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkSecondary))
			})
		})

		ui.Box().Style(s.Width(1), s.Height(16), s.Background(pal.border), s.NoShrink(true))

		// Native SearchField with built-in magnifying glass and clear button
		ui.SearchField(c.query).
			Placeholder("搜索文件名、文档正文、拼音或标签… (Ctrl+F)").
			Ref(&c.searchFieldEl).
			Style(s.Width(340), s.Height(26))

		// Quick Command Palette trigger chip
		cmdShortcutHint := "Ctrl+K"
		if runtime.GOOS == "darwin" {
			cmdShortcutHint = "⌘K"
		}
		ui.Row().Tooltip("打开快速命令面板（切工作区、搜文档、跳设置）").Style(
			s.Height(24), s.Padding(0, 7), s.Gap(4), s.Radius(5),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.subtle), s.BorderColor(pal.accentBorder)),
		).OnClick(func() {
			c.cmdPalette.Open.Set(true)
		}).Children(func() {
			ui.Text("命令").Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
			mygoui.KbdChip(cmdShortcutHint, false)
		})

		ui.Box().Style(s.Grow(1), s.MinWidth(8))

		// Pending WeChat / external share inbox pill
		hasPendingShares := ui.NewMemo(func() bool { return len(pendingSharesMemo.Get()) > 0 })
		ui.Show(hasPendingShares, func() {
			ui.Row().Style(
				s.Height(26), s.Padding(0, 9), s.Gap(5), s.Radius(6),
				s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
				s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.BorderColor(pal.amber)),
			).OnClick(func() {
				c.openShareArchiveModal("")
			}).Children(func() {
				ui.Icon(lucide.Inbox()).Style(s.Width(13), s.Height(13), s.TextColor(pal.amber))
				ui.Text(func() string {
					return fmt.Sprintf("待归档转发 (%d)", len(pendingSharesMemo.Get()))
				}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.amber), s.NoWrap(true))
			})
		})

		// Screenshot Redact & Floating Quick Drop buttons
		if c.deps.TriggerScreenshot != nil {
			ui.Row().Tooltip("框选屏幕截图并自动识别遮盖敏感信息").Style(
				s.Height(26), s.Padding(0, 9), s.Gap(5), s.Radius(6),
				s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder)),
			).OnClick(func() {
				c.deps.TriggerScreenshot()
			}).Children(func() {
				ui.Icon(lucide.Scissors()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent))
				ui.Text("打码截图").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
			})
		}
		if c.deps.ToggleQuickDrop != nil {
			ui.Row().Tooltip("唤出桌面右下角悬浮投递角").Style(
				s.Height(26), s.Padding(0, 9), s.Gap(5), s.Radius(6),
				s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(func() {
				c.deps.ToggleQuickDrop(true)
			}).Children(func() {
				ui.Icon(lucide.Inbox()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkSecondary))
				ui.Text("投递角").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.NoWrap(true))
			})
		}

		// Right view toggle (Outline)
		ui.Row().Tooltip("显示或隐藏右侧文档大纲").Style(
			s.Height(26), s.Padding(0, 9), s.Gap(5), s.Radius(6),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if c.showOutline.Get() {
					return s.Of(s.Background(pal.selected), s.BorderWidth(1), s.BorderColor(pal.accentBorder))
				}
				return s.Hover(s.Background(pal.hover))
			}),
		).OnClick(func() {
			c.showOutline.Set(!c.showOutline.Peek())
		}).Children(func() {
			ui.Icon(lucide.PanelRight()).Style(
				s.Width(13), s.Height(13),
				s.Dynamic(func() s.Attr {
					if c.showOutline.Get() {
						return s.TextColor(pal.accentText)
					}
					return s.TextColor(pal.inkSecondary)
				}),
			)
			ui.Text("大纲").Style(
				s.FontSize(12), s.FontWeight(s.Medium), s.NoWrap(true),
				s.Dynamic(func() s.Attr {
					if c.showOutline.Get() {
						return s.TextColor(pal.accentText)
					}
					return s.TextColor(pal.inkSecondary)
				}),
			)
		})

		ui.Box().Style(s.Width(1), s.Height(16), s.Background(pal.border), s.NoShrink(true))

		// Direct 1-click unified Settings button with reactive PulseDot
		ui.Row().Tooltip("打开安全工作台与脱敏设置 (Ctrl+,)").Style(
			s.Height(26), s.Padding(0, 10), s.Gap(5), s.Radius(6),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.accentBg), s.BorderColor(pal.accentBorder)),
		).OnClick(func() {
			c.openSettings("")
		}).Children(func() {
			ui.Show(c.mcpRunningSig, func() {
				mygoui.PulseDot(pal.statusDot, c.mcpRunningSig)
			})
			ui.Icon(lucide.Settings()).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkSecondary))
			ui.Text("设置").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
		})
	})
}

func (c *controller) renderWorkspaceMenuItems(workspacesMemo *ui.Memo[[]wd.Workspace], openSig *ui.Signal[bool]) {
	ui.Dynamic(func() {
		workspaces := workspacesMemo.Get()
		curWS := c.activeWorkspaceID.Get()
		confirmID := c.unmountConfirmID.Get()
		inSettings := c.page.Get() == pageSettings

		for _, ws := range workspaces {
			ws := ws
			selected := ws.ID == curWS
			rowAttrs := []s.Attr{
				s.Height(30), s.Padding(0, 10), s.Radius(5), s.Gap(6),
				s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
			}
			if selected {
				rowAttrs = append(rowAttrs, s.Background(pal.selected))
			} else {
				rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.hover)))
			}
			ui.Row().Style(rowAttrs...).OnClick(func() {
				c.switchWorkspaceTabs(c.activeWorkspaceID.Peek(), ws.ID)
				c.activeWorkspaceID.Set(ws.ID)
				c.page.Set(pageWorkspace)
				c.unmountConfirmID.Set("")
				openSig.Set(false)
				c.persistUIState()
			}).Children(func() {
				fg := pal.inkPrimary
				fw := s.Regular
				if selected {
					fg = pal.accentText
					fw = s.Semibold
				}
				ui.Text(ws.Name).Style(s.FontSize(12), s.FontWeight(fw), s.TextColor(fg), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
				ui.Text(fmt.Sprintf("%d", ws.DocCount)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
				if selected {
					ui.Icon(lucide.Check()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent), s.NoShrink(true))
				}
				if confirmID == ws.ID {
					ui.Row().Style(
						s.Height(20), s.Padding(0, 6), s.Radius(4),
						s.Background(pal.crimson), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					).OnClick(func() {
						c.unmountConfirmID.Set("")
						openSig.Set(false)
						_ = c.deps.Service.RemoveWorkspace(ws.ID)
						if c.activeWorkspaceID.Peek() == ws.ID {
							c.switchWorkspaceTabs(ws.ID, "")
							c.activeWorkspaceID.Set("")
							c.persistUIState()
						}
						c.showToast("已解绑工作区（本地文件完好保留）")
					}).Children(func() {
						ui.Text("确认解绑").Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.white), s.NoWrap(true))
					})
				} else {
					ui.ButtonBase().Style(
						s.Width(20), s.Height(20), s.Radius(4),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Hover(s.Background(pal.crimsonBg)),
					).OnClick(func() {
						c.unmountConfirmID.Set(ws.ID)
					}).Children(func() {
						ui.Icon(lucide.X()).Style(s.Width(11), s.Height(11), s.TextColor(pal.inkMuted))
					})
				}
			})
		}

		if len(workspaces) > 0 {
			wdMenuSep()
		}

		ui.Row().Style(
			s.Height(27), s.Padding(0, 10), s.Radius(4), s.Gap(6),
			s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.selected)),
		).OnClick(func() {
			openSig.Set(false)
			c.pickAndMountWorkspace()
		}).Children(func() {
			ui.Text("挂载新的工作文件夹…").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
		})

		if curWS != "" {
			wdMenuActionRow("立即增量刷新索引", "", false, false, func() {
				openSig.Set(false)
				if c.deps.Service != nil {
					go func(wsID string) {
						_ = c.deps.Service.IndexWorkspace(wsID)
						c.showToast("工作区索引已刷新")
					}(curWS)
				}
			})
		}

		wdMenuSep()
		if inSettings {
			wdMenuActionRow("返回文档台", "Esc", false, false, func() {
				openSig.Set(false)
				c.page.Set(pageWorkspace)
			})
		} else {
			wdMenuActionRow("打开设置…", "Ctrl+,", false, false, func() {
				openSig.Set(false)
				c.openSettings("")
			})
		}
	})
}

func (c *controller) renderDocumentMenuItems() {
	ui.Dynamic(func() {
		hasWS := c.activeWorkspaceID.Get() != ""
		selID := c.selectedDocID.Get()
		_ = c.svcRev.Get()
		hasSel := len(c.selectedDocIDList()) > 0
		curRedacted := c.redactedViewDocs.Has(selID)

		var activeDoc wd.Document
		hasActiveLocal := false
		if c.deps.Service != nil && selID != "" {
			if d, ok := c.deps.Service.GetDocument(selID); ok && !d.CloudOnly {
				activeDoc = d
				hasActiveLocal = true
			}
		}

		wdMenuActionRow("新建 Markdown 文档…", "", false, !hasWS, func() {
			c.menuDocOpen.Set(false)
			c.page.Set(pageWorkspace)
			c.beginCreateInDir("file", c.activeDirRel.Peek())
		})
		wdMenuActionRow("新建子文件夹…", "", false, !hasWS, func() {
			c.menuDocOpen.Set(false)
			c.page.Set(pageWorkspace)
			c.beginCreateInDir("folder", c.activeDirRel.Peek())
		})
		wdMenuActionRow("移动所选文档到目录…", "Ctrl+M", false, !hasSel, func() {
			c.menuDocOpen.Set(false)
			c.page.Set(pageWorkspace)
			c.beginMoveDocs(c.selectedDocIDList())
		})
		wdMenuSep()
		wdMenuActionRow("脱敏视角预览", "Ctrl+Shift+M", curRedacted, selID == "", func() {
			c.menuDocOpen.Set(false)
			c.page.Set(pageWorkspace)
			c.setDocRedactedView(selID, !curRedacted)
			c.inspectedToken.Set("")
		})
		wdMenuActionRow("AI 扫描当前文档…", "", false, !hasActiveLocal, func() {
			c.menuDocOpen.Set(false)
			c.page.Set(pageWorkspace)
			c.openSmartScanForDoc(activeDoc)
		})
		wdMenuActionRow("新增敏感词…", "Ctrl+Shift+D", false, false, func() {
			c.menuDocOpen.Set(false)
			c.openQuickDictPrefilled("")
		})
		wdMenuActionRow("导出脱敏副本…", "", false, !hasActiveLocal, func() {
			c.menuDocOpen.Set(false)
			c.exportRedactedDocumentDialog(activeDoc)
		})
		wdMenuSep()
		wdMenuActionRow("显示右侧目录大纲", "", c.showOutline.Get(), false, func() {
			c.menuDocOpen.Set(false)
			c.showOutline.Set(!c.showOutline.Peek())
		})
		wdMenuActionRow("同名版本自动折叠", "", c.foldVersion.Get(), false, func() {
			c.menuDocOpen.Set(false)
			c.foldVersion.Set(!c.foldVersion.Peek())
		})
		wdMenuActionRow("全部收起目录树", "", false, c.expandedDirs.Len() == 0, func() {
			c.menuDocOpen.Set(false)
			c.collapseAllDirs()
		})
		wdMenuSep()
		wdMenuActionRow("关闭当前标签", "Ctrl+W", false, selID == "", func() {
			c.menuDocOpen.Set(false)
			c.closeActiveTab()
		})
		wdMenuActionRow("关闭全部未固定标签", "", false, c.countClosableAll() == 0, func() {
			c.menuDocOpen.Set(false)
			c.closeAllTabs()
		})
	})
}
