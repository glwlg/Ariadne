package workdocsui

import (
	"fmt"
	"strings"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

const maxOpenDocTabs = 48

// openDocInTab activates docID inside the right-pane browser-style tab strip,
// opening a new tab if it is not already open.
func (c *controller) openDocInTab(docID string) {
	if docID == "" {
		return
	}
	c.closedAllTabs = false
	c.selectedDocID = docID
	c.inspectedToken = ""
	c.overflowOpen = false
	c.entitiesPopoverOpen = false
	c.tabMenuOpen = false
	c.forceTextPreviewDocID = ""

	if c.findTabIndex(docID) < 0 {
		c.openTabs = append(c.openTabs, docID)
		c.enforceTabLimitLocked(docID)
		c.tabRev++
	}
	c.persistUIState()
	c.invalidate()
}

func (c *controller) findTabIndex(docID string) int {
	for i, id := range c.openTabs {
		if id == docID {
			return i
		}
	}
	return -1
}

func (c *controller) enforceTabLimitLocked(keepID string) {
	for len(c.openTabs) > maxOpenDocTabs {
		dropIdx := -1
		for i, id := range c.openTabs {
			if id != keepID && !c.pinnedTabs[id] {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			break
		}
		c.openTabs = append(c.openTabs[:dropIdx], c.openTabs[dropIdx+1:]...)
	}
}

func (c *controller) replaceTabID(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	wasPinned := c.pinnedTabs[oldID]
	if wasPinned {
		delete(c.pinnedTabs, oldID)
		c.pinnedTabs[newID] = true
	}
	replaced := false
	for i, id := range c.openTabs {
		if id == oldID {
			c.openTabs[i] = newID
			replaced = true
			break
		}
	}
	if !replaced {
		c.openDocInTab(newID)
		return
	}
	if c.selectedDocID == oldID {
		c.selectedDocID = newID
	}
	c.tabRev++
	c.persistUIState()
	c.invalidate()
}

func (c *controller) switchWorkspaceTabs(prevWS, nextWS string) {
	if prevWS == nextWS {
		return
	}
	if c.tabsByWorkspace == nil {
		c.tabsByWorkspace = make(map[string][]string)
	}
	if c.expandedDirsByWS == nil {
		c.expandedDirsByWS = make(map[string]map[string]bool)
	}
	if c.activeDirByWS == nil {
		c.activeDirByWS = make(map[string]string)
	}
	if c.activeDocByWS == nil {
		c.activeDocByWS = make(map[string]string)
	}
	if prevWS != "" {
		c.tabsByWorkspace[prevWS] = append([]string(nil), c.openTabs...)
		expCopy := make(map[string]bool, len(c.expandedDirs))
		for k, v := range c.expandedDirs {
			if v {
				expCopy[k] = true
			}
		}
		c.expandedDirsByWS[prevWS] = expCopy
		c.activeDirByWS[prevWS] = c.activeDirRel
		c.activeDocByWS[prevWS] = c.selectedDocID
	}
	if nextWS != "" {
		c.loadWorkspaceUIState(nextWS)
	} else {
		c.openTabs = nil
		c.expandedDirs = make(map[string]bool)
		c.activeDirRel = ""
		c.selectedDocID = ""
		c.expandRev++
		c.tabRev++
	}
	c.tabScroll = ui.ScrollState{}
	c.tabMenuOpen = false
}

func (c *controller) closeTab(docID string) {
	idx := c.findTabIndex(docID)
	if idx < 0 {
		return
	}
	if c.pinnedTabs[docID] {
		c.showToast("该标签已固定，右键取消固定后即可关闭")
		return
	}
	c.openTabs = append(c.openTabs[:idx], c.openTabs[idx+1:]...)
	c.tabRev++
	c.tabMenuOpen = false

	if c.selectedDocID == docID {
		if len(c.openTabs) == 0 {
			c.selectedDocID = ""
			c.closedAllTabs = true
		} else {
			nextIdx := idx
			if nextIdx >= len(c.openTabs) {
				nextIdx = len(c.openTabs) - 1
			}
			c.selectedDocID = c.openTabs[nextIdx]
			c.inspectedToken = ""
			c.forceTextPreviewDocID = ""
		}
	}
	c.persistUIState()
	c.invalidate()
}

func (c *controller) closeActiveTab() {
	if c.selectedDocID == "" {
		return
	}
	c.closeTab(c.selectedDocID)
}

func (c *controller) closeOtherTabs(keepID string) {
	if keepID == "" {
		return
	}
	var kept []string
	closed := 0
	for _, id := range c.openTabs {
		if id == keepID || c.pinnedTabs[id] {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.openTabs = kept
	c.selectedDocID = keepID
	c.closedAllTabs = len(kept) == 0
	c.tabMenuOpen = false
	c.tabRev++
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭其他 %d 个标签", closed))
	} else {
		c.invalidate()
	}
}

func (c *controller) closeTabsToRight(anchorID string) {
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return
	}
	kept := append([]string(nil), c.openTabs[:idx+1]...)
	closed := 0
	for _, id := range c.openTabs[idx+1:] {
		if c.pinnedTabs[id] {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.openTabs = kept
	if c.findTabIndex(c.selectedDocID) < 0 {
		c.selectedDocID = anchorID
	}
	c.tabMenuOpen = false
	c.tabRev++
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭右侧 %d 个标签", closed))
	} else {
		c.invalidate()
	}
}

func (c *controller) closeTabsToLeft(anchorID string) {
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return
	}
	var kept []string
	closed := 0
	for _, id := range c.openTabs[:idx] {
		if c.pinnedTabs[id] {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	kept = append(kept, c.openTabs[idx:]...)
	c.openTabs = kept
	if c.findTabIndex(c.selectedDocID) < 0 {
		c.selectedDocID = anchorID
	}
	c.tabMenuOpen = false
	c.tabRev++
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭左侧 %d 个标签", closed))
	} else {
		c.invalidate()
	}
}

func (c *controller) closeAllTabs() {
	var kept []string
	closed := 0
	for _, id := range c.openTabs {
		if c.pinnedTabs[id] {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.openTabs = kept
	c.tabMenuOpen = false
	c.tabRev++
	if len(kept) == 0 {
		c.selectedDocID = ""
		c.closedAllTabs = true
	} else if c.findTabIndex(c.selectedDocID) < 0 {
		c.selectedDocID = kept[0]
	}
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭 %d 个标签", closed))
	} else {
		c.invalidate()
	}
}

func (c *controller) togglePinTab(docID string) {
	if docID == "" {
		return
	}
	if c.pinnedTabs == nil {
		c.pinnedTabs = make(map[string]bool)
	}
	if c.pinnedTabs[docID] {
		delete(c.pinnedTabs, docID)
	} else {
		c.pinnedTabs[docID] = true
	}
	// Keep pinned tabs neatly grouped on the left, preserving relative order.
	var pinned, unpinned []string
	for _, id := range c.openTabs {
		if c.pinnedTabs[id] {
			pinned = append(pinned, id)
		} else {
			unpinned = append(unpinned, id)
		}
	}
	c.openTabs = append(pinned, unpinned...)
	c.tabRev++
	c.persistUIState()
	c.invalidate()
}

func (c *controller) cycleOpenTab(delta int) {
	if len(c.openTabs) < 2 {
		return
	}
	idx := c.findTabIndex(c.selectedDocID)
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta) % len(c.openTabs)
	if next < 0 {
		next += len(c.openTabs)
	}
	c.openDocInTab(c.openTabs[next])
}

func (c *controller) countClosableOther(keepID string) int {
	n := 0
	for _, id := range c.openTabs {
		if id != keepID && !c.pinnedTabs[id] {
			n++
		}
	}
	return n
}

func (c *controller) countClosableRight(anchorID string) int {
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return 0
	}
	n := 0
	for _, id := range c.openTabs[idx+1:] {
		if !c.pinnedTabs[id] {
			n++
		}
	}
	return n
}

func (c *controller) countClosableLeft(anchorID string) int {
	idx := c.findTabIndex(anchorID)
	if idx <= 0 {
		return 0
	}
	n := 0
	for _, id := range c.openTabs[:idx] {
		if !c.pinnedTabs[id] {
			n++
		}
	}
	return n
}

func (c *controller) countClosableAll() int {
	n := 0
	for _, id := range c.openTabs {
		if !c.pinnedTabs[id] {
			n++
		}
	}
	return n
}

// ensureSyncedTabs prunes deleted/excluded docs from openTabs, ensures the active
// selectedDocID is present as a tab, and caches tab document metadata for O(1) rendering.
func (c *controller) ensureSyncedTabs(rev uint64) []wd.Document {
	if c.deps.Service == nil {
		return nil
	}
	if !c.closedAllTabs && c.selectedDocID != "" && c.findTabIndex(c.selectedDocID) < 0 {
		c.openTabs = append(c.openTabs, c.selectedDocID)
		c.enforceTabLimitLocked(c.selectedDocID)
		c.tabRev++
	}
	if c.tabDocsCacheRev == rev && c.tabDocsCacheTabRev == c.tabRev && c.tabDocsCacheWS == c.activeWorkspaceID {
		return c.cachedTabDocs
	}

	var validIDs []string
	var docs []wd.Document
	seen := make(map[string]bool, len(c.openTabs))
	for _, id := range c.openTabs {
		if seen[id] {
			continue
		}
		if d, ok := c.deps.Service.GetDocument(id); ok && d.WorkspaceID == c.activeWorkspaceID {
			seen[id] = true
			validIDs = append(validIDs, id)
			docs = append(docs, d)
		}
	}
	c.openTabs = validIDs
	c.cachedTabDocs = docs
	c.tabDocsCacheRev = rev
	c.tabDocsCacheTabRev = c.tabRev
	c.tabDocsCacheWS = c.activeWorkspaceID
	return docs
}

func (c *controller) attachTabContextMenu(el ui.Element, d wd.Document) {
	el.ContextMenu(func(m *ui.Menu) {
		pinned := c.pinnedTabs[d.ID]
		if m.Item("关闭当前标签 (Ctrl+W)").Disabled(pinned).Chosen() {
			c.closeTab(d.ID)
		}
		if m.Item("关闭其他标签").Disabled(c.countClosableOther(d.ID) == 0).Chosen() {
			c.closeOtherTabs(d.ID)
		}
		if m.Item("关闭右侧标签").Disabled(c.countClosableRight(d.ID) == 0).Chosen() {
			c.closeTabsToRight(d.ID)
		}
		if m.Item("关闭左侧标签").Disabled(c.countClosableLeft(d.ID) == 0).Chosen() {
			c.closeTabsToLeft(d.ID)
		}
		if m.Item("关闭全部标签").Disabled(c.countClosableAll() == 0).Chosen() {
			c.closeAllTabs()
		}
		m.Separator()
		pinLabel := "固定标签"
		if pinned {
			pinLabel = "取消固定标签"
		}
		if m.Item(pinLabel).Chosen() {
			c.togglePinTab(d.ID)
		}
		if m.Item("复制本地路径").Chosen() {
			c.copyText(d.FullPath, "已复制文件路径")
		}
		if m.Item("在资源管理器中定位").Chosen() {
			if c.deps.RevealInExplorer != nil {
				_ = c.deps.RevealInExplorer(d.FullPath)
			}
		}
	})
}

// renderDocTabBar renders the browser-style document tab strip at the top of the
// right preview pane, complete with horizontal wheel scroll, middle-click close,
// right-click batch close menu, and a persistent right-edge tab manager dropdown.
func (c *controller) renderDocTabBar(ctx *ui.Context, rev uint64) {
	tabs := c.ensureSyncedTabs(rev)
	if len(tabs) == 0 {
		return
	}

	bar := ui.Row(ctx.Key("wd-doc-tabbar")).
		Height(34).
		Padding(4, 8, 0, 8).
		Gap(4).
		AlignItems(ui.Stretch).
		Background(pal.chrome).
		BorderWidth(0, 0, 1, 0).
		BorderColor(pal.border).
		Shrink(0)

	// Mouse wheel over tab bar smoothly scrolls horizontally when tabs overflow.
	bar.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.Mods&ui.Ctrl != 0 {
			return false
		}
		delta := ev.DX
		if delta == 0 {
			delta = ev.DY
		}
		if delta == 0 || c.tabScroll.MaxX <= 0 {
			return false
		}
		nextX := c.tabScroll.X + delta
		if nextX < 0 {
			nextX = 0
		}
		if nextX > c.tabScroll.MaxX {
			nextX = c.tabScroll.MaxX
		}
		c.tabScroll.X = nextX
		return true
	})

	bar.Children(func() {
		strip := ui.ScrollHorizontal(ctx.Key("wd-tab-strip")).
			Grow(1).
			MinWidth(0).
			FillHeight().
			AlignItems(ui.Stretch).
			Gap(2).
			Scrollbars(false).
			TrackScroll(&c.tabScroll)

		strip.Children(func() {
			for _, tabDoc := range tabs {
				tabDoc := tabDoc
				active := tabDoc.ID == c.selectedDocID
				pinned := c.pinnedTabs[tabDoc.ID]
				_, kindFg, _ := kindBadgeStyle(tabDoc.Kind)

				tabEl := ui.Row(ctx.Key("dtab-"+tabDoc.ID)).
					Height(30).
					Padding(0, 7, 0, 9).
					Gap(6).
					Radius(6, 6, 0, 0).
					AlignItems(ui.Center).
					Cursor(ui.CursorPointer).
					Shrink(0)
				if pinned {
					tabEl.MinWidth(76).MaxWidth(148)
				} else {
					tabEl.MinWidth(104).MaxWidth(206)
				}

				if active {
					tabEl.Background(pal.canvas).
						BorderWidth(1, 1, 0, 1).
						BorderColor(pal.border)
				} else if tabEl.Hovered() {
					tabEl.Background(pal.hover)
				} else {
					tabEl.Background(pal.chrome)
				}

				// Middle-click closes unpinned tabs just like a web browser.
				tabEl.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 2 {
						c.closeTab(tabDoc.ID)
						return true
					}
					return false
				})

				closeClicked := false
				pinClicked := false
				tabEl.Children(func() {
					if active {
						ui.Box(ctx).Absolute().Top(0).Left(0).Right(0).Height(2).Background(pal.accent).PassThrough()
					}
					ui.Box(ctx).Size(6, 6).Radius(3).Background(kindFg).Shrink(0)
					fg := pal.inkSecondary
					fw := 400
					if active {
						fg = pal.inkPrimary
						fw = 600
					}
					ui.Text(ctx, tabDoc.Name).
						FontSize(12).
						FontWeight(fw).
						TextColor(fg).
						Grow(1).
						MinWidth(0).
						SingleLine().
						Ellipsis("…")

					if pinned {
						pBtn := ui.ButtonBase(ctx.Key("dtab-pin-"+tabDoc.ID)).
							Size(16, 16).Radius(3).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if pBtn.Hovered() {
							pBtn.Background(pal.selected)
						}
						pBtn.Children(func() {
							ui.Icon(ctx, lucide.Pin()).Size(10, 10).TextColor(pal.accent)
						})
						if pBtn.Clicked() {
							pinClicked = true
						}
					} else {
						xBtn := ui.ButtonBase(ctx.Key("dtab-x-"+tabDoc.ID)).
							Size(16, 16).Radius(3).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if xBtn.Hovered() {
							xBtn.Background(pal.selected)
						}
						xColor := pal.inkMuted
						if xBtn.Hovered() {
							xColor = pal.inkPrimary
						}
						xBtn.Children(func() {
							ui.Icon(ctx, lucide.X()).Size(10.5, 10.5).TextColor(xColor)
						})
						if xBtn.Clicked() {
							closeClicked = true
						}
					}
				})

				if pinClicked {
					c.togglePinTab(tabDoc.ID)
				} else if closeClicked {
					c.closeTab(tabDoc.ID)
				} else if tabEl.Clicked() && !active {
					c.openDocInTab(tabDoc.ID)
				}
				c.attachTabContextMenu(tabEl, tabDoc)
			}
		})

		// Right-edge persistent Tab Manager & Batch-Close button
		ui.Row(ctx).AlignItems(ui.Center).Padding(0, 0, 3, 2).Gap(3).Shrink(0).Children(func() {
			mgrBtn := ui.Row(ctx.Key("wd-tab-mgr")).
				Height(24).Padding(0, 7).Gap(4).Radius(5).
				Background(pal.canvas).Border(1, pal.border).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if mgrBtn.Hovered() || c.tabMenuOpen {
				mgrBtn.Background(pal.subtle)
			}
			mgrBtn.Children(func() {
				ui.Text(ctx, fmt.Sprintf("%d", len(tabs))).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
				ui.Icon(ctx, lucide.ChevronDown()).Size(11, 11).TextColor(pal.inkMuted)
			})
			if mgrBtn.Clicked() {
				c.tabMenuOpen = !c.tabMenuOpen
				c.invalidate()
			}

			ui.PopoverBase(ctx, mgrBtn, &c.tabMenuOpen, func(panel ui.Element) {
				panel.AttachTo(mgrBtn, ui.AnchorBottomRight, ui.AnchorTopRight).
					Margin(4, 0, 0, 0).Width(256).Padding(6).Radius(7).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 6, 20, 0, ui.RGBA(15, 23, 42, 0.08))
				panel.Children(func() {
					ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
						// Batch close actions
						batchRow := func(key, label string, icon *ui.SVG, disabled bool, danger bool, onClick func()) {
							r := ui.Row(ctx.Key(key)).Height(28).Padding(0, 8).Gap(7).Radius(4).
								AlignItems(ui.Center).AlignSelf(ui.Stretch)
							if !disabled {
								r.Cursor(ui.CursorPointer)
								if r.Hovered() {
									r.Background(pal.subtle)
								}
							}
							fg := pal.inkPrimary
							if danger {
								fg = pal.crimson
							}
							if disabled {
								fg = pal.inkMuted
							}
							r.Children(func() {
								ui.Icon(ctx, icon).Size(12.5, 12.5).TextColor(fg)
								ui.Text(ctx, label).FontSize(12).TextColor(fg).SingleLine()
							})
							if !disabled && r.Clicked() {
								onClick()
							}
						}

						anchor := c.selectedDocID
						batchRow("tm-close-other", "关闭其他标签", lucide.XCircle(), c.countClosableOther(anchor) == 0, false, func() {
							c.closeOtherTabs(anchor)
						})
						batchRow("tm-close-right", "关闭右侧标签", lucide.ArrowRightToLine(), c.countClosableRight(anchor) == 0, false, func() {
							c.closeTabsToRight(anchor)
						})
						batchRow("tm-close-left", "关闭左侧标签", lucide.ArrowLeftToLine(), c.countClosableLeft(anchor) == 0, false, func() {
							c.closeTabsToLeft(anchor)
						})
						batchRow("tm-close-all", "关闭全部未固定标签", lucide.Trash2(), c.countClosableAll() == 0, true, func() {
							c.closeAllTabs()
						})

						ui.Box(ctx).Height(1).AlignSelf(ui.Stretch).Background(pal.border).Margin(3, 0)
						ui.Text(ctx, fmt.Sprintf("已打开标签 (%d)", len(tabs))).FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Padding(2, 8)

						ui.Scroll(ctx).MaxHeight(220).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).Gap(2).AlignSelf(ui.Stretch).Children(func() {
								for _, td := range tabs {
									td := td
									isAct := td.ID == c.selectedDocID
									isPin := c.pinnedTabs[td.ID]
									_, dotCol, _ := kindBadgeStyle(td.Kind)
									r := ui.Row(ctx.Key("tm-jump-"+td.ID)).
										Height(27).Padding(0, 7).Gap(6).Radius(4).
										AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
									if isAct {
										r.Background(pal.selected)
									} else if r.Hovered() {
										r.Background(pal.subtle)
									}
									rmClicked := false
									r.Children(func() {
										ui.Box(ctx).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
										fw := 400
										if isAct {
											fw = 600
										}
										ui.Text(ctx, td.Name).FontSize(12).FontWeight(fw).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
										if isPin {
											ui.Icon(ctx, lucide.Pin()).Size(10.5, 10.5).TextColor(pal.accent).Shrink(0)
										} else {
											xb := ui.ButtonBase(ctx.Key("tm-rm-"+td.ID)).Size(18, 18).Radius(3).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
											if xb.Hovered() {
												xb.Background(pal.hover)
											}
											xb.Children(func() {
												ui.Icon(ctx, lucide.X()).Size(10.5, 10.5).TextColor(pal.inkMuted)
											})
											if xb.Clicked() {
												rmClicked = true
											}
										}
									})
									if rmClicked {
										c.closeTab(td.ID)
									} else if r.Clicked() {
										c.openDocInTab(td.ID)
									}
								}
							})
						})
					})
				})
			})
		})
	})
}

func tabNameSummary(tabs []wd.Document) string {
	names := make([]string, 0, len(tabs))
	for _, t := range tabs {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}
