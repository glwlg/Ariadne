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

func (c *controller) ensurePendingShares(rev uint64) []wd.ShareInboxItem {
	if c.deps.Service == nil {
		return nil
	}
	if !c.shareCacheReady || c.shareCacheRev != rev {
		c.cachedPendingShares = c.deps.Service.PendingShareItems()
		c.shareCacheRev = rev
		c.shareCacheReady = true
	}
	return c.cachedPendingShares
}

func (c *controller) ensureShareTargetStatusAsync() wd.ShareTargetStatus {
	c.mu.Lock()
	queried := c.shareStatusQueried
	st := c.shareTargetStatus
	c.mu.Unlock()
	if queried || c.deps.Service == nil {
		return st
	}
	c.mu.Lock()
	if c.shareStatusQueried {
		st = c.shareTargetStatus
		c.mu.Unlock()
		return st
	}
	c.shareStatusQueried = true
	c.mu.Unlock()

	go func() {
		res := c.deps.Service.QueryShareTargetStatus()
		c.mu.Lock()
		c.shareTargetStatus = res
		c.mu.Unlock()
		c.invalidate()
	}()
	return st
}

func (c *controller) openShareArchiveModal(focusID string) {
	if c.deps.Service == nil {
		return
	}
	items := c.deps.Service.PendingShareItems()
	c.cachedPendingShares = items
	c.shareCacheRev = c.deps.Service.Revision()
	c.shareCacheReady = true
	if len(items) == 0 {
		c.closeShareArchiveModal()
		c.showToast("当前没有待归档的外部转发内容")
		return
	}

	selected := items[0]
	if focusID != "" && focusID != "__latest__" {
		for _, it := range items {
			if it.ID == focusID {
				selected = it
				break
			}
		}
	}

	c.clearInlineListBars()
	c.closeMoveModal()
	c.page = pageWorkspace
	c.shareModalOpen = true
	c.selectShareModalItem(selected)
	c.invalidate()
}

func (c *controller) selectShareModalItem(item wd.ShareInboxItem) {
	c.shareModalItemID = item.ID
	c.shareSelectedFiles = make(map[string]bool, len(item.Files))
	for _, id := range item.DefaultSelectedFileIDs() {
		c.shareSelectedFiles[id] = true
	}
	c.shareSaveTextNote = len(item.Files) == 0 && item.HasTextContent()
	c.shareNoteFilename = item.SuggestedNoteFilename()

	// Default target workspace & folder to user's active location.
	wsList := c.deps.Service.Workspaces()
	targetWS := c.activeWorkspaceID
	validWS := false
	for _, ws := range wsList {
		if ws.ID == targetWS {
			validWS = true
			break
		}
	}
	if !validWS && len(wsList) > 0 {
		targetWS = wsList[0].ID
	}
	c.shareTargetWS = targetWS
	if targetWS == c.activeWorkspaceID {
		c.shareTargetDir = c.activeDirRel
	} else {
		c.shareTargetDir = c.activeDirByWS[targetWS]
	}
	c.shareSearch = ""
	c.shareFocusSearch = true
	c.shareNewFolderOpen = false
	c.shareNewFolderName = ""
	c.initShareModalExpansion(c.shareTargetDir)
}

func (c *controller) initShareModalExpansion(focusDir string) {
	exp := make(map[string]bool, len(c.expandedDirs)+4)
	if c.shareTargetWS == c.activeWorkspaceID {
		for rel, v := range c.expandedDirs {
			if v {
				exp[rel] = true
			}
		}
	} else if byWS := c.expandedDirsByWS[c.shareTargetWS]; byWS != nil {
		for rel, v := range byWS {
			if v {
				exp[rel] = true
			}
		}
	}
	if focusDir != "" {
		parts := strings.Split(focusDir, "/")
		for i := range parts {
			exp[strings.Join(parts[:i+1], "/")] = true
		}
	}
	c.shareModalExpanded = exp
}

func (c *controller) closeShareArchiveModal() {
	c.shareModalOpen = false
	c.shareModalItemID = ""
	c.shareSearch = ""
	c.shareNewFolderOpen = false
	c.shareNewFolderName = ""
}

func (c *controller) renderShareArchiveModal(ctx *ui.Context, rev uint64) {
	if !c.shareModalOpen || c.deps.Service == nil {
		return
	}
	items := c.ensurePendingShares(rev)
	if len(items) == 0 {
		c.closeShareArchiveModal()
		return
	}

	activeIdx := 0
	for i, it := range items {
		if it.ID == c.shareModalItemID {
			activeIdx = i
			break
		}
	}
	item := items[activeIdx]
	if c.shareModalItemID != item.ID {
		c.selectShareModalItem(item)
	}

	workspaces, _ := c.ensureHeaderCache(rev)
	if c.shareTargetWS == "" && len(workspaces) > 0 {
		c.shareTargetWS = workspaces[0].ID
	}

	// Cache full uncompacted folder tree for the chosen workspace.
	if c.shareTargetWS != "" && (c.shareTreeRev != rev || c.shareTreeWS != c.shareTargetWS || c.shareTree == nil) {
		c.shareTree = c.deps.Service.FullFolderTree(c.shareTargetWS)
		c.shareTreeRev = rev
		c.shareTreeWS = c.shareTargetWS
	}

	filtered := buildFilteredFlatTree(c.shareTree, c.shareModalExpanded, c.shareSearch)
	entries := make([]moveTreeEntry, 0, len(filtered)+1)
	q := strings.ToLower(strings.TrimSpace(c.shareSearch))
	if q == "" || strings.Contains("工作区根目录root", q) {
		entries = append(entries, moveTreeEntry{
			isRoot:      true,
			relPath:     "",
			displayName: "工作区根目录",
			depth:       0,
		})
	}
	for _, row := range filtered {
		entries = append(entries, moveTreeEntry{
			relPath:     row.node.RelPath,
			displayName: row.node.DisplayName,
			depth:       row.node.Depth + 1,
			docCount:    row.node.DocCount,
			access:      row.node.Access,
			hasChildren: row.hasChildren,
			expanded:    row.expanded,
		})
	}

	selectedFileIDs := make([]string, 0, len(item.Files))
	for _, f := range item.Files {
		if c.shareSelectedFiles[f.ID] {
			selectedFileIDs = append(selectedFileIDs, f.ID)
		}
	}
	canArchive := !item.WeChatSelfHealed && c.shareTargetWS != "" && (len(selectedFileIDs) > 0 || (c.shareSaveTextNote && item.HasTextContent()))

	doArchive := func() {
		if !canArchive {
			return
		}
		targetWS := c.shareTargetWS
		targetDir := c.shareTargetDir
		archived, err := c.deps.Service.ArchiveShareItem(
			item.ID,
			targetWS,
			targetDir,
			selectedFileIDs,
			c.shareSaveTextNote,
			c.shareNoteFilename,
		)
		if err != nil {
			c.showToast("归档失败：" + err.Error())
			return
		}
		c.recordRecentMoveTarget(targetWS, targetDir)

		// Navigate workspace & expand target folder so user sees the archived doc immediately!
		if targetWS != "" && targetWS != c.activeWorkspaceID {
			c.switchWorkspaceTabs(c.activeWorkspaceID, targetWS)
			c.activeWorkspaceID = targetWS
		}
		c.smartView = "all"
		c.activeDirRel = targetDir
		if targetDir != "" {
			parts := strings.Split(targetDir, "/")
			for i := range parts {
				c.expandedDirs[strings.Join(parts[:i+1], "/")] = true
			}
			c.expandRev++
		}
		if len(archived) > 0 {
			c.openDocInTab(archived[0].ID)
		}
		c.persistUIState()

		remaining := c.deps.Service.PendingShareItems()
		c.cachedPendingShares = remaining
		c.shareCacheRev = c.deps.Service.Revision()
		c.shareCacheReady = true
		if len(remaining) > 0 {
			c.selectShareModalItem(remaining[0])
		} else {
			c.closeShareArchiveModal()
		}
		c.showToast(fmt.Sprintf("已归档 %d 份文档到「%s」", len(archived), displayDirTarget(targetDir)))
	}

	// Backdrop
	backdrop := ui.Box(ctx.Key("share-modal-backdrop")).
		Absolute().Top(0).Right(0).Bottom(0).Left(0).
		Background(ui.RGBA(28, 25, 23, 0.36)).
		AlignItems(ui.Center).Justify(ui.Center)
	backdrop.Children(func() {
		card := ui.Column(ctx.Key("share-modal-card")).
			Width(612).MaxHeight(680).Radius(11).
			Background(pal.canvas).Border(1, pal.borderStrong).
			Shadow(0, 18, 44, 0, ui.RGBA(28, 25, 23, 0.24)).
			Clip()
		card.Children(func() {
			// 1. Header
			ui.Row(ctx).
				Padding(13, 18).Gap(10).AlignItems(ui.Center).
				Background(pal.chrome).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Row(ctx).Size(32, 32).Radius(8).Background(pal.amberBg).Border(1, pal.amberBorder).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
						Children(func() {
							ui.Icon(ctx, lucide.Inbox()).Size(16, 16).TextColor(pal.amber)
						})
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
						src := item.SourceApp
						if src == "" {
							src = "外部应用"
						}
						headerTitle := fmt.Sprintf("收到来自「%s」的转发", src)
						if len(items) > 1 {
							headerTitle += fmt.Sprintf("（%d/%d）", activeIdx+1, len(items))
						}
						ui.Text(ctx, headerTitle).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
						ts := time.Unix(item.CreatedAt, 0).Format("15:04:05")
						ui.Text(ctx, fmt.Sprintf("接收时间 %s · 选择工作区与目标目录即可归档", ts)).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					})

					closeBtn := ui.ButtonBase(ctx.Key("share-modal-close")).
						Size(26, 26).Radius(6).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if closeBtn.Hovered() {
						closeBtn.Background(pal.hover)
					}
					closeBtn.Children(func() {
						ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(pal.inkSecondary)
					})
					if closeBtn.Clicked() {
						c.closeShareArchiveModal()
						c.invalidate()
					}
				})

			// Batch switcher when multiple pending forwards exist
			if len(items) > 1 {
				ui.Row(ctx).
					Padding(6, 18).Gap(6).Wrap().AlignItems(ui.Center).
					Background(pal.listBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
					Children(func() {
						ui.Text(ctx, "待处理批次：").FontSize(11).TextColor(pal.inkMuted).SingleLine()
						for i, it := range items {
							it := it
							lbl := fmt.Sprintf("#%d", i+1)
							if len(it.Files) > 0 {
								lbl = clipText(it.Files[0].Name, 14)
								for _, f := range it.Files {
									if f.FromArchive {
										lbl = clipText(f.Name, 14)
										break
									}
								}
							} else if it.Title != "" {
								lbl = clipText(it.Title, 14)
							}
							if chipPill(ctx.Key("sh-batch-"+it.ID), lbl, it.ID == item.ID).Clicked() {
								c.selectShareModalItem(it)
								c.invalidate()
							}
						}
					})
			}

			// 2. WeChat shareSender self-heal notice (if stub detected)
			if item.WeChatSelfHealed {
				ui.Column(ctx).Padding(18, 20).Gap(10).Background(pal.amberBg).Children(func() {
					ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(ctx, lucide.AlertCircle()).Size(16, 16).TextColor(pal.amber)
						ui.Text(ctx, "已自动修复微信转发服务状态").FontSize(13).FontWeight(600).TextColor(pal.amber)
					})
					msg := item.WeChatHealDetail
					if msg == "" {
						msg = "检测到微信 4.x 转发插件异常，已自动重置其转发进程，请回到微信重新点击一次转发。"
					}
					ui.Text(ctx, msg).FontSize(12).LineHeight(1.5).TextColor(pal.inkPrimary)
					ui.Row(ctx).Justify(ui.End).Children(func() {
						if obsidianButton(ctx.Key("sh-heal-ok"), "我知道了", true).Clicked() {
							_ = c.deps.Service.DismissShareItem(item.ID)
							c.shareCacheReady = false
							c.closeShareArchiveModal()
							c.invalidate()
						}
					})
				})
				return
			}

			// 3. Received content preview & selection
			ui.Column(ctx).
				Padding(10, 18).Gap(7).Background(pal.listBg).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					if len(item.Files) > 0 {
						hasExtractedFiles := false
						for _, f := range item.Files {
							if f.FromArchive {
								hasExtractedFiles = true
								break
							}
						}
						ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, fmt.Sprintf("转发文件（已选 %d / %d）", len(selectedFileIDs), len(item.Files))).
								FontSize(11).FontWeight(600).TextColor(pal.inkSecondary)
							if hasExtractedFiles {
								ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).Border(1, pal.emeraldBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(ctx, "已自动解压").FontSize(10).FontWeight(600).TextColor(pal.emerald).SingleLine()
								})
							}
							ui.Box(ctx).Grow(1)
							if len(item.Files) > 1 {
								allBtn := ui.Row(ctx.Key("sh-files-all")).Height(20).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if allBtn.Hovered() {
									allBtn.Background(pal.hover)
								}
								allBtn.Children(func() {
									ui.Text(ctx, "全选").FontSize(10.5).TextColor(pal.inkSecondary).SingleLine()
								})
								if allBtn.Clicked() {
									for _, f := range item.Files {
										c.shareSelectedFiles[f.ID] = true
									}
									c.invalidate()
								}

								noneBtn := ui.Row(ctx.Key("sh-files-none")).Height(20).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if noneBtn.Hovered() {
									noneBtn.Background(pal.hover)
								}
								noneBtn.Children(func() {
									ui.Text(ctx, "清空").FontSize(10.5).TextColor(pal.inkSecondary).SingleLine()
								})
								if noneBtn.Clicked() {
									for _, f := range item.Files {
										c.shareSelectedFiles[f.ID] = false
									}
									c.invalidate()
								}
							}
						})
						ui.Scroll(ctx).MaxHeight(124).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).Gap(4).AlignSelf(ui.Stretch).Children(func() {
								for _, f := range item.Files {
									f := f
									checked := c.shareSelectedFiles[f.ID]
									isWrapperZip := hasExtractedFiles && !f.FromArchive && strings.EqualFold(filepath.Ext(f.Name), ".zip")
									row := ui.Row(ctx.Key("sh-file-"+f.ID)).
										Height(30).Padding(0, 9).Gap(7).Radius(6).
										Background(pal.canvas).Border(1, pal.border).
										AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
									if checked {
										row.Background(pal.accentBg).BorderColor(pal.accentBorder)
									} else if isWrapperZip {
										row.Background(pal.toolbar)
									}
									row.Children(func() {
										boxBg := pal.canvas
										boxBd := pal.borderStrong
										if checked {
											boxBg = pal.accent
											boxBd = pal.accent
										}
										ui.Row(ctx).Size(14, 14).Radius(3).Background(boxBg).Border(1, boxBd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
											if checked {
												ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
											}
										})
										ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(f.Name), "."))
										if ext == "" {
											ext = "FILE"
										}
										if len(ext) > 5 {
											ext = ext[:5]
										}
										badgeFg, badgeBg := pal.inkSecondary, pal.subtle
										switch ext {
										case "XLSX", "XLS", "XLSM", "CSV":
											badgeFg, badgeBg = ui.RGB(0x04, 0x78, 0x57), ui.RGB(0xD1, 0xFA, 0xE5)
										case "DOCX", "DOC":
											badgeFg, badgeBg = ui.RGB(0x1D, 0x4E, 0xD8), ui.RGB(0xDB, 0xEA, 0xFE)
										case "PPTX", "PPT":
											badgeFg, badgeBg = ui.RGB(0xC2, 0x41, 0x0C), ui.RGB(0xFF, 0xED, 0xD5)
										case "PDF":
											badgeFg, badgeBg = ui.RGB(0xB9, 0x1C, 0x1C), ui.RGB(0xFE, 0xE2, 0xE2)
										case "ZIP":
											badgeFg, badgeBg = pal.amber, pal.amberBg
										}
										ui.Row(ctx).Height(18).Padding(0, 5).Radius(3).Background(badgeBg).AlignItems(ui.Center).Shrink(0).Children(func() {
											ui.Text(ctx, ext).Font(mygoui.MonoFont).FontSize(10).FontWeight(700).TextColor(badgeFg).SingleLine()
										})
										nameCol := pal.inkPrimary
										if isWrapperZip && !checked {
											nameCol = pal.inkMuted
										}
										ui.Text(ctx, f.Name).FontSize(12).FontWeight(500).TextColor(nameCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										if f.FromArchive {
											ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).Border(1, pal.emeraldBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
												ui.Text(ctx, "已解压").FontSize(10).FontWeight(600).TextColor(pal.emerald).SingleLine()
											})
										} else if isWrapperZip {
											ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
												ui.Text(ctx, "原始压缩包").FontSize(10).TextColor(pal.inkMuted).SingleLine()
											})
										}
										ui.Text(ctx, wd.FormatBytes(f.Size)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine().Shrink(0)
									})
									if row.Clicked() {
										c.shareSelectedFiles[f.ID] = !checked
										c.invalidate()
									}
								}
							})
						})
					}

					if item.HasTextContent() {
						previewStr := item.Text
						if previewStr == "" {
							previewStr = item.URL
						}
						ui.Column(ctx).Gap(5).Padding(7, 9).Radius(6).Background(pal.canvas).Border(1, pal.border).AlignSelf(ui.Stretch).Children(func() {
							tog := ui.Row(ctx.Key("sh-text-tog")).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							tog.Children(func() {
								boxBg := pal.canvas
								boxBd := pal.borderStrong
								if c.shareSaveTextNote {
									boxBg = pal.accent
									boxBd = pal.accent
								}
								ui.Row(ctx).Size(14, 14).Radius(3).Background(boxBg).Border(1, boxBd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
									if c.shareSaveTextNote {
										ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
									}
								})
								ui.Text(ctx, "保存文字 / 链接为 Markdown 文档").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
								if item.ExtractedFromZip {
									ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).Border(1, pal.emeraldBorder).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, "已自动提取压缩包聊天记录").FontSize(10).FontWeight(600).TextColor(pal.emerald).SingleLine()
									})
								}
							})
							if tog.Clicked() {
								c.shareSaveTextNote = !c.shareSaveTextNote
								c.invalidate()
							}
							ui.Text(ctx, clipText(strings.ReplaceAll(previewStr, "\n", " "), 100)).
								FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
							if c.shareSaveTextNote {
								ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
									ui.Text(ctx, "文件名").FontSize(11).TextColor(pal.inkMuted).Shrink(0)
									ni := field.Input(ctx.Key("sh-note-name"), &c.shareNoteFilename, field.InputProps{
										Size:        theme.Small,
										Placeholder: "输入 .md 文件名",
									}).Grow(1)
									if ni.Changed() {
										c.invalidate()
									}
								})
							}
						})
					}
				})

			// 4. Target Workspace selector (when >1 workspaces, or onboarding button when 0)
			if len(workspaces) == 0 {
				ui.Column(ctx).Padding(24, 18).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, "尚未挂载任何工作文档目录，请先挂载一个工作区文件夹").FontSize(13).TextColor(pal.inkSecondary)
					if obsidianButton(ctx.Key("sh-mount-ws"), "+ 选择工作文件夹", true).Clicked() {
						c.pickAndMountWorkspace()
					}
				})
				return
			}
			if len(workspaces) > 1 {
				ui.Row(ctx).
					Padding(8, 18).Gap(6).Wrap().AlignItems(ui.Center).
					Background(pal.canvas).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
					Children(func() {
						ui.Text(ctx, "目标工作区：").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).SingleLine()
						for _, ws := range workspaces {
							ws := ws
							if chipPill(ctx.Key("sh-ws-"+ws.ID), ws.Name, c.shareTargetWS == ws.ID).Clicked() {
								c.shareTargetWS = ws.ID
								c.shareTargetDir = c.activeDirByWS[ws.ID]
								c.shareTree = nil
								c.initShareModalExpansion(c.shareTargetDir)
								c.invalidate()
							}
						}
					})
			}

			// 5. Search bar + Quick New Subfolder button
			ui.Row(ctx).
				Padding(9, 18, 8, 18).Gap(8).AlignItems(ui.Center).Shrink(0).
				Children(func() {
					searchInp := field.Input(ctx.Key("sh-search"), &c.shareSearch, field.InputProps{
						Size:        theme.Small,
						Placeholder: "搜索目标目录名称或路径…",
						Prefix:      lucide.Search(),
					}).Grow(1)
					if c.shareFocusSearch {
						searchInp.Focus()
						c.shareFocusSearch = false
					}
					if searchInp.Changed() {
						c.invalidate()
					}
					if obsidianButton(ctx.Key("sh-new-folder-btn"), "+ 新建子目录", false).Height(28).Clicked() {
						c.shareNewFolderOpen = !c.shareNewFolderOpen
						c.shareNewFolderName = ""
						c.invalidate()
					}
				})

			// Inline New Subfolder creation bar
			if c.shareNewFolderOpen {
				ui.Row(ctx).
					Padding(6, 18, 8, 18).Gap(6).AlignItems(ui.Center).
					Background(pal.listBg).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
					Children(func() {
						ui.Text(ctx, "在「"+displayDirTarget(c.shareTargetDir)+"」下新建：").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
						nfInp := field.Input(ctx.Key("sh-new-folder-inp"), &c.shareNewFolderName, field.InputProps{
							Size:        theme.Small,
							Placeholder: "新文件夹名称",
						}).Grow(1)
						subNF := nfInp.Submitted()
						if nfInp.Changed() {
							c.invalidate()
						}
						if obsidianButton(ctx.Key("sh-new-folder-ok"), "创建并选中", true).Height(25).Clicked() || subNF {
							if rel, err := c.deps.Service.CreateFolder(c.shareTargetWS, c.shareTargetDir, c.shareNewFolderName); err != nil {
								c.showToast(err.Error())
							} else {
								if c.shareTargetDir != "" {
									c.shareModalExpanded[c.shareTargetDir] = true
								}
								c.shareTargetDir = rel
								c.shareNewFolderOpen = false
								c.shareNewFolderName = ""
								c.shareTree = nil
								c.invalidate()
							}
						}
					})
			}

			// 6. Recent quick-pick directory chips
			if recents := c.recentMoveDirsByWS[c.shareTargetWS]; len(recents) > 0 && strings.TrimSpace(c.shareSearch) == "" {
				ui.Row(ctx).
					Padding(0, 18, 8, 18).Gap(6).Wrap().AlignItems(ui.Center).Shrink(0).
					Children(func() {
						ui.Text(ctx, "常用目录:").FontSize(11).TextColor(pal.inkMuted).SingleLine()
						for _, dir := range recents {
							dir := dir
							lbl := displayDirTarget(dir)
							if dir != "" {
								lbl = filepath.Base(dir)
							}
							if chipPill(ctx.Key("sh-rec-"+dir), lbl, c.shareTargetDir == dir).Clicked() {
								c.shareTargetDir = dir
								c.invalidate()
							}
						}
					})
			}

			// 7. Virtualized hierarchical folder tree
			ui.Box(ctx).
				FillWidth().Height(232).Padding(4, 10).
				Background(pal.canvas).
				BorderWidth(1, 0, 1, 0).BorderColor(pal.border).
				Children(func() {
					c.shareListState.Key = func(i int) any {
						if i >= 0 && i < len(entries) {
							if entries[i].isRoot {
								return "__root__"
							}
							return entries[i].relPath
						}
						return i
					}
					ui.List(ctx.Key("sh-tree-list"), &c.shareListState, len(entries), func(i int) {
						if i < 0 || i >= len(entries) {
							return
						}
						e := entries[i]
						isSel := c.shareTargetDir == e.relPath
						row := ui.Row(ctx.Key("sh-dir-"+e.relPath)).
							Height(28).Padding(0, 8, 0, float32(8+e.depth*16)).Gap(5).Radius(5).
							AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
						if isSel {
							row.Background(pal.selected).Border(1, pal.accentBorder)
						} else if row.Hovered() {
							row.Background(pal.hover)
						}
						row.Children(func() {
							if e.hasChildren {
								chev := ui.ButtonBase(ctx.Key("sh-exp-"+e.relPath)).
									Size(18, 18).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if chev.Hovered() {
									chev.Background(pal.border)
								}
								chev.Children(func() {
									if e.expanded {
										ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkSecondary)
									} else {
										ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(pal.inkSecondary)
									}
								})
								if chev.Clicked() {
									c.shareModalExpanded[e.relPath] = !e.expanded
									c.invalidate()
								}
							} else {
								ui.Box(ctx).Width(18).Shrink(0)
							}
							iconCol := pal.inkSecondary
							if isSel {
								iconCol = pal.accent
							}
							if e.isRoot {
								ui.Icon(ctx, lucide.HardDrive()).Size(13, 13).TextColor(iconCol)
							} else {
								ui.Icon(ctx, lucide.Folder()).Size(13, 13).TextColor(iconCol)
							}
							fg := pal.inkPrimary
							fw := 400
							if isSel {
								fg = pal.accentText
								fw = 600
							}
							ui.Text(ctx, e.displayName).FontSize(12).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							if e.docCount > 0 {
								ui.Text(ctx, fmt.Sprintf("%d", e.docCount)).Font(mygoui.MonoFont).FontSize(10).TextColor(pal.inkMuted).SingleLine().Shrink(0)
							}
						})
						if row.Clicked() {
							c.shareTargetDir = e.relPath
							c.invalidate()
						}
						if row.DoubleClicked() {
							c.shareTargetDir = e.relPath
							doArchive()
						}
					}).Fill()
				})

			// 8. Footer
			ui.Row(ctx).
				Padding(11, 18).Gap(8).AlignItems(ui.Center).
				Background(pal.chrome).Shrink(0).
				Children(func() {
					wsName := ""
					for _, ws := range workspaces {
						if ws.ID == c.shareTargetWS {
							wsName = ws.Name
							break
						}
					}
					destLabel := displayDirTarget(c.shareTargetDir)
					if wsName != "" {
						destLabel = wsName + " / " + destLabel
					}
					ui.Text(ctx, "归档至："+destLabel).FontSize(12).TextColor(pal.inkSecondary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

					disBtn := ui.ButtonBase(ctx.Key("sh-dismiss")).
						Height(28).Padding(0, 10).Radius(5).Background(pal.canvas).Border(1, pal.crimsonBorder).
						AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if disBtn.Hovered() {
						disBtn.Background(pal.crimsonBg)
					}
					disBtn.Children(func() {
						ui.Text(ctx, "放弃").FontSize(12).TextColor(pal.crimson).SingleLine()
					})
					if disBtn.Clicked() {
						_ = c.deps.Service.DismissShareItem(item.ID)
						remaining := c.deps.Service.PendingShareItems()
						c.cachedPendingShares = remaining
						c.shareCacheRev = c.deps.Service.Revision()
						c.shareCacheReady = true
						if len(remaining) > 0 {
							c.selectShareModalItem(remaining[0])
						} else {
							c.closeShareArchiveModal()
						}
						c.showToast("已放弃该转发记录")
					}

					if obsidianButton(ctx.Key("sh-later"), "稍后处理", false).Clicked() {
						c.closeShareArchiveModal()
						c.invalidate()
					}

					okBtn := ui.ButtonBase(ctx.Key("sh-confirm")).
						Height(28).Padding(0, 14).Radius(5).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
					if canArchive {
						okBtn.Background(pal.accent).Cursor(ui.CursorPointer)
						if okBtn.Hovered() {
							okBtn.Background(pal.accentHover)
						}
					} else {
						okBtn.Background(pal.subtle)
					}
					okBtn.Children(func() {
						fg := pal.white
						if !canArchive {
							fg = pal.inkMuted
						}
						ui.Text(ctx, "归档到此目录").FontSize(12).FontWeight(600).TextColor(fg).SingleLine()
					})
					if okBtn.Clicked() && canArchive {
						doArchive()
					}
				})
		})
	})
}
