package workdocsui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *controller) clearInlineListBars() {
	c.createMode.Set("")
	c.createTargetDir.Set("")
	c.createNameDraft.Set("")
	c.renameDocID.Set("")
	c.renameDraft.Set("")
	c.deleteDocID.Set("")
}

func (c *controller) beginRenameDoc(d wd.Document) {
	c.clearInlineListBars()
	c.renameDocID.Set(d.ID)
	c.renameDraft.Set(d.Name)
}

func (c *controller) beginMoveDoc(d wd.Document) {
	if c.selectedDocIDs.PeekLen() > 1 && c.selectedDocIDs.PeekHas(d.ID) {
		c.beginMoveDocs(c.selectedDocIDList())
		return
	}
	c.beginMoveDocs([]string{d.ID})
}

func (c *controller) beginDeleteDoc(d wd.Document) {
	c.clearInlineListBars()
	c.deleteDocID.Set(d.ID)
}

func (c *controller) beginCreateInDir(mode string, dirRel string) {
	c.clearInlineListBars()
	c.createMode.Set(mode)
	c.createTargetDir.Set(dirRel)
	c.createNameDraft.Set("")
}

func (c *controller) triggerBatchOCR(wsID, dirRel string) {
	if c.deps.Service == nil || c.batchOCRRunning.Peek() {
		return
	}
	c.batchOCRRunning.Set(true)
	c.showToast("正在后台批量 OCR 识别未索引图片…")
	go func() {
		processed, failed := c.deps.Service.BatchOCRDirectory(wsID, dirRel)
		c.post(func() {
			c.batchOCRRunning.Set(false)
			switch {
			case processed == 0 && failed == 0:
				c.showToast("该目录暂无待识别图片")
			case failed > 0:
				c.showToast(fmt.Sprintf("批量 OCR 完成：成功 %d 张，失败 %d 张", processed, failed))
			default:
				c.showToast(fmt.Sprintf("批量 OCR 完成：已索引 %d 张图片", processed))
			}
		})
	}()
}

// attachFolderContextMenu binds a native right-click menu onto a folder row in the directory tree.
func (c *controller) attachFolderContextMenu(el ui.Element, n *wd.FolderNode, hasChildren bool) {
	el.ContextMenu(func(m *ui.Menu) {
		wsID := c.activeWorkspaceID.Peek()
		pinned := false
		if c.deps.Service != nil {
			for _, p := range c.deps.Service.PinnedProjects(wsID) {
				if p.WorkspaceID == wsID && strings.EqualFold(p.RelPath, n.RelPath) {
					pinned = true
					break
				}
			}
		}

		if hasChildren {
			lbl := "展开"
			if c.expandedDirs.PeekHas(n.RelPath) {
				lbl = "收起"
			}
			m.Item(lbl).OnClick(func() {
				c.toggleDirExpanded(n.RelPath)
			})
			m.Separator()
		}
		m.Item("新建文档…").OnClick(func() {
			c.activeDirRel.Set(n.RelPath)
			c.smartView.Set("all")
			c.beginCreateInDir("file", n.RelPath)
		})
		m.Item("新建文件夹…").OnClick(func() {
			c.activeDirRel.Set(n.RelPath)
			c.smartView.Set("all")
			c.beginCreateInDir("folder", n.RelPath)
		})
		m.Item("移动到…").OnClick(func() {
			c.beginMoveFolder(n.RelPath)
		})
		m.Separator()

		pinLbl := "钉选到常用"
		if pinned {
			pinLbl = "取消钉选"
		}
		m.Item(pinLbl).OnClick(func() {
			if added, err := c.deps.Service.TogglePinProject(wsID, n.RelPath, filepath.Base(n.RelPath)); err == nil {
				if added {
					c.showToast("已钉选到常用")
				} else {
					c.showToast("已取消钉选")
				}
			}
		})
		m.Item("批量 OCR").Disabled(c.batchOCRRunning.Peek()).OnClick(func() {
			c.triggerBatchOCR(wsID, n.RelPath)
		})
		if n.Access == wd.AccessDeny {
			m.Item("允许 AI 访问").OnClick(func() {
				_, _ = c.deps.Service.SetDirPolicy(wsID, n.RelPath, wd.AccessReadWrite)
				c.showToast("已允许 AI 访问「" + filepath.Base(n.RelPath) + "」")
			})
		} else {
			m.Item("禁止 AI 访问").OnClick(func() {
				_, _ = c.deps.Service.SetDirPolicy(wsID, n.RelPath, wd.AccessDeny)
				c.showToast("已禁止 AI 访问「" + filepath.Base(n.RelPath) + "」")
			})
		}
		if n.Access == wd.AccessReadOnly {
			m.Item("恢复 AI 读写").OnClick(func() {
				_, _ = c.deps.Service.SetDirPolicy(wsID, n.RelPath, wd.AccessReadWrite)
				c.showToast("已恢复读写（脱敏）")
			})
		} else if n.Access != wd.AccessDeny {
			m.Item("设为 AI 只读").OnClick(func() {
				_, _ = c.deps.Service.SetDirPolicy(wsID, n.RelPath, wd.AccessReadOnly)
				c.showToast("已设为只读（脱敏）")
			})
		}
		m.Separator()
		m.Item("排除目录").OnClick(func() {
			rel := n.RelPath
			if err := c.deps.Service.ExcludeDirectory(wsID, rel); err != nil {
				c.showToast(err.Error())
			} else {
				curDir := c.activeDirRel.Peek()
				if curDir == rel || strings.HasPrefix(curDir, rel+"/") {
					c.activeDirRel.Set("")
				}
				c.showToast("已排除目录「" + filepath.Base(rel) + "」")
			}
		})
		resolveFolderFullPath := func() string {
			if c.deps.Service == nil {
				return ""
			}
			for _, ws := range c.deps.Service.Workspaces() {
				if ws.ID == wsID {
					return filepath.Join(ws.RootPath, filepath.FromSlash(n.RelPath))
				}
			}
			return ""
		}
		m.Item("复制路径").OnClick(func() {
			c.copyText(n.RelPath, "已复制相对路径")
		})
		m.Item("复制全路径").OnClick(func() {
			if target := resolveFolderFullPath(); target != "" {
				c.copyText(target, "已复制完整路径")
			}
		})
		explorerLbl := "在资源管理器打开"
		if runtime.GOOS == "darwin" {
			explorerLbl = "在访达中打开"
		}
		m.Item(explorerLbl).OnClick(func() {
			if target := resolveFolderFullPath(); target != "" {
				if c.deps.OpenWithSystem != nil {
					c.deps.OpenWithSystem(target)
				} else if c.deps.RevealInExplorer != nil {
					_ = c.deps.RevealInExplorer(target)
				}
			}
		})
	})
}

// attachDocContextMenu binds a native right-click menu onto a document card in the middle list.
func (c *controller) attachDocContextMenu(el ui.Element, d wd.Document) {
	el.ContextMenu(func(m *ui.Menu) {
		openLabel := "打开文件"
		switch d.Kind {
		case wd.KindWord:
			openLabel = "用 Word 打开"
		case wd.KindExcel, wd.KindTable:
			openLabel = "用 Excel 打开"
		case wd.KindPPT:
			openLabel = "用 PPT 打开"
		case wd.KindPDF:
			openLabel = "打开 PDF"
		case wd.KindHTML:
			openLabel = "用浏览器打开"
		case wd.KindDiagram:
			openLabel = "用默认应用打开"
		case wd.Kind3D:
			openLabel = "用系统 3D 查看"
		case wd.KindMarkdown, wd.KindText:
			openLabel = "用记事本编辑"
		case wd.KindImage:
			openLabel = "用看图打开"
		case wd.KindMedia:
			openLabel = "用播放器打开"
		}
		if d.CloudOnly {
			m.Item("同步到本地").Disabled(c.hydratingDocID.Peek() != "").OnClick(func() {
				c.selectedDocID.Set(d.ID)
				c.triggerHydrateCloud(d.ID)
			})
		}
		m.Item(openLabel).OnClick(func() {
			c.openDocumentPrimary(d)
		})
		m.Submenu("在 Agent 打开", func(sub *ui.Menu) {
			targets := wd.ListRunningAgentWindows()
			counts := make(map[string]int, len(targets))
			for _, t := range targets {
				counts[t.AppID]++
			}
			for _, t := range targets {
				target := t
				modeHint := "MCP 引用"
				if !target.SupportsMCP {
					modeHint = "脱敏副本"
				}
				label := fmt.Sprintf("%s（%s）", target.Label, modeHint)
				if counts[target.AppID] > 1 && target.Title != "" {
					r := []rune(target.Title)
					shortTitle := target.Title
					if len(r) > 18 {
						shortTitle = string(r[:18]) + "…"
					}
					label = fmt.Sprintf("%s · %s（%s）", target.Label, shortTitle, modeHint)
				}
				sub.Item(label).OnClick(func() {
					docCopy := d
					go func() {
						msg, err := c.deps.Service.SendDocumentToAgent(target, docCopy)
						if err != nil {
							c.showToast(err.Error())
							return
						}
						c.showToast(msg)
					}()
				})
			}
			if len(targets) > 0 {
				sub.Separator()
			}
			sub.Item("复制 MCP 引用（粘贴到任意 Agent）").OnClick(func() {
				msg, err := c.deps.Service.SendDocumentToAgent(wd.AgentWindowTarget{}, d)
				if err != nil {
					c.showToast(err.Error())
				} else {
					c.showToast(msg)
				}
			})
		})
		m.Item("重命名").Disabled(d.CloudOnly).OnClick(func() {
			c.selectedDocID.Set(d.ID)
			c.beginRenameDoc(d)
		})
		m.Item("创建副本").Disabled(d.CloudOnly).OnClick(func() {
			if dup, err := c.deps.Service.DuplicateDocument(d.ID); err != nil {
				c.showToast(err.Error())
			} else {
				c.openDocInTab(dup.ID)
				c.showToast("已创建副本：" + dup.Name)
			}
		})
		moveMenuLabel := "移动到目录…  (Ctrl+M)"
		if c.selectedDocIDs.PeekLen() > 1 && c.selectedDocIDs.PeekHas(d.ID) {
			moveMenuLabel = fmt.Sprintf("移动已选 %d 份文档到目录…", c.selectedDocIDs.PeekLen())
		}
		m.Item(moveMenuLabel).Disabled(d.CloudOnly).OnClick(func() {
			c.selectedDocID.Set(d.ID)
			c.beginMoveDoc(d)
		})
		m.Separator()
		starLbl := "加入星标收藏"
		if d.Starred {
			starLbl = "取消星标收藏"
		}
		m.Item(starLbl).OnClick(func() {
			_, _ = c.deps.Service.ToggleStar(d.ID)
		})
		m.Item("复制脱敏全文").OnClick(func() {
			red := c.deps.Service.RedactText(d.ExtractedText)
			c.copyText(red.RedactedText, fmt.Sprintf("已复制脱敏全文（隐藏 %d 处）", red.HitCount))
		})
		m.Item("导出脱敏副本…").Disabled(d.CloudOnly).OnClick(func() {
			c.exportRedactedDocumentDialog(d)
		})
		m.Item("复制路径").OnClick(func() {
			c.copyText(d.RelPath, "已复制相对路径")
		})
		m.Item("复制全路径").OnClick(func() {
			c.copyText(d.FullPath, "已复制完整路径")
		})
		m.Item("在资源管理器中定位").OnClick(func() {
			if c.deps.RevealInExplorer != nil {
				_ = c.deps.RevealInExplorer(d.FullPath)
			}
		})
		m.Separator()
		m.Item("移入回收站…").Danger().OnClick(func() {
			c.selectedDocID.Set(d.ID)
			c.beginDeleteDoc(d)
		})
	})
}

// renderListInlineActionBars renders non-blocking inline action bars at the top of the
// middle document list (Create, Rename, Safe Recycle-Bin Confirm).
func (c *controller) renderListInlineActionBars() {
	// 1. Create File / Folder Bar
	hasCreate := ui.NewMemo(func() bool { return c.createMode.Get() != "" })
	ui.Show(hasCreate, func() {
		submitCreate := func() {
			isFolder := c.createMode.Peek() == "folder"
			wsID := c.activeWorkspaceID.Peek()
			targetDir := c.createTargetDir.Peek()
			name := c.createNameDraft.Peek()
			if isFolder {
				if rel, err := c.deps.Service.CreateFolder(wsID, targetDir, name); err != nil {
					c.showToast(err.Error())
				} else {
					if targetDir != "" {
						c.expandedDirs.Add(targetDir)
					}
					c.activeDirRel.Set(rel)
					c.clearInlineListBars()
					c.persistUIState()
					c.showToast("已创建文件夹：" + filepath.Base(rel))
				}
			} else {
				if doc, err := c.deps.Service.CreateTextDocument(wsID, targetDir, name, ""); err != nil {
					c.showToast(err.Error())
				} else {
					c.clearInlineListBars()
					c.openDocInTab(doc.ID)
					c.showToast("已创建文档：" + doc.Name)
				}
			}
		}

		ui.Column().Style(
			s.Padding(10, 12), s.Gap(7),
			s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text(func() string {
					if c.createMode.Get() == "folder" {
						return "新建子文件夹"
					}
					return "新建 Markdown / 文本文档"
				}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
				ui.Text(func() string {
					t := c.createTargetDir.Get()
					if t == "" {
						t = "根目录"
					}
					return "位于：" + t
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				chipPill("文档", func() bool { return c.createMode.Get() != "folder" }, func() {
					c.createMode.Set("file")
				})
				chipPill("文件夹", func() bool { return c.createMode.Get() == "folder" }, func() {
					c.createMode.Set("folder")
				})
				ui.TextInput(c.createNameDraft).
					Placeholder(func() string {
						if c.createMode.Get() == "folder" {
							return "输入新文件夹名称（如 03_交付归档）"
						}
						return "输入文件名（默认补全 .md，如 会议纪要.md）"
					}).
					OnSubmit(submitCreate).
					AutoFocus().
					Style(s.Grow(1), s.MinWidth(0), s.Height(26))
				wdButton("创建", true, submitCreate, s.Height(26))
				wdButton("取消", false, func() { c.clearInlineListBars() }, s.Height(26))
			})
		})
	})

	// 2. Inline Rename Bar
	hasRename := ui.NewMemo(func() bool { return c.renameDocID.Get() != "" })
	ui.Show(hasRename, func() {
		submitRename := func() {
			oldID := c.renameDocID.Peek()
			if renamed, err := c.deps.Service.RenameDocument(oldID, c.renameDraft.Peek()); err != nil {
				c.showToast(err.Error())
			} else {
				c.clearInlineListBars()
				c.replaceTabID(oldID, renamed.ID)
				c.showToast("已重命名为：" + renamed.Name)
			}
		}
		ui.Column().Style(
			s.Padding(10, 12), s.Gap(7),
			s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			ui.Text("重命名文档（同步修改磁盘文件名，保留标签与备注）").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.TextInput(c.renameDraft).
					Placeholder("输入新文件名").
					OnSubmit(submitRename).
					AutoFocus().
					Style(s.Grow(1), s.MinWidth(0), s.Height(26))
				wdButton("确认", true, submitRename, s.Height(26))
				wdButton("取消", false, func() { c.clearInlineListBars() }, s.Height(26))
			})
		})
	})

	// 3. Safe Recycle Bin Delete Confirmation Bar
	deleteDocMemo := ui.NewMemoFunc(func() docSelectionState {
		id := c.deleteDocID.Get()
		if id == "" || c.deps.Service == nil {
			return docSelectionState{}
		}
		if doc, ok := c.deps.Service.GetDocument(id); ok {
			return docSelectionState{doc: doc, ok: true}
		}
		return docSelectionState{}
	}, nil)
	hasDelete := ui.NewMemo(func() bool { return deleteDocMemo.Get().ok })
	ui.Show(hasDelete, func() {
		ui.Column().Style(
			s.Padding(10, 12), s.Gap(7),
			s.Background(pal.crimsonBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.crimsonBorder), s.NoShrink(true),
		).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("确认将「%s」移入系统回收站？", deleteDocMemo.Get().doc.Name)
			}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.crimson))
			ui.Text("安全软删除：可在系统回收站中随时恢复，不会永久销毁。").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
			ui.Row().Style(s.Gap(8), s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
				wdButton("取消", false, func() { c.clearInlineListBars() }, s.Height(25))
				ui.ButtonBase().Style(
					s.Height(25), s.Padding(0, 10), s.Radius(5),
					s.Background(pal.crimson), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.Opacity(0.9)),
				).OnClick(func() {
					st := deleteDocMemo.Peek()
					id := st.doc.ID
					name := st.doc.Name
					c.clearInlineListBars()
					if err := c.deps.Service.DeleteDocumentToRecycleBin(id); err != nil {
						c.showToast(err.Error())
					} else {
						c.pinnedTabs.Delete(id)
						c.closeTab(id)
						c.showToast("已移入回收站：" + name)
					}
				}).Children(func() {
					ui.Text("确认移入回收站").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.white), s.NoWrap(true))
				})
			})
		})
	})
}

// renderBreadcrumbs emits clickable folder path segments directly into the parent
// wrapping header row, with drag-and-drop targets on ancestor segments.
func (c *controller) renderBreadcrumbs() {
	ui.Dynamic(func() {
		dirRel := c.activeDirRel.Get()
		if dirRel == "" {
			label := "全部文档"
			switch c.smartView.Get() {
			case "recent":
				label = "最近修改"
			case "starred":
				label = "星标收藏"
			case "versions":
				label = "版本归组"
			}
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.NoShrink(true))
			return
		}

		parts := strings.Split(dirRel, "/")
		rootDropOver := ui.NewSignal(false)
		rootBtn := ui.Row().Style(
			s.Height(22), s.Padding(0, 4), s.Radius(4),
			s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if rootDropOver.Get() {
					return s.Of(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accent))
				}
				return s.Hover(s.Background(pal.subtle))
			}),
		).OnClick(func() {
			c.activeDirRel.Set("")
			c.persistUIState()
		})
		rootBtn.OnDragOver(func(payload workdocDragPayload, over bool) {
			rootDropOver.Set(over && c.canDropPayloadOnDir(payload, ""))
		})
		rootBtn.OnDrop(func(payload workdocDragPayload, _ ui.Point) {
			rootDropOver.Set(false)
			if c.canDropPayloadOnDir(payload, "") {
				c.executeDragDrop(payload, "")
			}
		})
		rootBtn.Children(func() {
			ui.Text("全部").Style(
				s.FontSize(12), s.NoWrap(true),
				s.Dynamic(func() s.Attr {
					if rootDropOver.Get() {
						return s.TextColor(pal.accentText)
					}
					return s.TextColor(pal.inkMuted)
				}),
			)
		})

		start := 0
		if len(parts) > 3 {
			start = len(parts) - 3
			ui.Row().Style(s.Height(22), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text("/…").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
			})
		}
		for i := start; i < len(parts); i++ {
			segPath := strings.Join(parts[:i+1], "/")
			segName := parts[i]
			isLast := i == len(parts)-1
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Text("/").Style(s.FontSize(11), s.TextColor(pal.borderStrong), s.NoWrap(true), s.NoShrink(true))
				segDropOver := ui.NewSignal(false)
				btn := ui.Row().Style(
					s.Height(22), s.Padding(0, 4), s.Radius(4),
					s.Align(s.Center), s.MinWidth(0), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if segDropOver.Get() {
							return s.Of(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accent))
						}
						return s.Hover(s.Background(pal.subtle))
					}),
				)
				if !isLast {
					btn.OnClick(func() {
						c.activeDirRel.Set(segPath)
						c.persistUIState()
					})
					btn.OnDragOver(func(payload workdocDragPayload, over bool) {
						segDropOver.Set(over && c.canDropPayloadOnDir(payload, segPath))
					})
					btn.OnDrop(func(payload workdocDragPayload, _ ui.Point) {
						segDropOver.Set(false)
						if c.canDropPayloadOnDir(payload, segPath) {
							c.executeDragDrop(payload, segPath)
						}
					})
				}
				btn.Children(func() {
					ui.Text(segName).Style(
						s.FontSize(12), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
						s.Dynamic(func() s.Attr {
							if segDropOver.Get() {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
							}
							if isLast {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
							}
							return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
						}),
					)
				})
			})
		}
	})
}

func (c *controller) quickAddSensitiveWord(text string, cat wd.RedactionCategory, openEdit bool) {
	cleaned := strings.TrimSpace(text)
	if c.deps.Service == nil {
		return
	}
	if openEdit {
		if cat == "" {
			cat = wd.CatOrg
		}
		c.openAddDictModal(cleaned, cat)
		return
	}
	if cleaned == "" {
		return
	}
	if cat == "" {
		cat = wd.CatTerm
	}
	entry, err := c.deps.Service.AddRedactionEntry(cleaned, cat, cat != wd.CatSecret)
	if err != nil {
		c.showToast(err.Error())
		return
	}
	c.showToast(fmt.Sprintf("已添加敏感词「%s」→ %s", clipText(cleaned, 16), entry.Token))
}

func (c *controller) openQuickDictPrefilled(prefill string) {
	cleaned := strings.TrimSpace(prefill)
	if cleaned == "" && strings.TrimSpace(c.activeNativeSelection) != "" {
		cleaned = strings.TrimSpace(c.activeNativeSelection)
	}
	if cleaned == "" && c.deps.ReadClipboard != nil {
		clip := strings.TrimSpace(c.deps.ReadClipboard())
		if clip != "" && !strings.Contains(clip, "\n") && len([]rune(clip)) <= 120 {
			cleaned = clip
		}
	}
	c.openAddDictModal(cleaned, c.addDictCat.Peek())
}

func (c *controller) triggerQuickDictFromShortcut() {
	c.mu.Lock()
	now := time.Now()
	if now.Sub(c.lastQuickDictTrigger) < 180*time.Millisecond {
		c.mu.Unlock()
		return
	}
	c.lastQuickDictTrigger = now
	c.mu.Unlock()

	if c.page.Peek() == pageWorkspace && c.webHost != nil && c.webHost.HasActivePage() {
		go func() {
			sel := c.webHost.ReadSelection(180 * time.Millisecond)
			c.post(func() {
				c.openQuickDictPrefilled(sel)
			})
		}()
		return
	}
	c.openQuickDictPrefilled("")
}

func joinSelectedText(parts []ui.SelectedText) string {
	if len(parts) == 0 {
		return ""
	}
	var segs []string
	for _, p := range parts {
		runes := []rune(p.Text)
		start := max(0, min(p.Start, len(runes)))
		end := max(start, min(p.End, len(runes)))
		if end > start {
			segs = append(segs, string(runes[start:end]))
		}
	}
	return strings.TrimSpace(strings.Join(segs, "\n"))
}

// attachSelectableSensitiveMenu attaches native Copy/SelectAll plus direct
// "添加为敏感词" actions onto any Selectable document text container.
func (c *controller) attachSelectableSensitiveMenu(el ui.Element) {
	el.ContextMenu(func(m *ui.Menu) {
		m.EditItems()
		sel := joinSelectedText(el.SelectedTexts())
		c.activeNativeSelection = sel
		m.Separator()
		c.appendSensitiveWordMenuItems(m, sel)
	})
}

func (c *controller) appendSensitiveWordMenuItems(m *ui.Menu, sel string) {
	sel = strings.TrimSpace(sel)
	if sel != "" {
		short := clipText(strings.Join(strings.Fields(sel), " "), 18)
		m.Item("添加为敏感词：「" + short + "」").OnClick(func() {
			c.quickAddSensitiveWord(sel, wd.CatTerm, false)
		})
		m.Submenu("按分类添加为敏感词", func(sub *ui.Menu) {
			cats := []struct {
				cat   wd.RedactionCategory
				label string
			}{
				{wd.CatOrg, "组织 / 客户"},
				{wd.CatPerson, "人名"},
				{wd.CatTerm, "系统 / 项目代号"},
				{wd.CatHost, "内网域名"},
				{wd.CatIP, "内网 IP"},
				{wd.CatSecret, "高危密钥（禁止还原）"},
			}
			for _, item := range cats {
				item := item
				sub.Item(item.label).OnClick(func() {
					c.quickAddSensitiveWord(sel, item.cat, false)
				})
			}
		})
		m.Item("添加到敏感词并自定义编辑…").OnClick(func() {
			c.quickAddSensitiveWord(sel, wd.CatTerm, true)
		})
	} else {
		m.Item("添加敏感词到全局词典…").OnClick(func() {
			c.openQuickDictPrefilled("")
		})
	}
}

// renderEntitiesPopover displays a clean breakdown of all sensitive entities detected
// in the active document (evaluated via memo ONLY while the popover is open!).
func (c *controller) renderEntitiesPopover(anchor ui.Element, docID string) {
	ui.PopoverBase(anchor, c.entitiesPopoverOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(360), s.Padding(10, 12), s.Radius(8),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(15, 23, 42, 0.14)}),
			mygoui.PopupMotion(true),
		)
		panel.Children(func() {
			entitiesMemo := ui.NewMemoFunc(func() []wd.DocumentEntitySummary {
				_ = c.svcRev.Get()
				if c.deps.Service == nil {
					return nil
				}
				return c.deps.Service.InspectDocumentEntities(docID)
			}, nil)

			ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Shield()).Style(s.Width(13), s.Height(13), s.TextColor(pal.amber))
					ui.Text(func() string {
						return fmt.Sprintf("本文档命中的脱敏实体 (%d 项)", len(entitiesMemo.Get()))
					}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
					wdButton("+ 新增敏感词", false, func() {
						c.openAddDictModal("", wd.CatOrg)
					}, s.Height(22), s.Padding(0, 7))
				})

				ui.ScrollView().Style(s.MaxHeight(240), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
						hasEnts := ui.NewMemo(func() bool { return len(entitiesMemo.Get()) > 0 })
						ui.Show(hasEnts, func() {
							ui.For(entitiesMemo, func(ent wd.DocumentEntitySummary) string { return ent.Token + "|" + ent.Plaintext }, func(ent wd.DocumentEntitySummary) {
								isSecret := !ent.Rehydratable || ent.Category == wd.CatSecret
								_, _, dotColor := categoryBadgeStyle(ent.Category)
								tokBg, tokFg := pal.subtle, pal.inkPrimary
								if isSecret {
									tokBg, tokFg = pal.crimsonBg, pal.crimson
								}
								ui.Row().Style(
									s.Padding(5, 7), s.Gap(6), s.Radius(5),
									s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border),
									s.Align(s.Center), s.AlignSelf(s.Stretch),
								).Children(func() {
									ui.Row().Style(
										s.Height(20), s.Padding(0, 5), s.Gap(4), s.Radius(4),
										s.Background(tokBg), s.Align(s.Center), s.NoShrink(true),
									).Children(func() {
										if isSecret {
											ui.Icon(lucide.Lock()).Style(s.Width(9), s.Height(9), s.TextColor(pal.crimson))
										} else {
											ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(dotColor))
										}
										ui.Text(ent.Token).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(tokFg), s.NoWrap(true))
									})
									ui.Text(ent.Plaintext).Style(s.FontSize(12), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
									ui.Text(fmt.Sprintf("×%d", ent.Count)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))
								})
							})
						}, func() {
							ui.Text("未检测到敏感实体").Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.Padding(8))
						})
					})
				})

				ui.Row().Style(
					s.Gap(8), s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.Padding(8, 0, 0, 0),
				).Children(func() {
					ui.Text("所有实体均受全局词典双向保护").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1))
					ui.Row().Style(
						s.Padding(2, 6), s.Radius(4), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.accentBg)),
					).OnClick(func() {
						c.entitiesPopoverOpen.Set(false)
						c.openSettings(settingsTabDict)
					}).Children(func() {
						ui.Text("打开全局词典 →").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4, SwallowOutside: true})
}
