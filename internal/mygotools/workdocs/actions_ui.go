package workdocsui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

func (c *controller) isPreviewOccluded() bool {
	return c.wsMenuOpen || c.anyTopMenuOpen() || c.overflowOpen || c.addDictOpen || c.entitiesPopoverOpen || c.tabMenuOpen || c.moveModalOpen || c.shareModalOpen || c.modelScanModalOpen || c.sniffModalOpen
}

func (c *controller) clearInlineListBars() {
	c.createMode = ""
	c.createTargetDir = ""
	c.createNameDraft = ""
	c.renameDocID = ""
	c.renameDraft = ""
	c.moveDocID = ""
	c.moveSearch = ""
	c.deleteDocID = ""
}

func (c *controller) beginRenameDoc(d wd.Document) {
	c.clearInlineListBars()
	c.renameDocID = d.ID
	c.renameDraft = d.Name
	c.invalidate()
}

func (c *controller) beginMoveDoc(d wd.Document) {
	if len(c.selectedDocIDs) > 1 && c.selectedDocIDs[d.ID] {
		c.beginMoveDocs(c.selectedDocIDList())
		return
	}
	c.beginMoveDocs([]string{d.ID})
}

func (c *controller) beginDeleteDoc(d wd.Document) {
	c.clearInlineListBars()
	c.deleteDocID = d.ID
	c.invalidate()
}

func (c *controller) beginCreateInDir(mode string, dirRel string) {
	c.clearInlineListBars()
	c.createMode = mode
	c.createTargetDir = dirRel
	c.createNameDraft = ""
	c.invalidate()
}

func (c *controller) triggerBatchOCR(wsID, dirRel string) {
	if c.deps.Service == nil || c.batchOCRRunning {
		return
	}
	c.batchOCRRunning = true
	c.showToast("正在后台批量 OCR 识别未索引图片…")
	go func() {
		processed, failed := c.deps.Service.BatchOCRDirectory(wsID, dirRel)
		c.batchOCRRunning = false
		switch {
		case processed == 0 && failed == 0:
			c.showToast("该目录暂无待识别图片")
		case failed > 0:
			c.showToast(fmt.Sprintf("批量 OCR 完成：成功 %d 张，失败 %d 张", processed, failed))
		default:
			c.showToast(fmt.Sprintf("批量 OCR 完成：已索引 %d 张图片", processed))
		}
	}()
}

// attachFolderContextMenu binds a native right-click menu onto a folder row in the directory tree.
func (c *controller) attachFolderContextMenu(el ui.Element, item flatTreeRow) {
	n := item.node
	pinned := false
	for _, p := range c.cachedPins {
		if p.WorkspaceID == c.activeWorkspaceID && strings.EqualFold(p.RelPath, n.RelPath) {
			pinned = true
			break
		}
	}
	el.ContextMenu(func(m *ui.Menu) {
		if item.hasChildren {
			lbl := "展开"
			if item.expanded {
				lbl = "收起"
			}
			if m.Item(lbl).Chosen() {
				c.toggleDirExpanded(n.RelPath)
			}
			m.Separator()
		}
		if m.Item("新建文档…").Chosen() {
			c.activeDirRel = n.RelPath
			c.smartView = "all"
			c.beginCreateInDir("file", n.RelPath)
		}
		if m.Item("新建文件夹…").Chosen() {
			c.activeDirRel = n.RelPath
			c.smartView = "all"
			c.beginCreateInDir("folder", n.RelPath)
		}
		if m.Item("移动到…").Chosen() {
			c.beginMoveFolder(n.RelPath)
		}
		m.Separator()
		pinLbl := "钉选到常用"
		if pinned {
			pinLbl = "取消钉选"
		}
		if m.Item(pinLbl).Chosen() {
			if added, err := c.deps.Service.TogglePinProject(c.activeWorkspaceID, n.RelPath, filepath.Base(n.RelPath)); err == nil {
				if added {
					c.showToast("已钉选到常用")
				} else {
					c.showToast("已取消钉选")
				}
			}
		}
		if m.Item("批量 OCR").Disabled(c.batchOCRRunning).Chosen() {
			c.triggerBatchOCR(c.activeWorkspaceID, n.RelPath)
		}
		if n.Access == wd.AccessDeny {
			if m.Item("允许 AI 访问").Chosen() {
				_, _ = c.deps.Service.SetDirPolicy(c.activeWorkspaceID, n.RelPath, wd.AccessReadWrite)
				c.showToast("已允许 AI 访问「" + filepath.Base(n.RelPath) + "」")
			}
		} else {
			if m.Item("禁止 AI 访问").Chosen() {
				_, _ = c.deps.Service.SetDirPolicy(c.activeWorkspaceID, n.RelPath, wd.AccessDeny)
				c.showToast("已禁止 AI 访问「" + filepath.Base(n.RelPath) + "」")
			}
		}
		if n.Access == wd.AccessReadOnly {
			if m.Item("恢复 AI 读写").Chosen() {
				_, _ = c.deps.Service.SetDirPolicy(c.activeWorkspaceID, n.RelPath, wd.AccessReadWrite)
				c.showToast("已恢复读写（脱敏）")
			}
		} else if n.Access != wd.AccessDeny {
			if m.Item("设为 AI 只读").Chosen() {
				_, _ = c.deps.Service.SetDirPolicy(c.activeWorkspaceID, n.RelPath, wd.AccessReadOnly)
				c.showToast("已设为只读（脱敏）")
			}
		}
		m.Separator()
		if m.Item("排除目录").Chosen() {
			rel := n.RelPath
			if err := c.deps.Service.ExcludeDirectory(c.activeWorkspaceID, rel); err != nil {
				c.showToast(err.Error())
			} else {
				if c.activeDirRel == rel || strings.HasPrefix(c.activeDirRel, rel+"/") {
					c.activeDirRel = ""
				}
				c.showToast("已排除目录「" + filepath.Base(rel) + "」")
			}
		}
		if m.Item("打开文件夹").Chosen() {
			if c.deps.RevealInExplorer != nil {
				for _, ws := range c.cachedWorkspaces {
					if ws.ID == c.activeWorkspaceID {
						target := filepath.Join(ws.RootPath, filepath.FromSlash(n.RelPath))
						_ = c.deps.RevealInExplorer(target)
						break
					}
				}
			}
		}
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
			if m.Item("同步到本地").Disabled(c.hydratingDocID != "").Chosen() {
				c.selectedDocID = d.ID
				c.triggerHydrateCloud(d.ID)
			}
		}
		if m.Item(openLabel).Chosen() {
			c.openDocumentPrimary(d)
		}
		if m.Item("重命名").Disabled(d.CloudOnly).Chosen() {
			c.selectedDocID = d.ID
			c.beginRenameDoc(d)
		}
		if m.Item("创建副本").Disabled(d.CloudOnly).Chosen() {
			if dup, err := c.deps.Service.DuplicateDocument(d.ID); err != nil {
				c.showToast(err.Error())
			} else {
				c.openDocInTab(dup.ID)
				c.showToast("已创建副本：" + dup.Name)
			}
		}
		moveMenuLabel := "移动到目录…  (Ctrl+M)"
		if len(c.selectedDocIDs) > 1 && c.selectedDocIDs[d.ID] {
			moveMenuLabel = fmt.Sprintf("移动已选 %d 份文档到目录…", len(c.selectedDocIDs))
		}
		if m.Item(moveMenuLabel).Disabled(d.CloudOnly).Chosen() {
			c.selectedDocID = d.ID
			c.beginMoveDoc(d)
		}
		m.Separator()
		starLbl := "加入星标收藏"
		if d.Starred {
			starLbl = "取消星标收藏"
		}
		if m.Item(starLbl).Chosen() {
			_, _ = c.deps.Service.ToggleStar(d.ID)
		}
		if m.Item("复制脱敏全文").Chosen() {
			red := c.deps.Service.RedactText(d.ExtractedText)
			c.copyText(red.RedactedText, fmt.Sprintf("已复制脱敏全文（隐藏 %d 处）", red.HitCount))
		}
		if m.Item("导出脱敏副本…").Disabled(d.CloudOnly).Chosen() {
			c.exportRedactedDocumentDialog(d)
		}
		if m.Item("复制本地路径").Chosen() {
			c.copyText(d.FullPath, "已复制文件路径")
		}
		if m.Item("在资源管理器中定位").Chosen() {
			if c.deps.RevealInExplorer != nil {
				_ = c.deps.RevealInExplorer(d.FullPath)
			}
		}
		m.Separator()
		if m.Item("移入回收站…").Chosen() {
			c.selectedDocID = d.ID
			c.beginDeleteDoc(d)
		}
	})
}

// renderListInlineActionBars renders non-blocking inline action bars at the top of the
// middle document list (Create, Rename, Move, Safe Recycle-Bin Confirm).
func (c *controller) renderListInlineActionBars(ctx *ui.Context) {
	// 1. Create File / Folder Bar
	if c.createMode != "" {
		isFolder := c.createMode == "folder"
		title := "新建 Markdown / 文本文档"
		placeholder := "输入文件名（默认补全 .md，如 会议纪要.md）"
		if isFolder {
			title = "新建子文件夹"
			placeholder = "输入新文件夹名称（如 03_交付归档）"
		}
		targetLabel := "根目录"
		if c.createTargetDir != "" {
			targetLabel = c.createTargetDir
		}
		ui.Column(ctx).
			Padding(10, 12).Gap(7).
			Background(pal.chrome).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
			Children(func() {
				ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, title).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
					ui.Text(ctx, "位于："+targetLabel).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
				})
				ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					if chipPill(ctx.Key("cm-file"), "文档", !isFolder).Clicked() {
						c.createMode = "file"
						c.invalidate()
					}
					if chipPill(ctx.Key("cm-dir"), "文件夹", isFolder).Clicked() {
						c.createMode = "folder"
						c.invalidate()
					}
					inp := field.Input(ctx.Key("create-name-inp"), &c.createNameDraft, field.InputProps{
						Size:        theme.Small,
						Placeholder: placeholder,
					}).Grow(1)
					submit := inp.Submitted()
					if inp.Changed() {
						c.invalidate()
					}
					if obsidianButton(ctx.Key("create-confirm"), "创建", true).Height(26).Clicked() || submit {
						if isFolder {
							if rel, err := c.deps.Service.CreateFolder(c.activeWorkspaceID, c.createTargetDir, c.createNameDraft); err != nil {
								c.showToast(err.Error())
							} else {
								if c.createTargetDir != "" {
									c.expandedDirs[c.createTargetDir] = true
									c.expandRev++
								}
								c.activeDirRel = rel
								c.clearInlineListBars()
								c.persistUIState()
								c.showToast("已创建文件夹：" + filepath.Base(rel))
							}
						} else {
							if doc, err := c.deps.Service.CreateTextDocument(c.activeWorkspaceID, c.createTargetDir, c.createNameDraft, ""); err != nil {
								c.showToast(err.Error())
							} else {
								c.clearInlineListBars()
								c.openDocInTab(doc.ID)
								c.showToast("已创建文档：" + doc.Name)
							}
						}
					}
					if obsidianButton(ctx.Key("create-cancel"), "取消", false).Height(26).Clicked() {
						c.clearInlineListBars()
						c.invalidate()
					}
				})
			})
	}

	// 2. Inline Rename Bar
	if c.renameDocID != "" {
		ui.Column(ctx).
			Padding(10, 12).Gap(7).
			Background(pal.chrome).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
			Children(func() {
				ui.Text(ctx, "重命名文档（同步修改磁盘文件名，保留标签与备注）").FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
				ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					inp := field.Input(ctx.Key("rename-doc-inp"), &c.renameDraft, field.InputProps{
						Size:        theme.Small,
						Placeholder: "输入新文件名",
					}).Grow(1)
					submit := inp.Submitted()
					if inp.Changed() {
						c.invalidate()
					}
					if obsidianButton(ctx.Key("rename-save"), "确认", true).Height(26).Clicked() || submit {
						oldID := c.renameDocID
						if renamed, err := c.deps.Service.RenameDocument(oldID, c.renameDraft); err != nil {
							c.showToast(err.Error())
						} else {
							c.clearInlineListBars()
							c.replaceTabID(oldID, renamed.ID)
							c.showToast("已重命名为：" + renamed.Name)
						}
					}
					if obsidianButton(ctx.Key("rename-cancel"), "取消", false).Height(26).Clicked() {
						c.clearInlineListBars()
						c.invalidate()
					}
				})
			})
	}

	// 3. Safe Recycle Bin Delete Confirmation Bar (Move now uses spacious Tree-Picker Modal)
	if c.deleteDocID != "" {
		doc, ok := c.deps.Service.GetDocument(c.deleteDocID)
		if !ok {
			c.deleteDocID = ""
		} else {
			ui.Column(ctx).
				Padding(10, 12).Gap(7).
				Background(pal.crimsonBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.crimsonBorder).Shrink(0).
				Children(func() {
					ui.Text(ctx, fmt.Sprintf("确认将「%s」移入系统回收站？", doc.Name)).FontSize(12).FontWeight(600).TextColor(pal.crimson)
					ui.Text(ctx, "安全软删除：可在 Windows 回收站中随时恢复，不会永久销毁。").FontSize(11).TextColor(pal.inkSecondary)
					ui.Row(ctx).Gap(8).Justify(ui.End).AlignSelf(ui.Stretch).Children(func() {
						if obsidianButton(ctx.Key("del-cancel"), "取消", false).Height(25).Clicked() {
							c.clearInlineListBars()
							c.invalidate()
						}
						delConfirm := ui.ButtonBase(ctx.Key("del-confirm")).
							Height(25).Padding(0, 10).Radius(5).Background(pal.crimson).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
						delConfirm.Children(func() {
							ui.Text(ctx, "确认移入回收站").FontSize(12).FontWeight(500).TextColor(pal.white).SingleLine()
						})
						if delConfirm.Clicked() {
							id := c.deleteDocID
							name := doc.Name
							c.clearInlineListBars()
							if err := c.deps.Service.DeleteDocumentToRecycleBin(id); err != nil {
								c.showToast(err.Error())
							} else {
								delete(c.pinnedTabs, id)
								c.closeTab(id)
								c.showToast("已移入回收站：" + name)
							}
						}
					})
				})
		}
	}
}

// renderBreadcrumbs emits clickable folder path segments directly into the parent
// wrapping header row so long paths wrap cleanly onto multiple lines instead of
// colliding with the action controls.
func (c *controller) renderBreadcrumbs(ctx *ui.Context) {
	if c.activeDirRel == "" {
		label := "全部文档"
		switch c.smartView {
		case "recent":
			label = "最近修改"
		case "starred":
			label = "星标收藏"
		case "versions":
			label = "版本归组"
		}
		ui.Text(ctx.Key("bc-view-title"), label).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Shrink(0)
		return
	}

	parts := strings.Split(c.activeDirRel, "/")
	// Emit root + last 3 clickable segments directly into the wrapping header row.
	// Each ancestor segment also acts as a drag-and-drop target so files can be dragged UP quickly.
	rootBtn := ui.Row(ctx.Key("bc-root")).Height(22).Padding(0, 4).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	rootDropOver := false
	if payload, over := ui.DragOver[workdocDragPayload](rootBtn); over && c.canDropPayloadOnDir(payload, "") {
		rootDropOver = true
	}
	if payload, dropped := ui.Drop[workdocDragPayload](rootBtn); dropped && c.canDropPayloadOnDir(payload, "") {
		c.executeDragDrop(payload, "")
	}
	if rootDropOver {
		rootBtn.Background(pal.accentBg).Border(1, pal.accent)
	} else if rootBtn.Hovered() {
		rootBtn.Background(pal.subtle)
	}
	rootBtn.Children(func() {
		col := pal.inkMuted
		if rootDropOver {
			col = pal.accentText
		}
		ui.Text(ctx, "全部").FontSize(12).TextColor(col).SingleLine()
	})
	if rootBtn.Clicked() {
		c.activeDirRel = ""
		c.persistUIState()
		c.invalidate()
	}

	start := 0
	if len(parts) > 3 {
		start = len(parts) - 3
		ui.Row(ctx.Key("bc-ellipsis")).Height(22).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(ctx, "/…").FontSize(11).TextColor(pal.inkMuted).SingleLine()
		})
	}
	for i := start; i < len(parts); i++ {
		segPath := strings.Join(parts[:i+1], "/")
		isLast := i == len(parts)-1
		ui.Row(ctx.Key("bc-seg-"+segPath)).
			Gap(2).AlignItems(ui.Center).MaxWidthPercent(100).MinWidth(0).Shrink(1).
			Children(func() {
				ui.Text(ctx, "/").FontSize(11).TextColor(pal.borderStrong).SingleLine().Shrink(0)
				btn := ui.Row(ctx.Key("bc-"+segPath)).
					Height(22).Padding(0, 4).Radius(4).
					AlignItems(ui.Center).MinWidth(0).Shrink(1).
					Cursor(ui.CursorPointer)
				segDropOver := false
				if !isLast {
					if payload, over := ui.DragOver[workdocDragPayload](btn); over && c.canDropPayloadOnDir(payload, segPath) {
						segDropOver = true
					}
					if payload, dropped := ui.Drop[workdocDragPayload](btn); dropped && c.canDropPayloadOnDir(payload, segPath) {
						c.executeDragDrop(payload, segPath)
					}
				}
				if segDropOver {
					btn.Background(pal.accentBg).Border(1, pal.accent)
				} else if btn.Hovered() {
					btn.Background(pal.subtle)
				}
				btn.Children(func() {
					fg := pal.inkSecondary
					fw := 400
					if segDropOver {
						fg = pal.accentText
						fw = 600
					} else if isLast {
						fg = pal.inkPrimary
						fw = 600
					}
					ui.Text(ctx, parts[i]).FontSize(12).FontWeight(fw).TextColor(fg).MinWidth(0).SingleLine().Ellipsis("…")
				})
				if btn.Clicked() && !isLast {
					c.activeDirRel = segPath
					c.persistUIState()
					c.invalidate()
				}
			})
	}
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
	c.openAddDictModal(cleaned, c.addDictCat)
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

	if c.page == pageWorkspace && c.webHost != nil && c.webHost.HasActivePage() {
		go func() {
			sel := c.webHost.ReadSelection(180 * time.Millisecond)
			c.openQuickDictPrefilled(sel)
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
		m.Separator()
		if sel != "" {
			short := clipText(strings.Join(strings.Fields(sel), " "), 18)
			if m.Item("添加为敏感词：「" + short + "」").Chosen() {
				c.quickAddSensitiveWord(sel, wd.CatTerm, false)
			}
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
					if sub.Item(item.label).Chosen() {
						c.quickAddSensitiveWord(sel, item.cat, false)
					}
				}
			})
			if m.Item("添加到敏感词并自定义编辑…").Chosen() {
				c.quickAddSensitiveWord(sel, wd.CatTerm, true)
			}
		} else {
			if m.Item("添加敏感词到全局词典…").Chosen() {
				c.openQuickDictPrefilled("")
			}
		}
	})
}

// renderEntitiesPopover displays a clean breakdown of all sensitive entities detected
// in the active document (invaluable when viewing native Office/PDF previews).
func (c *controller) renderEntitiesPopover(ctx *ui.Context, anchor ui.Element, d wd.Document) {
	ui.PopoverBase(ctx, anchor, &c.entitiesPopoverOpen, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomLeft, ui.AnchorTopLeft).
			Margin(4, 0, 0, 0).
			Width(360).
			Padding(10, 12).
			Radius(8).
			Background(pal.canvas).
			Border(1, pal.borderStrong).
			Shadow(0, 8, 24, 0, ui.RGBA(15, 23, 42, 0.10))
		panel.Children(func() {
			entities := c.deps.Service.InspectDocumentEntities(d.ID)
			ui.Column(ctx).Gap(8).AlignSelf(ui.Stretch).Children(func() {
				ui.Row(ctx).AlignItems(ui.Center).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					ui.Icon(ctx, lucide.Shield()).Size(13, 13).TextColor(pal.amber)
					ui.Text(ctx, fmt.Sprintf("本文档命中的脱敏实体 (%d 项)", len(entities))).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
					if obsidianButton(ctx.Key("ent-add-new"), "+ 新增敏感词", false).Height(22).Padding(0, 7).Clicked() {
						c.openAddDictModal("", wd.CatOrg)
					}
				})

				ui.Scroll(ctx).MaxHeight(240).AlignSelf(ui.Stretch).Children(func() {
					ui.Column(ctx).Gap(4).AlignSelf(ui.Stretch).Children(func() {
						if len(entities) == 0 {
							ui.Text(ctx, "未检测到敏感实体").FontSize(12).TextColor(pal.inkMuted).Padding(8)
							return
						}
						for _, ent := range entities {
							ent := ent
							isSecret := !ent.Rehydratable || ent.Category == wd.CatSecret
							_, _, dotColor := categoryBadgeStyle(ent.Category)
							ui.Row(ctx.Key("ent-"+ent.Token)).
								Padding(5, 7).Gap(6).Radius(5).
								Background(pal.chrome).Border(1, pal.border).
								AlignItems(ui.Center).AlignSelf(ui.Stretch).
								Children(func() {
									tokBg, tokFg := pal.subtle, pal.inkPrimary
									if isSecret {
										tokBg, tokFg = pal.crimsonBg, pal.crimson
									}
									ui.Row(ctx).Height(20).Padding(0, 5).Gap(4).Radius(4).Background(tokBg).AlignItems(ui.Center).Shrink(0).Children(func() {
										if isSecret {
											ui.Icon(ctx, lucide.Lock()).Size(9, 9).TextColor(pal.crimson)
										} else {
											ui.Box(ctx).Size(5, 5).Radius(3).Background(dotColor)
										}
										ui.Text(ctx, ent.Token).Font(mygoui.MonoFont).FontSize(11).FontWeight(500).TextColor(tokFg).SingleLine()
									})
									ui.Text(ctx, ent.Plaintext).FontSize(12).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
									ui.Text(ctx, fmt.Sprintf("×%d", ent.Count)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine().Shrink(0)
								})
						}
					})
				})

				ui.Row(ctx).Gap(8).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Padding(8, 0, 0, 0).Children(func() {
					ui.Text(ctx, "所有实体均受全局词典双向保护").FontSize(11).TextColor(pal.inkMuted).Grow(1)
					goDict := ui.Row(ctx.Key("ent-goto-dict")).Padding(2, 6).Radius(4).Cursor(ui.CursorPointer)
					if goDict.Hovered() {
						goDict.Background(pal.accentBg)
					}
					goDict.Children(func() {
						ui.Text(ctx, "打开全局词典 →").FontSize(12).FontWeight(500).TextColor(pal.accentText).SingleLine()
					})
					if goDict.Clicked() {
						c.entitiesPopoverOpen = false
						c.openSettings(settingsTabDict)
					}
				})
			})
		})
	})
}
