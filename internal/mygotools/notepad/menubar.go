package notepadui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"fancun/assets"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/notepad"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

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

func (c *controller) renderTitleMenuBar() {
	menuBtn := func(label string, openSig *ui.Signal[bool], build func(m *ui.Menu)) {
		btn := ui.ButtonBase().
			Label(label).
			PopoverMenuButton(build, ui.PopoverMenuButtonOptions{
				Open:      openSig,
				Placement: ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 2},
			}).
			Style(
				s.Height(22),
				s.Padding(0, 8),
				s.Radius(4),
				s.Align(s.Center),
				s.Background(s.Transparent),
				s.TextColor(npText),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(npHoverBg)),
				s.Pressed(s.Background(npActiveBg)),
			)
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(12), s.TextColor(npText), s.NoWrap(true))
		})
	}

	ui.Row().Style(
		s.Height(34),
		s.Padding(0, 0, 0, 8),
		s.Align(s.Center),
		s.Background(npChromeBg),
		s.NoShrink(true),
		s.Position(s.Relative),
	).Children(func() {
		// App icon + Menu cluster (left)
		ui.Row().Style(s.Gap(1), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().
				DragWindow().
				Style(
					s.Width(22),
					s.Height(22),
					s.MarginRight(4),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
				).
				Children(func() {
					if bmp := getNotepadBrandBitmap(); bmp != nil {
						ui.Image(bmp).Style(s.Width(18), s.Height(18))
					} else {
						ui.Icon(winBrandSVG).Style(s.Width(15), s.Height(15), s.TextColor(npLink))
					}
				})

			menuBtn("文件(F)", c.menuFileOpenSig, c.buildFileMenu)
			menuBtn("编辑(E)", c.menuEditOpenSig, c.buildEditMenu)
			menuBtn("搜索(S)", c.menuSearchOpenSig, c.buildSearchMenu)
			menuBtn("编码(N)", c.menuEncOpenSig, c.buildEncodingMenu)
			menuBtn("语言(L)", c.menuLangOpenSig, c.buildLanguageMenu)

			ui.ButtonBase().
				Label("设置(T)").
				OnClick(func() {
					c.refreshShellAssocStatus()
					c.settingsOpenSig.Set(true)
				}).
				Style(
					s.Height(22),
					s.Padding(0, 8),
					s.Radius(4),
					s.Align(s.Center),
					s.Background(s.Transparent),
					s.TextColor(npText),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(npHoverBg)),
				).
				Children(func() {
					ui.Text("设置(T)").Style(s.FontSize(12), s.TextColor(npText), s.NoWrap(true))
				})
		})

		// Draggable window spacer
		ui.Box().
			DragWindow().
			Style(s.Grow(1), s.MinWidth(24), s.Height(s.Fill))

		// Custom Windows 11-style caption controls (right)
		ui.Row().Style(s.Height(s.Fill), s.Align(s.Stretch), s.NoShrink(true)).Children(func() {
			captionControlBtn(winMinSVG, "最小化", false, func() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Minimize()
				}
			})

			maxBtn := ui.ButtonBase().
				Label("最大化").
				MaximizeButton().
				OnClick(func() {
					if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
						if c.maximizedSig.Peek() {
							win.Unmaximize()
							c.maximizedSig.Set(false)
						} else {
							win.Maximize()
							c.maximizedSig.Set(true)
						}
					}
				}).
				Style(
					s.Width(46),
					s.Height(s.Fill),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Background(s.Transparent),
					s.TextColor(npText),
					s.NoShrink(true),
					s.Hover(s.Background(npHoverBg)),
				)
			maxBtn.Children(func() {
				ui.Show(c.maximizedSig, func() {
					ui.Icon(winRestSVG).Style(s.Width(11), s.Height(11))
				}, func() {
					ui.Icon(winMaxSVG).Style(s.Width(11), s.Height(11))
				})
			})

			captionControlBtn(winCloseSVG, "关闭", true, func() {
				if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
					win.Close()
				}
			})
		})

		// True window-centered title overlay (PassThrough preserves DragWindow drag & double-click)
		ui.Row().
			PassThrough(true).
			Style(
				s.Position(s.Absolute),
				s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
				s.Align(s.Center),
				s.Justify(s.Center),
			).
			Children(func() {
				ui.Text(c.windowTitleSig).
					PassThrough(true).
					Style(
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.TextColor(npTextMuted),
						s.NoWrap(true),
						s.Ellipsis("…"),
						s.MaxWidth(420),
					)
			})
	})
}

func captionControlBtn(icon *ui.SVG, label string, danger bool, onClick func()) ui.Element {
	hoverStyle := s.Hover(s.Background(npHoverBg))
	if danger {
		hoverStyle = s.Hover(s.Background(s.RGB(0xE8, 0x11, 0x23)), s.TextColor(s.RGB(0xFF, 0xFF, 0xFF)))
	}
	btn := ui.ButtonBase().
		Label(label).
		OnClick(onClick).
		Style(
			s.Width(46),
			s.Height(s.Fill),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(s.Transparent),
			s.TextColor(npText),
			s.NoShrink(true),
			hoverStyle,
		)
	btn.Children(func() {
		ui.Icon(icon).Style(s.Width(11), s.Height(11))
	})
	return btn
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

func (c *controller) buildFileMenu(m *ui.Menu) {
	tab, hasTab := c.activeTabCopy()
	hasFilePath := hasTab && strings.TrimSpace(tab.FilePath) != ""
	recent := c.recentFilesSig.Peek()
	canReopen := c.canReopenSig.Peek()

	m.Item("新建(N)").Shortcut(ui.Cmd, ui.KeyN).OnClick(c.createNewTab)
	m.Item("打开(O)...").Shortcut(ui.Cmd, ui.KeyO).OnClick(c.openFileDialog)
	m.Item("打开所在文件夹").Disabled(!hasFilePath).OnClick(func() {
		c.showActiveFileInFolder(tab.FilePath)
	})

	m.Separator()

	m.Item("保存(S)").Shortcut(ui.Cmd, ui.KeyS).Disabled(!hasTab).OnClick(c.saveActiveTab)
	m.Item("另存为(A)...").Shortcut(ui.Cmd|ui.Alt, ui.KeyS).Disabled(!hasTab).OnClick(c.saveActiveTabAsDialog)
	m.Item("拷贝另存为...").Disabled(!hasTab).OnClick(c.saveActiveTabCopyDialog)
	m.Item("全部保存(E)").Shortcut(ui.Cmd|ui.Shift, ui.KeyS).Disabled(!hasTab).OnClick(c.saveAllTabs)
	m.Item("重命名...").Disabled(!hasTab).OnClick(func() { c.openRenameModal(tab) })
	m.Item("关闭(C)").Shortcut(ui.Cmd, ui.KeyW).Disabled(!hasTab).OnClick(func() { c.closeTab(tab.ID) })
	m.Item("全部关闭").Shortcut(ui.Cmd|ui.Shift, ui.KeyW).Disabled(!hasTab).OnClick(c.closeAllTabs)

	if len(recent) > 0 {
		m.Separator()
		limit := min(len(recent), 10)
		for i := 0; i < limit; i++ {
			item := recent[i]
			label := fmt.Sprintf("%d: %s", i+1, item.Title)
			m.Item(label).Subtitle(item.Path).OnClick(func() { c.openFilePath(item.Path) })
		}
	}

	m.Separator()

	m.Item("恢复最近关闭的文件").Shortcut(ui.Cmd|ui.Shift, ui.KeyT).Disabled(!canReopen).OnClick(c.reopenLastClosed)
	m.Item("打开全部最近文件").Disabled(len(recent) == 0).OnClick(func() { c.openAllRecentFiles(recent) })
	m.Item("清除历史记录").Disabled(len(recent) == 0).OnClick(func() {
		if c.deps.Notepad != nil {
			c.deps.Notepad.ClearRecentFiles()
			c.refreshFromServiceSync()
			c.toasts.Info(c.currentWindow(), "已清除最近文件历史")
		}
	})

	m.Separator()

	m.Item("退出窗口(X)").OnClick(func() {
		if win := c.currentWindow(); win != nil && !win.IsDestroyed() {
			win.Close()
		}
	})
}

func (c *controller) buildEditMenu(m *ui.Menu) {
	tab, hasTab := c.activeTabCopy()
	normal := hasTab && !tab.Large

	if normal {
		st := c.activeEditorState()
		m.Item("撤销").Shortcut(ui.Cmd, ui.KeyZ).Disabled(st == nil || !st.Buffer.CanUndo()).OnClick(func() {
			if st != nil {
				st.Run(editor.Undo)
			}
		})
		m.Item("重做").Shortcut(ui.Cmd|ui.Shift, ui.KeyZ).Disabled(st == nil || !st.Buffer.CanRedo()).OnClick(func() {
			if st != nil {
				st.Run(editor.Redo)
			}
		})
		m.Separator()
		m.Item("复制全部文本").OnClick(c.copyActiveContent)
		m.Item("自动换行").Checked(tab.WordWrap).OnClick(c.toggleWordWrap)
		m.Item("全部折叠").OnClick(func() {
			if st != nil {
				st.Run(editor.FoldAll)
			}
		})
		m.Item("全部展开").OnClick(func() {
			if st != nil {
				st.Run(editor.UnfoldAll)
			}
		})
		m.Separator()
		m.Item("JSON 无损格式化").OnClick(c.formatActiveJSON)
		m.Item("JSON 压缩").OnClick(c.minifyActiveJSON)
		m.Item("SQL 格式化").OnClick(c.formatActiveSQL)
		m.Item("SQL 压缩").OnClick(c.minifyActiveSQL)
		m.Item("XML 格式化").OnClick(c.formatActiveXML)
		m.Item("XML 压缩").OnClick(c.minifyActiveXML)
		return
	}

	if hasTab && tab.Large {
		m.Item("复制当前行").OnClick(c.copySelectedLargeLine)
		m.Item("编辑当前行").OnClick(func() {
			if doc := c.deps.Notepad.LargeDoc(tab.ID); doc != nil {
				c.beginEditLargeLine(doc, int(c.largeSelLineSig.Peek()))
			}
		})
	}
}

func (c *controller) buildSearchMenu(m *ui.Menu) {
	tab, hasTab := c.activeTabCopy()
	m.Item("查找...").Shortcut(ui.Cmd, ui.KeyF).Disabled(!hasTab).OnClick(c.openFind)
	m.Item("查找并替换...").Shortcut(ui.Cmd, ui.KeyH).Disabled(!hasTab || tab.Large).OnClick(c.openFindReplace)
	m.Item("下一个匹配").Disabled(!hasTab).OnClick(func() {
		if tab.Large {
			c.jumpLargeFindMatch(1)
		} else if st := c.activeEditorState(); st != nil {
			st.Run(editor.FindNext)
		}
	})
	m.Item("上一个匹配").Disabled(!hasTab).OnClick(func() {
		if tab.Large {
			c.jumpLargeFindMatch(-1)
		} else if st := c.activeEditorState(); st != nil {
			st.Run(editor.FindPrevious)
		}
	})
	m.Separator()
	m.Item("跳转到行...").Shortcut(ui.Cmd, ui.KeyG).Disabled(!hasTab).OnClick(c.openGoToLine)
}

func (c *controller) buildEncodingMenu(m *ui.Menu) {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	for _, enc := range notepad.AllEncodings {
		enc := enc
		m.Item("转换为 " + string(enc)).Checked(enc == tab.Encoding).OnClick(func() {
			c.convertActiveEncoding(enc)
		})
	}
	if tab.FilePath != "" {
		m.Separator()
		m.Submenu("以编码重新打开", func(sub *ui.Menu) {
			for _, enc := range notepad.AllEncodings {
				enc := enc
				sub.Item("按 " + string(enc) + " 读取").OnClick(func() {
					c.reloadActiveEncoding(enc)
				})
			}
		})
	}
	m.Separator()
	m.Item("Windows (CR LF)").Checked(tab.EOL == notepad.EOLCRLF).OnClick(func() { c.setActiveEOL(notepad.EOLCRLF) })
	m.Item("Unix (LF)").Checked(tab.EOL == notepad.EOLLF).OnClick(func() { c.setActiveEOL(notepad.EOLLF) })
	m.Item("Mac (CR)").Checked(tab.EOL == notepad.EOLCR).OnClick(func() { c.setActiveEOL(notepad.EOLCR) })
}

func (c *controller) buildLanguageMenu(m *ui.Menu) {
	tab, ok := c.activeTabCopy()
	if !ok {
		return
	}
	for _, lang := range notepad.AllLanguages {
		lang := lang
		m.Item(langMenuLabel(lang)).Checked(lang == tab.Language).OnClick(func() {
			c.setActiveLanguage(lang)
		})
	}
}

func (c *controller) buildRecentMenu(m *ui.Menu) {
	recent := c.recentFilesSig.Peek()
	if len(recent) == 0 {
		m.Item("暂无最近打开记录").Disabled(true)
		return
	}
	limit := min(len(recent), 15)
	for i := 0; i < limit; i++ {
		item := recent[i]
		m.Item(item.Title).Subtitle(item.Path).OnClick(func() {
			c.openFilePath(item.Path)
		})
	}
	m.Separator()
	m.Item("清空最近记录").OnClick(func() {
		if c.deps.Notepad != nil {
			c.deps.Notepad.ClearRecentFiles()
			c.refreshFromServiceSync()
		}
	})
}

func (c *controller) mountSettingsDialog() {
	ui.Dialog(c.settingsOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(520),
			s.Padding(20),
			s.Gap(14),
			s.Radius(10),
			s.Background(npEditorBg),
			s.BorderWidth(1),
			s.BorderColor(npBorder),
			s.Shadow(s.BoxShadow{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.22)}),
		)

		// Header
		ui.Row().Style(s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("记事本设置").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(npText), s.Grow(1))
			npToolBtn(lucide.X(), "", false, func() { c.settingsOpenSig.Set(false) })
		})
		npDividerH()

		// Section 1: Independent Theme Setting
		ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("外观与主题").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npTextMuted))
			ui.Row().Style(
				s.Padding(8, 10), s.Gap(8), s.Radius(6),
				s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text("记事本独立配色").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
					ui.Text("独立于方寸全局主题，默认 GitHub 亮色").Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
				})
				ui.Dynamic(func() {
					cur := c.themeSig.Get()
					for _, opt := range []notepad.Theme{
						notepad.ThemeGitHubLight,
						notepad.ThemeGitHubDark,
						notepad.ThemeFollowApp,
					} {
						opt := opt
						mygoui.Button(opt.Label(), mygoui.ButtonProps{
							Size:    mygoui.SizeSmall,
							Variant: boolBtnVariant(cur == opt),
							OnClick: func() { c.setTheme(opt) },
						})
					}
				})
			})
		})

		npDividerH()

		// Section 2: Windows Shell Integration
		ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("系统打开方式与右键菜单").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npTextMuted))
			ui.Dynamic(func() {
				st := c.assocStatusSig.Get()
				if !st.Supported {
					ui.Text("仅在 Windows 系统上支持注册资源管理器右键菜单与默认打开方式。").Style(s.FontSize(12), s.TextColor(npTextMuted))
					return
				}
				ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Row().Style(
						s.Padding(8, 10), s.Gap(10), s.Radius(6),
						s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
						s.Align(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Text("资源管理器右键菜单").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
							ui.Text("任意文件右键显示「使用 Fancun 记事本打开」").Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
						})
						label := "启用"
						variant := mygoui.BtnPrimary
						if st.ContextMenuRegistered {
							label = "移除"
							variant = mygoui.BtnDefault
						}
						mygoui.Button(label, mygoui.ButtonProps{
							Size:    mygoui.SizeSmall,
							Variant: variant,
							OnClick: c.toggleContextMenuAssoc,
						})
					})

					ui.Row().Style(
						s.Padding(8, 10), s.Gap(10), s.Radius(6),
						s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
						s.Align(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Text("打开方式 / 默认应用注册").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
							ui.Text("注册到 Windows「打开方式」与「默认应用」列表").Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
						})
						label := "注册"
						variant := mygoui.BtnPrimary
						if st.DefaultAppRegistered {
							label = "移除"
							variant = mygoui.BtnDefault
						}
						mygoui.Button(label, mygoui.ButtonProps{
							Size:    mygoui.SizeSmall,
							Variant: variant,
							OnClick: c.toggleDefaultAppAssoc,
						})
					})

					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						mygoui.Button("打开 Windows 默认应用设置", mygoui.ButtonProps{
							Size:    mygoui.SizeSmall,
							Variant: mygoui.BtnDefault,
							OnClick: func() {
								if !st.DefaultAppRegistered {
									_ = notepad.RegisterShellIntegration("", "", false, true)
									c.refreshShellAssocStatus()
								}
								c.openExternalURL("ms-settings:defaultapps")
							},
						})
						ui.Text("可在系统设置中将 .txt/.md/.json/.sql 等设为默认").Style(s.FontSize(11), s.TextColor(npTextMuted), s.NoWrap(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					})
				})
			})
		})

		npDividerH()

		// Section 3: Editor Defaults
		ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text("编辑与显示").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npTextMuted))

			// Font size control
			ui.Row().Style(
				s.Padding(8, 10), s.Gap(8), s.Radius(6),
				s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
					ui.Text("正文字号（支持 Ctrl + 滚轮缩放）").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
					ui.Text(func() string {
						fs := c.fontSizeSig.Get()
						pct := int((fs/notepad.DefaultFontSize)*100 + 0.5)
						return fmt.Sprintf("当前 %.0f px（%d%%）", fs, pct)
					}).Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
				})
				mygoui.Button("A-", mygoui.ButtonProps{Size: mygoui.SizeSmall, Variant: mygoui.BtnDefault, OnClick: func() { c.adjustFontSize(-1) }})
				mygoui.Button("100%", mygoui.ButtonProps{Size: mygoui.SizeSmall, Variant: mygoui.BtnDefault, OnClick: c.resetFontSize})
				mygoui.Button("A+", mygoui.ButtonProps{Size: mygoui.SizeSmall, Variant: mygoui.BtnDefault, OnClick: func() { c.adjustFontSize(1) }})
			})

			// Default word wrap
			ui.Row().Style(
				s.Padding(8, 10), s.Gap(8), s.Radius(6),
				s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
					ui.Text("新建/打开标签默认自动换行").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
					ui.Text("影响之后新建和打开的标签页").Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
				})
				ui.Dynamic(func() {
					on := c.defaultWordWrapSig.Get()
					label := "已关闭"
					variant := mygoui.BtnDefault
					if on {
						label = "已开启"
						variant = mygoui.BtnPrimary
					}
					mygoui.Button(label, mygoui.ButtonProps{
						Size:    mygoui.SizeSmall,
						Variant: variant,
						OnClick: func() {
							next := !c.defaultWordWrapSig.Peek()
							c.defaultWordWrapSig.Set(next)
							if c.deps.Notepad != nil {
								c.deps.Notepad.SetDefaultWordWrap(next)
							}
						},
					})
				})
			})

			// Default EOL
			ui.Row().Style(
				s.Padding(8, 10), s.Gap(8), s.Radius(6),
				s.Background(npToolbarBg), s.BorderWidth(1), s.BorderColor(npBorder),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
					ui.Text("新建标签默认换行符").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(npText), s.NoWrap(true))
					ui.Text(func() string { return c.defaultEOLSig.Get().Label() }).Style(s.FontSize(12), s.TextColor(npTextMuted), s.NoWrap(true))
				})
				ui.Dynamic(func() {
					cur := c.defaultEOLSig.Get()
					mygoui.Button("CR LF", mygoui.ButtonProps{
						Size:    mygoui.SizeSmall,
						Variant: boolBtnVariant(cur == notepad.EOLCRLF),
						OnClick: func() {
							c.defaultEOLSig.Set(notepad.EOLCRLF)
							if c.deps.Notepad != nil {
								c.deps.Notepad.SetDefaultEOL(notepad.EOLCRLF)
							}
						},
					})
					mygoui.Button("LF", mygoui.ButtonProps{
						Size:    mygoui.SizeSmall,
						Variant: boolBtnVariant(cur == notepad.EOLLF),
						OnClick: func() {
							c.defaultEOLSig.Set(notepad.EOLLF)
							if c.deps.Notepad != nil {
								c.deps.Notepad.SetDefaultEOL(notepad.EOLLF)
							}
						},
					})
				})
			})
		})

		ui.Row().Style(s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
			mygoui.Button("完成", mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: mygoui.BtnPrimary,
				OnClick: func() { c.settingsOpenSig.Set(false) },
			})
		})
	})
}

func (c *controller) mountRenameDialog() {
	ui.Dialog(c.renameOpenSig, func(panel ui.Element) {
		panel.Style(
			s.Width(380),
			s.Padding(18),
			s.Gap(12),
			s.Radius(10),
			s.Background(npEditorBg),
			s.BorderWidth(1),
			s.BorderColor(npBorder),
			s.Shadow(s.BoxShadow{Y: 14, Blur: 36, Color: s.RGBA(0, 0, 0, 0.22)}),
		)

		ui.Text("重命名文件").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(npText))
		ui.TextInput(c.renameDraftSig).
			Placeholder("输入新文件名…").
			OnSubmit(c.commitRename).
			Style(s.AlignSelf(s.Stretch), s.Height(30), s.FontSize(13))

		ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
			mygoui.Button("取消", mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: mygoui.BtnDefault,
				OnClick: func() { c.renameOpenSig.Set(false) },
			})
			mygoui.Button("确定", mygoui.ButtonProps{
				Size:    mygoui.SizeSmall,
				Variant: mygoui.BtnPrimary,
				OnClick: c.commitRename,
			})
		})
	})
}

func (c *controller) refreshShellAssocStatus() {
	c.assocStatusSig.Set(notepad.QueryShellIntegration())
}

func (c *controller) toggleContextMenuAssoc() {
	st := c.assocStatusSig.Peek()
	var err error
	if st.ContextMenuRegistered {
		err = notepad.UnregisterShellIntegration(true, false)
	} else {
		err = notepad.RegisterShellIntegration("", "", true, false)
	}
	if err != nil {
		c.toasts.Error(c.currentWindow(), "更新右键菜单失败："+err.Error())
		return
	}
	c.refreshShellAssocStatus()
	if c.assocStatusSig.Peek().ContextMenuRegistered {
		c.toasts.Success(c.currentWindow(), "已添加右键「使用 Fancun 记事本打开」")
	} else {
		c.toasts.Info(c.currentWindow(), "已移除右键菜单入口")
	}
}

func (c *controller) toggleDefaultAppAssoc() {
	st := c.assocStatusSig.Peek()
	var err error
	if st.DefaultAppRegistered {
		err = notepad.UnregisterShellIntegration(false, true)
	} else {
		err = notepad.RegisterShellIntegration("", "", false, true)
	}
	if err != nil {
		c.toasts.Error(c.currentWindow(), "更新默认应用注册失败："+err.Error())
		return
	}
	c.refreshShellAssocStatus()
	if c.assocStatusSig.Peek().DefaultAppRegistered {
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
	// Mark all saved disk-backed buffers clean in editor state.
	for _, tab := range c.deps.Notepad.Snapshot().Tabs {
		if !tab.Dirty && tab.FilePath != "" {
			if te := c.tabEditorFor(tab.ID); te != nil {
				te.markSaved()
			}
		}
	}
	c.refreshFromServiceSync()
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
	tab, ok, err := c.deps.Notepad.ReopenLastClosed()
	if err != nil {
		c.toasts.Error(c.currentWindow(), "恢复文件失败："+err.Error())
		return
	}
	if !ok {
		c.toasts.Info(c.currentWindow(), "没有可恢复的最近关闭文件")
		return
	}
	if tab.FilePath != "" {
		recordOSRecentDocument(tab.FilePath)
	}
	c.refreshFromServiceSync()
}

func (c *controller) openAllRecentFiles(recent []notepad.RecentFile) {
	if c.deps.Notepad == nil || len(recent) == 0 {
		return
	}
	limit := min(len(recent), 10)
	opened := 0
	for i := 0; i < limit; i++ {
		if tab, err := c.deps.Notepad.OpenFile(recent[i].Path); err == nil {
			recordOSRecentDocument(tab.FilePath)
			opened++
		}
	}
	if opened > 0 {
		c.refreshFromServiceSync()
		c.toasts.Success(c.currentWindow(), fmt.Sprintf("已打开 %d 个最近文件", opened))
	} else {
		c.toasts.Warning(c.currentWindow(), "最近文件均无法打开")
	}
}

func (c *controller) openRenameModal(tab notepad.Tab) {
	c.renameTabIDSig.Set(tab.ID)
	c.renameDraftSig.Set(tab.Title)
	c.renameOpenSig.Set(true)
}

func (c *controller) commitRename() {
	if c.deps.Notepad == nil {
		c.renameOpenSig.Set(false)
		return
	}
	tabID := c.renameTabIDSig.Peek()
	draft := c.renameDraftSig.Peek()
	if _, err := c.deps.Notepad.RenameTab(tabID, draft); err != nil {
		c.toasts.Error(c.currentWindow(), "重命名失败："+err.Error())
		return
	}
	c.renameOpenSig.Set(false)
	c.refreshFromServiceSync()
	c.toasts.Success(c.currentWindow(), "已重命名")
}

func (c *controller) setActiveEOL(eol notepad.EOL) {
	tab, ok := c.activeTabCopy()
	if !ok || c.deps.Notepad == nil {
		return
	}
	if updated, ok := c.deps.Notepad.SetEOL(tab.ID, eol); ok {
		if te := c.tabEditorFor(tab.ID); te != nil {
			te.metaDirty = true
		}
		c.replaceTabInCacheUI(updated)
		c.updateWindowTitleAndEdited()
		c.toasts.Info(c.currentWindow(), "换行符已切换为 "+eol.Label())
	}
}

func boolBtnVariant(active bool) mygoui.ButtonVariant {
	if active {
		return mygoui.BtnPrimary
	}
	return mygoui.BtnDefault
}
