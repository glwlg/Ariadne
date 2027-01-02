package workdocsui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *controller) ensureShareTargetStatusAsync() {
	if c.deps.Service == nil {
		return
	}
	if !c.shareStatusQueried.CompareAndSwap(false, true) {
		return
	}
	go func() {
		res := c.deps.Service.QueryShareTargetStatus()
		c.post(func() {
			c.shareTargetStatus.Set(res)
		})
	}()
}

func (c *controller) openShareArchiveModal(focusID string) {
	if c.deps.Service == nil {
		return
	}
	items := c.deps.Service.PendingShareItems()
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
	c.page.Set(pageWorkspace)
	c.selectShareModalItem(selected)
	c.shareModalOpen.Set(true)
}

func (c *controller) selectShareModalItem(item wd.ShareInboxItem) {
	c.shareModalItemID.Set(item.ID)
	c.shareSelectedFiles.Replace(item.DefaultSelectedFileIDs()...)
	c.shareSaveTextNote.Set(len(item.Files) == 0 && item.HasTextContent())
	c.shareNoteFilename.Set(item.SuggestedNoteFilename())

	wsList := c.deps.Service.Workspaces()
	activeWS := c.activeWorkspaceID.Peek()
	targetWS := activeWS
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
	c.shareTargetWS.Set(targetWS)
	targetDir := c.activeDirByWS[targetWS]
	if targetWS == activeWS {
		targetDir = c.activeDirRel.Peek()
	}
	c.shareTargetDir.Set(targetDir)
	c.shareSearch.Set("")
	c.shareNewFolderOpen.Set(false)
	c.shareNewFolderName.Set("")
	c.initShareModalExpansion(targetWS, targetDir)
}

func (c *controller) initShareModalExpansion(targetWS, focusDir string) {
	keys := []string{modalRootTreeKey}
	if targetWS == c.activeWorkspaceID.Peek() {
		keys = append(keys, c.expandedDirs.PeekKeys()...)
	} else if byWS := c.expandedDirsByWS[targetWS]; byWS != nil {
		for rel, v := range byWS {
			if v {
				keys = append(keys, rel)
			}
		}
	}
	if focusDir != "" {
		parts := strings.Split(focusDir, "/")
		for i := range parts {
			keys = append(keys, strings.Join(parts[:i+1], "/"))
		}
	}
	c.shareModalExpanded.Replace(keys...)
}

func (c *controller) closeShareArchiveModal() {
	c.shareModalOpen.Set(false)
	c.shareModalItemID.Set("")
	c.shareSearch.Set("")
	c.shareNewFolderOpen.Set(false)
	c.shareNewFolderName.Set("")
}

func (c *controller) renderShareArchiveModal() {
	if c.deps.Service == nil {
		return
	}
	ui.Dialog(c.shareModalOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(620),
			s.MaxHeight(680),
			s.Padding(0),
			s.Gap(0),
			s.Radius(11),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 44, Color: s.RGBA(28, 25, 23, 0.24)}),
			s.Overflow(s.Clip),
		)

		itemsMemo := ui.NewMemoFunc(func() []wd.ShareInboxItem {
			_ = c.svcRev.Get()
			return c.deps.Service.PendingShareItems()
		}, nil)

		workspacesMemo := ui.NewMemoFunc(func() []wd.Workspace {
			_ = c.svcRev.Get()
			return c.deps.Service.Workspaces()
		}, nil)

		type shareSelection struct {
			empty     bool
			activeIdx int
			item      wd.ShareInboxItem
		}
		selMemo := ui.NewMemoFunc(func() shareSelection {
			items := itemsMemo.Get()
			if len(items) == 0 {
				return shareSelection{empty: true}
			}
			curID := c.shareModalItemID.Get()
			for i, it := range items {
				if it.ID == curID {
					return shareSelection{activeIdx: i, item: it}
				}
			}
			return shareSelection{activeIdx: 0, item: items[0]}
		}, nil)

		// Auto-close or resync selected item via Watch (never during render).
		ui.Watch(func() string {
			sel := selMemo.Get()
			if sel.empty {
				return "__empty__"
			}
			return sel.item.ID
		}, func(id, _ string) {
			if id == "__empty__" {
				c.closeShareArchiveModal()
				return
			}
			if c.shareModalItemID.Peek() != id {
				sel := selMemo.Peek()
				if !sel.empty {
					c.selectShareModalItem(sel.item)
				}
			}
		})

		ui.Watch(func() int { return len(workspacesMemo.Get()) }, func(n, _ int) {
			if n > 0 && c.shareTargetWS.Peek() == "" {
				wsList := workspacesMemo.Peek()
				if len(wsList) > 0 {
					c.shareTargetWS.Set(wsList[0].ID)
					c.initShareModalExpansion(wsList[0].ID, c.shareTargetDir.Peek())
				}
			}
		})

		rawTreeMemo := ui.NewMemoFunc(func() []*wd.FolderNode {
			_ = c.svcRev.Get()
			wsID := c.shareTargetWS.Get()
			if wsID == "" {
				return nil
			}
			return c.deps.Service.FullFolderTree(wsID)
		}, nil)

		type builtTree struct {
			roots         []*modalDirTreeNode
			expandMatches []string
		}
		treeMemo := ui.NewMemoFunc(func() builtTree {
			roots, exp := buildModalDirTree(rawTreeMemo.Get(), c.shareSearch.Get(), "\x00", "", 0)
			return builtTree{roots: roots, expandMatches: exp}
		}, nil)

		treeRootsMemo := ui.NewMemoFunc(func() []*modalDirTreeNode {
			return treeMemo.Get().roots
		}, nil)

		ui.Watch(func() string { return c.shareSearch.Get() }, func(q, _ string) {
			if strings.TrimSpace(q) != "" {
				for _, k := range treeMemo.Peek().expandMatches {
					c.shareModalExpanded.Add(k)
				}
			}
		})

		treeSel := ui.NewSignal(modalRelToKey(c.shareTargetDir.Peek()))
		ui.Watch(c.shareTargetDir.Get, func(dir, _ string) {
			k := modalRelToKey(dir)
			if treeSel.Peek() != k {
				treeSel.Set(k)
			}
		})
		ui.Watch(treeSel.Get, func(k, _ string) {
			if k == "" {
				return
			}
			dir := modalKeyToRel(k)
			if c.shareTargetDir.Peek() != dir {
				c.shareTargetDir.Set(dir)
			}
		})

		canArchiveFn := func() bool {
			sel := selMemo.Get()
			if sel.empty || sel.item.WeChatSelfHealed || c.shareTargetWS.Get() == "" {
				return false
			}
			for _, f := range sel.item.Files {
				if c.shareSelectedFiles.Has(f.ID) {
					return true
				}
			}
			return c.shareSaveTextNote.Get() && sel.item.HasTextContent()
		}

		doArchive := func() {
			sel := selMemo.Peek()
			if sel.empty || sel.item.WeChatSelfHealed {
				return
			}
			targetWS := c.shareTargetWS.Peek()
			if targetWS == "" {
				return
			}
			item := sel.item
			selectedFileIDs := make([]string, 0, len(item.Files))
			for _, f := range item.Files {
				if c.shareSelectedFiles.PeekHas(f.ID) {
					selectedFileIDs = append(selectedFileIDs, f.ID)
				}
			}
			saveNote := c.shareSaveTextNote.Peek()
			if len(selectedFileIDs) == 0 && !(saveNote && item.HasTextContent()) {
				return
			}
			targetDir := c.shareTargetDir.Peek()
			archived, err := c.deps.Service.ArchiveShareItem(
				item.ID,
				targetWS,
				targetDir,
				selectedFileIDs,
				saveNote,
				c.shareNoteFilename.Peek(),
			)
			if err != nil {
				c.showToast("归档失败：" + err.Error())
				return
			}
			c.recordRecentMoveTarget(targetWS, targetDir)

			curWS := c.activeWorkspaceID.Peek()
			if targetWS != "" && targetWS != curWS {
				c.switchWorkspaceTabs(curWS, targetWS)
				c.activeWorkspaceID.Set(targetWS)
			}
			c.smartView.Set("all")
			c.activeDirRel.Set(targetDir)
			c.expandAncestors(targetDir)
			if len(archived) > 0 {
				c.openDocInTab(archived[0].ID)
			}
			c.persistUIState()

			remaining := c.deps.Service.PendingShareItems()
			if len(remaining) > 0 {
				c.selectShareModalItem(remaining[0])
			} else {
				c.closeShareArchiveModal()
			}
			c.showToast(fmt.Sprintf("已归档 %d 份文档到「%s」", len(archived), displayDirTarget(targetDir)))
		}

		// 1. Header
		ui.Row().Style(
			s.Padding(13, 18), s.Gap(10), s.Align(s.Center),
			s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border),
			s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(
				s.Width(32), s.Height(32), s.Radius(8),
				s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Inbox()).Style(s.Width(16), s.Height(16), s.TextColor(pal.amber))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(func() string {
					sel := selMemo.Get()
					if sel.empty {
						return "外部转发归档"
					}
					src := sel.item.SourceApp
					if src == "" {
						src = "外部应用"
					}
					title := fmt.Sprintf("收到来自「%s」的转发", src)
					items := itemsMemo.Get()
					if len(items) > 1 {
						title += fmt.Sprintf("（%d/%d）", sel.activeIdx+1, len(items))
					}
					return title
				}).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
				ui.Text(func() string {
					sel := selMemo.Get()
					if sel.empty {
						return ""
					}
					ts := time.Unix(sel.item.CreatedAt, 0).Format("15:04:05")
					return fmt.Sprintf("接收时间 %s · 选择工作区与目标目录即可归档", ts)
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
			})
			ui.ButtonBase().Style(
				s.Width(26), s.Height(26), s.Radius(6),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(c.closeShareArchiveModal).Children(func() {
				ui.Icon(lucide.X()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary))
			})
		})

		// Batch switcher when >1 pending forwards exist
		ui.Show(func() bool { return len(itemsMemo.Get()) > 1 }, func() {
			ui.Dynamic(func() {
				items := itemsMemo.Get()
				ui.Row().Style(
					s.Padding(6, 18), s.Gap(6), s.Wrap(true), s.Align(s.Center),
					s.Background(pal.listBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border),
					s.NoShrink(true), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Text("待处理批次：").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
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
						chipPill(lbl, func() bool {
							return selMemo.Get().item.ID == it.ID
						}, func() {
							c.selectShareModalItem(it)
						})
					}
				})
			})
		})

		// Body (WeChat self-heal notice OR normal archive flow)
		ui.Show(func() bool {
			sel := selMemo.Get()
			return !sel.empty && sel.item.WeChatSelfHealed
		}, func() {
			ui.Column().Style(s.Padding(18, 20), s.Gap(10), s.Background(pal.amberBg), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Icon(lucide.AlertCircle()).Style(s.Width(16), s.Height(16), s.TextColor(pal.amber))
					ui.Text("已自动修复微信转发服务状态").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.amber))
				})
				ui.Text(func() string {
					msg := selMemo.Get().item.WeChatHealDetail
					if msg == "" {
						return "检测到微信 4.x 转发插件异常，已自动重置其转发进程，请回到微信重新点击一次转发。"
					}
					return msg
				}).Style(s.FontSize(12), s.LineHeight(1.5), s.TextColor(pal.inkPrimary))
				ui.Row().Style(s.Justify(s.End), s.AlignSelf(s.Stretch)).Children(func() {
					wdButton("我知道了", true, func() {
						sel := selMemo.Peek()
						if !sel.empty {
							_ = c.deps.Service.DismissShareItem(sel.item.ID)
						}
						c.closeShareArchiveModal()
					})
				})
			})
		}, func() {
			// 3. Received content preview & selection
			ui.Dynamic(func() {
				sel := selMemo.Get()
				if sel.empty {
					return
				}
				item := sel.item
				hasExtractedFiles := false
				for _, f := range item.Files {
					if f.FromArchive {
						hasExtractedFiles = true
						break
					}
				}
				ui.Column().Style(
					s.Padding(10, 18), s.Gap(7), s.Background(pal.listBg),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
				).Children(func() {
					if len(item.Files) > 0 {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text(func() string {
								cnt := 0
								for _, f := range item.Files {
									if c.shareSelectedFiles.Has(f.ID) {
										cnt++
									}
								}
								return fmt.Sprintf("转发文件（已选 %d / %d）", cnt, len(item.Files))
							}).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkSecondary))
							if hasExtractedFiles {
								ui.Row().Style(
									s.Height(18), s.Padding(0, 6), s.Radius(4),
									s.Background(pal.emeraldBg), s.BorderWidth(1), s.BorderColor(pal.emeraldBorder),
									s.Align(s.Center), s.NoShrink(true),
								).Children(func() {
									ui.Text("已自动解压").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
								})
							}
							ui.Box().Style(s.Grow(1))
							if len(item.Files) > 1 {
								wdButton("全选", false, func() {
									all := make([]string, len(item.Files))
									for i, f := range item.Files {
										all[i] = f.ID
									}
									c.shareSelectedFiles.Replace(all...)
								}, s.Height(20), s.Padding(0, 7))
								wdButton("清空", false, func() {
									c.shareSelectedFiles.Clear()
								}, s.Height(20), s.Padding(0, 7))
							}
						})

						ui.ScrollView().Style(s.MaxHeight(124), s.Width(s.Fill)).Children(func() {
							ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
								for _, f := range item.Files {
									f := f
									isWrapperZip := hasExtractedFiles && !f.FromArchive && strings.EqualFold(filepath.Ext(f.Name), ".zip")
									ui.Row().Style(
										s.Height(30), s.Padding(0, 9), s.Gap(7), s.Radius(6),
										s.BorderWidth(1), s.Align(s.Center), s.AlignSelf(s.Stretch),
										s.Cursor(s.CursorPointer),
										s.Dynamic(func() s.Attr {
											if c.shareSelectedFiles.Has(f.ID) {
												return s.Of(s.Background(pal.accentBg), s.BorderColor(pal.accentBorder))
											}
											if isWrapperZip {
												return s.Of(s.Background(pal.toolbar), s.BorderColor(pal.border))
											}
											return s.Of(s.Background(pal.canvas), s.BorderColor(pal.border))
										}),
									).OnClick(func() {
										c.shareSelectedFiles.Toggle(f.ID)
									}).Children(func() {
										ui.Row().Style(
											s.Width(14), s.Height(14), s.Radius(3), s.BorderWidth(1),
											s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
											s.Dynamic(func() s.Attr {
												if c.shareSelectedFiles.Has(f.ID) {
													return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
												}
												return s.Of(s.Background(pal.canvas), s.BorderColor(pal.borderStrong))
											}),
										).Children(func() {
											ui.Show(func() bool { return c.shareSelectedFiles.Has(f.ID) }, func() {
												ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
											})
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
											badgeFg, badgeBg = pal.emerald, pal.emeraldBg
										case "DOCX", "DOC":
											badgeFg, badgeBg = pal.cobalt, pal.cobaltBg
										case "PPTX", "PPT":
											badgeFg, badgeBg = pal.amber, pal.amberBg
										case "PDF":
											badgeFg, badgeBg = pal.crimson, pal.crimsonBg
										case "ZIP":
											badgeFg, badgeBg = pal.amber, pal.amberBg
										}
										ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(3), s.Background(badgeBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
											ui.Text(ext).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(badgeFg), s.NoWrap(true))
										})
										ui.Text(f.Name).Style(
											s.FontSize(12), s.FontWeight(s.Medium), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
											s.Dynamic(func() s.Attr {
												if isWrapperZip && !c.shareSelectedFiles.Has(f.ID) {
													return s.TextColor(pal.inkMuted)
												}
												return s.TextColor(pal.inkPrimary)
											}),
										)
										if f.FromArchive {
											ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.emeraldBg), s.BorderWidth(1), s.BorderColor(pal.emeraldBorder), s.Align(s.Center), s.NoShrink(true)).Children(func() {
												ui.Text("已解压").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
											})
										} else if isWrapperZip {
											ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
												ui.Text("原始压缩包").Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
											})
										}
										ui.Text(wd.FormatBytes(f.Size)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))
									})
								}
							})
						})
					}

					if item.HasTextContent() {
						previewStr := item.Text
						if previewStr == "" {
							previewStr = item.URL
						}
						ui.Column().Style(
							s.Gap(5), s.Padding(7, 9), s.Radius(6),
							s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Cursor(s.CursorPointer)).
								OnClick(func() {
									c.shareSaveTextNote.Set(!c.shareSaveTextNote.Peek())
								}).Children(func() {
								ui.Row().Style(
									s.Width(14), s.Height(14), s.Radius(3), s.BorderWidth(1),
									s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
									s.Dynamic(func() s.Attr {
										if c.shareSaveTextNote.Get() {
											return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
										}
										return s.Of(s.Background(pal.canvas), s.BorderColor(pal.borderStrong))
									}),
								).Children(func() {
									ui.Show(c.shareSaveTextNote, func() {
										ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
									})
								})
								ui.Text("保存文字 / 链接为 Markdown 文档").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
								if item.ExtractedFromZip {
									ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.emeraldBg), s.BorderWidth(1), s.BorderColor(pal.emeraldBorder), s.Align(s.Center), s.NoShrink(true)).Children(func() {
										ui.Text("已自动提取压缩包聊天记录").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
									})
								}
							})
							ui.Text(clipText(strings.ReplaceAll(previewStr, "\n", " "), 100)).
								Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							ui.Show(c.shareSaveTextNote, func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
									ui.Text("文件名").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoShrink(true))
									ui.TextInput(c.shareNoteFilename).
										Placeholder("输入 .md 文件名").
										Style(s.Grow(1), s.Height(26), s.FontSize(12))
								})
							})
						})
					}
				})
			})

			// 4. Target Workspace selector or onboarding prompt
			ui.Show(func() bool { return len(workspacesMemo.Get()) == 0 }, func() {
				ui.Column().Style(s.Padding(24, 18), s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("尚未挂载任何工作文档目录，请先挂载一个工作区文件夹").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
					wdButton("+ 选择工作文件夹", true, c.pickAndMountWorkspace)
				})
			}, func() {
				ui.Show(func() bool { return len(workspacesMemo.Get()) > 1 }, func() {
					ui.Dynamic(func() {
						wsList := workspacesMemo.Get()
						ui.Row().Style(
							s.Padding(8, 18), s.Gap(6), s.Wrap(true), s.Align(s.Center),
							s.Background(pal.canvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border),
							s.NoShrink(true), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Text("目标工作区：").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.NoWrap(true))
							for _, ws := range wsList {
								ws := ws
								chipPill(ws.Name, func() bool { return c.shareTargetWS.Get() == ws.ID }, func() {
									c.shareTargetWS.Set(ws.ID)
									dir := c.activeDirByWS[ws.ID]
									c.shareTargetDir.Set(dir)
									c.initShareModalExpansion(ws.ID, dir)
								})
							}
						})
					})
				})

				// 5. Search bar + Quick New Subfolder button
				ui.Row().Style(s.Padding(9, 18, 8, 18), s.Gap(8), s.Align(s.Center), s.NoShrink(true), s.AlignSelf(s.Stretch)).Children(func() {
					ui.SearchField(c.shareSearch).
						Placeholder("搜索目标目录名称或路径…").
						Style(s.Grow(1), s.Height(28), s.FontSize(12))
					wdButton("+ 新建子目录", false, func() {
						c.shareNewFolderOpen.Set(!c.shareNewFolderOpen.Peek())
						c.shareNewFolderName.Set("")
					}, s.Height(28))
				})

				// Inline New Subfolder creation bar
				ui.Show(c.shareNewFolderOpen, func() {
					createSub := func() {
						wsID := c.shareTargetWS.Peek()
						parent := c.shareTargetDir.Peek()
						name := c.shareNewFolderName.Peek()
						if rel, err := c.deps.Service.CreateFolder(wsID, parent, name); err != nil {
							c.showToast(err.Error())
						} else {
							c.shareModalExpanded.Add(modalRelToKey(parent))
							c.shareTargetDir.Set(rel)
							c.shareNewFolderOpen.Set(false)
							c.shareNewFolderName.Set("")
						}
					}
					ui.Row().Style(
						s.Padding(6, 18, 8, 18), s.Gap(6), s.Align(s.Center),
						s.Background(pal.listBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border),
						s.NoShrink(true), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text(func() string {
							return "在「" + displayDirTarget(c.shareTargetDir.Get()) + "」下新建："
						}).Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
						ui.TextInput(c.shareNewFolderName).
							Placeholder("新文件夹名称").
							OnSubmit(createSub).
							Style(s.Grow(1), s.Height(26), s.FontSize(12))
						wdButton("创建并选中", true, createSub, s.Height(25))
					})
				})

				// 6. Recent quick-pick directory chips
				ui.Show(func() bool { return strings.TrimSpace(c.shareSearch.Get()) == "" }, func() {
					ui.Dynamic(func() {
						recents := c.recentMoveDirsByWS[c.shareTargetWS.Get()]
						if len(recents) == 0 {
							return
						}
						ui.Row().Style(s.Padding(0, 18, 8, 18), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.NoShrink(true), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text("常用目录:").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
							for _, dir := range recents {
								dir := dir
								lbl := displayDirTarget(dir)
								if dir != "" {
									lbl = filepath.Base(dir)
								}
								chipPill(lbl, func() bool { return c.shareTargetDir.Get() == dir }, func() {
									c.shareTargetDir.Set(dir)
								})
							}
						})
					})
				})

				// 7. Virtualized Native ui.Tree
				ui.Box().Style(
					s.Width(s.Fill), s.Height(228), s.Padding(4, 10),
					s.Background(pal.canvas), s.BorderWidth(1, 0, 1, 0), s.BorderColor(pal.border),
					s.Overflow(s.Clip),
				).Children(func() {
					ui.Tree(
						treeRootsMemo,
						func(n *modalDirTreeNode) string { return n.key },
						func(n *modalDirTreeNode) []*modalDirTreeNode { return n.children },
						func(n *modalDirTreeNode, r ui.TreeRow) {
							ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 2), s.Gap(5), s.Align(s.Center)).Children(func() {
								ui.Dynamic(func() {
									isSel := c.shareTargetDir.Get() == n.relPath
									icCol := pal.inkSecondary
									if isSel {
										icCol = pal.accent
									}
									if n.isRoot {
										ui.Icon(lucide.HardDrive()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
									} else if r.Expanded() {
										ui.Icon(lucide.FolderOpen()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
									} else {
										ui.Icon(lucide.Folder()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
									}
								})
								ui.Text(n.displayName).Style(
									s.FontSize(12), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
									s.Dynamic(func() s.Attr {
										if c.shareTargetDir.Get() == n.relPath {
											return s.Of(s.TextColor(pal.accentText), s.FontWeight(s.Semibold))
										}
										return s.Of(s.TextColor(pal.inkPrimary), s.FontWeight(s.Regular))
									}),
								)
								if n.docCount > 0 {
									ui.Text(fmt.Sprintf("%d", n.docCount)).Style(s.Font(mygoui.MonoFont), s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))
								}
							})
						},
					).
						Expanded(c.shareModalExpanded).
						Select(treeSel).
						RowHeight(28).
						Indent(16).
						OnActivate(func(n *modalDirTreeNode) {
							c.shareTargetDir.Set(n.relPath)
							doArchive()
						}).
						Style(s.Width(s.Fill), s.Height(s.Fill))
				})

				// 8. Footer
				ui.Row().Style(
					s.Padding(11, 18), s.Gap(8), s.Align(s.Center),
					s.Background(pal.chrome), s.NoShrink(true), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Text(func() string {
						wsName := ""
						curWS := c.shareTargetWS.Get()
						for _, ws := range workspacesMemo.Get() {
							if ws.ID == curWS {
								wsName = ws.Name
								break
							}
						}
						dest := displayDirTarget(c.shareTargetDir.Get())
						if wsName != "" {
							dest = wsName + " / " + dest
						}
						return "归档至：" + dest
					}).Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))

					ui.ButtonBase().Style(
						s.Height(28), s.Padding(0, 10), s.Radius(5),
						s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder),
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Hover(s.Background(pal.crimsonBg)),
					).OnClick(func() {
						sel := selMemo.Peek()
						if sel.empty {
							return
						}
						_ = c.deps.Service.DismissShareItem(sel.item.ID)
						remaining := c.deps.Service.PendingShareItems()
						if len(remaining) > 0 {
							c.selectShareModalItem(remaining[0])
						} else {
							c.closeShareArchiveModal()
						}
						c.showToast("已放弃该转发记录")
					}).Children(func() {
						ui.Text("放弃").Style(s.FontSize(12), s.TextColor(pal.crimson), s.NoWrap(true))
					})

					wdButton("稍后处理", false, c.closeShareArchiveModal, s.Height(28))

					wdButtonDyn(
						func() string { return "归档到此目录" },
						func() bool { return true },
						func() bool { return !canArchiveFn() },
						doArchive,
						s.Height(28),
					)
				})
			})
		})
	})
}
