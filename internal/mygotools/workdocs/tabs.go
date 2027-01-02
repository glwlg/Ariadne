package workdocsui

import (
	"fmt"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxOpenDocTabs = 48

// openDocInTab activates docID inside the right-pane browser-style tab strip,
// opening a new tab if it is not already open.
func (c *controller) openDocInTab(docID string) {
	if docID == "" {
		return
	}
	c.closedAllTabs.Set(false)
	c.selectedDocID.Set(docID)
	c.inspectedToken.Set("")
	c.overflowOpen.Set(false)
	c.entitiesPopoverOpen.Set(false)
	c.tabMenuOpen.Set(false)
	c.forceTextPreviewDocID.Set("")

	tabs := c.openTabs.Peek()
	if c.findTabIndex(docID) < 0 {
		next := append(append([]string(nil), tabs...), docID)
		next = c.enforceTabLimit(next, docID)
		c.openTabs.Set(next)
	}
	c.persistUIState()
}

func (c *controller) findTabIndex(docID string) int {
	for i, id := range c.openTabs.Peek() {
		if id == docID {
			return i
		}
	}
	return -1
}

func (c *controller) enforceTabLimit(tabs []string, keepID string) []string {
	for len(tabs) > maxOpenDocTabs {
		dropIdx := -1
		for i, id := range tabs {
			if id != keepID && !c.pinnedTabs.PeekHas(id) {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			break
		}
		tabs = append(tabs[:dropIdx], tabs[dropIdx+1:]...)
	}
	return tabs
}

func (c *controller) replaceTabID(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	if c.pinnedTabs.PeekHas(oldID) {
		c.pinnedTabs.Delete(oldID)
		c.pinnedTabs.Add(newID)
	}
	tabs := append([]string(nil), c.openTabs.Peek()...)
	replaced := false
	for i, id := range tabs {
		if id == oldID {
			tabs[i] = newID
			replaced = true
			break
		}
	}
	if !replaced {
		c.openDocInTab(newID)
		return
	}
	c.openTabs.Set(tabs)
	if c.selectedDocID.Peek() == oldID {
		c.selectedDocID.Set(newID)
	}
	c.persistUIState()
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
		c.tabsByWorkspace[prevWS] = append([]string(nil), c.openTabs.Peek()...)
		expKeys := c.expandedDirs.PeekKeys()
		expCopy := make(map[string]bool, len(expKeys))
		for _, k := range expKeys {
			if k != "" {
				expCopy[k] = true
			}
		}
		c.expandedDirsByWS[prevWS] = expCopy
		c.activeDirByWS[prevWS] = c.activeDirRel.Peek()
		c.activeDocByWS[prevWS] = c.selectedDocID.Peek()
	}
	if nextWS != "" {
		c.loadWorkspaceUIState(nextWS)
	} else {
		c.openTabs.Set(nil)
		c.expandedDirs.Clear()
		c.activeDirRel.Set("")
		c.selectedDocID.Set("")
	}
	c.tabMenuOpen.Set(false)
}

func (c *controller) closeTab(docID string) {
	idx := c.findTabIndex(docID)
	if idx < 0 {
		return
	}
	if c.pinnedTabs.PeekHas(docID) {
		c.showToast("该标签已固定，右键取消固定后即可关闭")
		return
	}
	tabs := append([]string(nil), c.openTabs.Peek()...)
	tabs = append(tabs[:idx], tabs[idx+1:]...)
	c.tabMenuOpen.Set(false)
	if c.selectedDocID.Peek() == docID {
		if len(tabs) == 0 {
			c.closedAllTabs.Set(true)
			c.selectedDocID.Set("")
		} else {
			nextIdx := idx
			if nextIdx >= len(tabs) {
				nextIdx = len(tabs) - 1
			}
			c.selectedDocID.Set(tabs[nextIdx])
			c.inspectedToken.Set("")
			c.forceTextPreviewDocID.Set("")
		}
	}
	c.openTabs.Set(tabs)
	c.persistUIState()
}

func (c *controller) closeActiveTab() {
	if id := c.selectedDocID.Peek(); id != "" {
		c.closeTab(id)
	}
}

func (c *controller) closeOtherTabs(keepID string) {
	if keepID == "" {
		return
	}
	var kept []string
	closed := 0
	for _, id := range c.openTabs.Peek() {
		if id == keepID || c.pinnedTabs.PeekHas(id) {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.openTabs.Set(kept)
	c.selectedDocID.Set(keepID)
	c.closedAllTabs.Set(len(kept) == 0)
	c.tabMenuOpen.Set(false)
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭其他 %d 个标签", closed))
	}
}

func (c *controller) closeTabsToRight(anchorID string) {
	tabs := c.openTabs.Peek()
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return
	}
	kept := append([]string(nil), tabs[:idx+1]...)
	closed := 0
	for _, id := range tabs[idx+1:] {
		if c.pinnedTabs.PeekHas(id) {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.openTabs.Set(kept)
	if c.findTabIndex(c.selectedDocID.Peek()) < 0 {
		c.selectedDocID.Set(anchorID)
	}
	c.tabMenuOpen.Set(false)
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭右侧 %d 个标签", closed))
	}
}

func (c *controller) closeTabsToLeft(anchorID string) {
	tabs := c.openTabs.Peek()
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return
	}
	var kept []string
	closed := 0
	for _, id := range tabs[:idx] {
		if c.pinnedTabs.PeekHas(id) {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	kept = append(kept, tabs[idx:]...)
	c.openTabs.Set(kept)
	if c.findTabIndex(c.selectedDocID.Peek()) < 0 {
		c.selectedDocID.Set(anchorID)
	}
	c.tabMenuOpen.Set(false)
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭左侧 %d 个标签", closed))
	}
}

func (c *controller) closeAllTabs() {
	var kept []string
	closed := 0
	for _, id := range c.openTabs.Peek() {
		if c.pinnedTabs.PeekHas(id) {
			kept = append(kept, id)
		} else {
			closed++
		}
	}
	c.tabMenuOpen.Set(false)
	if len(kept) == 0 {
		c.closedAllTabs.Set(true)
		c.selectedDocID.Set("")
	} else if c.findTabIndex(c.selectedDocID.Peek()) < 0 {
		c.selectedDocID.Set(kept[0])
	}
	c.openTabs.Set(kept)
	c.persistUIState()
	if closed > 0 {
		c.showToast(fmt.Sprintf("已关闭 %d 个标签", closed))
	}
}

func (c *controller) togglePinTab(docID string) {
	if docID == "" {
		return
	}
	c.pinnedTabs.Toggle(docID)
	// Keep pinned tabs neatly grouped on the left, preserving relative order.
	var pinned, unpinned []string
	for _, id := range c.openTabs.Peek() {
		if c.pinnedTabs.PeekHas(id) {
			pinned = append(pinned, id)
		} else {
			unpinned = append(unpinned, id)
		}
	}
	c.openTabs.Set(append(pinned, unpinned...))
	c.persistUIState()
}

func (c *controller) cycleOpenTab(delta int) {
	tabs := c.openTabs.Peek()
	if len(tabs) < 2 {
		return
	}
	idx := c.findTabIndex(c.selectedDocID.Peek())
	if idx < 0 {
		idx = 0
	}
	next := (idx + delta) % len(tabs)
	if next < 0 {
		next += len(tabs)
	}
	c.openDocInTab(tabs[next])
}

func (c *controller) countClosableOther(keepID string) int {
	n := 0
	for _, id := range c.openTabs.Peek() {
		if id != keepID && !c.pinnedTabs.PeekHas(id) {
			n++
		}
	}
	return n
}

func (c *controller) countClosableRight(anchorID string) int {
	tabs := c.openTabs.Peek()
	idx := c.findTabIndex(anchorID)
	if idx < 0 {
		return 0
	}
	n := 0
	for _, id := range tabs[idx+1:] {
		if !c.pinnedTabs.PeekHas(id) {
			n++
		}
	}
	return n
}

func (c *controller) countClosableLeft(anchorID string) int {
	tabs := c.openTabs.Peek()
	idx := c.findTabIndex(anchorID)
	if idx <= 0 {
		return 0
	}
	n := 0
	for _, id := range tabs[:idx] {
		if !c.pinnedTabs.PeekHas(id) {
			n++
		}
	}
	return n
}

func (c *controller) countClosableAll() int {
	n := 0
	for _, id := range c.openTabs.Peek() {
		if !c.pinnedTabs.PeekHas(id) {
			n++
		}
	}
	return n
}

func (c *controller) attachTabContextMenu(el ui.Element, d wd.Document) {
	el.ContextMenu(func(m *ui.Menu) {
		pinned := c.pinnedTabs.PeekHas(d.ID)
		m.Item("关闭当前标签 (Ctrl+W)").Disabled(pinned).OnClick(func() {
			c.closeTab(d.ID)
		})
		m.Item("关闭其他标签").Disabled(c.countClosableOther(d.ID) == 0).OnClick(func() {
			c.closeOtherTabs(d.ID)
		})
		m.Item("关闭右侧标签").Disabled(c.countClosableRight(d.ID) == 0).OnClick(func() {
			c.closeTabsToRight(d.ID)
		})
		m.Item("关闭左侧标签").Disabled(c.countClosableLeft(d.ID) == 0).OnClick(func() {
			c.closeTabsToLeft(d.ID)
		})
		m.Item("关闭全部标签").Disabled(c.countClosableAll() == 0).OnClick(func() {
			c.closeAllTabs()
		})
		m.Separator()
		pinLabel := "固定标签"
		if pinned {
			pinLabel = "取消固定标签"
		}
		m.Item(pinLabel).OnClick(func() {
			c.togglePinTab(d.ID)
		})
		m.Item("复制本地路径").OnClick(func() {
			c.copyText(d.FullPath, "已复制文件路径")
		})
		m.Item("在资源管理器中定位").OnClick(func() {
			if c.deps.RevealInExplorer != nil {
				_ = c.deps.RevealInExplorer(d.FullPath)
			}
		})
	})
}

// renderDocTabBar renders the browser-style document tab strip using mygo 1.0's
// native ui.TabsBase with horizontal wheel scroll, middle-click close, drag-reorder,
// right-click batch close menu, and a persistent right-edge tab manager popover.
func (c *controller) renderDocTabBar() {
	syncedTabsMemo := ui.NewMemoFunc(func() []wd.Document {
		if c.deps.Service == nil {
			return nil
		}
		_ = c.svcRev.Get()
		wsID := c.activeWorkspaceID.Get()
		rawIDs := c.openTabs.Get()
		selID := c.selectedDocID.Get()
		closedAll := c.closedAllTabs.Get()

		seen := make(map[string]bool, len(rawIDs)+1)
		docs := make([]wd.Document, 0, len(rawIDs)+1)
		for _, id := range rawIDs {
			if seen[id] {
				continue
			}
			if d, ok := c.deps.Service.GetDocument(id); ok && d.WorkspaceID == wsID {
				seen[id] = true
				docs = append(docs, d)
			}
		}
		if !closedAll && selID != "" && !seen[selID] {
			if d, ok := c.deps.Service.GetDocument(selID); ok && d.WorkspaceID == wsID {
				docs = append(docs, d)
			}
		}
		return docs
	}, nil)

	activeTabIdx := ui.NewSignal(0)

	// Keep activeTabIdx in sync with selectedDocID and tab list.
	ui.Watch(func() int {
		tabs := syncedTabsMemo.Get()
		selID := c.selectedDocID.Get()
		for i, td := range tabs {
			if td.ID == selID {
				return i
			}
		}
		return 0
	}, func(idx, _ int) {
		if activeTabIdx.Peek() != idx {
			activeTabIdx.Set(idx)
		}
	})

	// When user selects a tab via ui.TabsBase (click or arrow keys), switch active document.
	ui.Watch(activeTabIdx.Get, func(idx, _ int) {
		if c.closedAllTabs.Peek() {
			return
		}
		tabs := syncedTabsMemo.Peek()
		if idx >= 0 && idx < len(tabs) && tabs[idx].ID != c.selectedDocID.Peek() {
			c.openDocInTab(tabs[idx].ID)
		}
	})

	hasTabs := ui.NewMemo(func() bool { return len(syncedTabsMemo.Get()) > 0 })
	ui.Show(hasTabs, func() {
		tabScroll := ui.NewScrollState()
		bar := ui.Row().Style(
			s.Height(34), s.Padding(4, 8, 0, 8), s.Gap(4),
			s.Align(s.Stretch), s.Background(pal.chrome),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		)

		bar.OnScroll(func(ev ui.ScrollEvent) bool {
			if ev.Mods&ui.Ctrl != 0 {
				return false
			}
			delta := ev.DX
			if delta == 0 {
				delta = ev.DY
			}
			maxX := tabScroll.MaxX()
			if delta == 0 || maxX <= 0 {
				return false
			}
			nextX := tabScroll.X() + delta
			if nextX < 0 {
				nextX = 0
			}
			if nextX > maxX {
				nextX = maxX
			}
			tabScroll.ScrollTo(nextX, 0)
			return true
		})

		bar.Children(func() {
			tabsParts := ui.TabsBase(activeTabIdx)
			tabsParts.OnClose(func(i int) {
				tabs := syncedTabsMemo.Peek()
				if i >= 0 && i < len(tabs) {
					c.closeTab(tabs[i].ID)
				}
			})
			tabsParts.Reorder(func(from, to int) {
				tabs := syncedTabsMemo.Peek()
				if from < 0 || from >= len(tabs) || to < 0 || to >= len(tabs) || from == to {
					return
				}
				ids := make([]string, len(tabs))
				for i, d := range tabs {
					ids[i] = d.ID
				}
				moved := ids[from]
				ids = append(ids[:from], ids[from+1:]...)
				ids = append(ids[:to], append([]string{moved}, ids[to:]...)...)
				c.openTabs.Set(ids)
				c.persistUIState()
			})

			tabsParts.List.Scrollbars(false).TrackScroll(tabScroll).Style(
				s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
				s.Align(s.Stretch), s.Gap(2),
			).Children(func() {
				ui.For(syncedTabsMemo, func(td wd.Document) string { return td.ID }, func(tabDoc wd.Document) {
					_, kindFg, _ := kindBadgeStyle(tabDoc.Kind)
					isActive := func() bool { return c.selectedDocID.Get() == tabDoc.ID }
					isPinned := func() bool { return c.pinnedTabs.Has(tabDoc.ID) }

					tabEl := tabsParts.Tab().Label(tabDoc.Name).Style(
						s.Height(30), s.Padding(0, 7, 0, 9), s.Gap(6),
						s.Radius(6, 6, 0, 0), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Dynamic(func() s.Attr {
							var attrs []s.Attr
							if isPinned() {
								attrs = append(attrs, s.MinWidth(76), s.MaxWidth(148))
							} else {
								attrs = append(attrs, s.MinWidth(104), s.MaxWidth(206))
							}
							if isActive() {
								attrs = append(attrs, s.Background(pal.canvas), s.BorderWidth(1, 1, 0, 1), s.BorderColor(pal.border))
							} else {
								attrs = append(attrs, s.Background(pal.chrome), s.Hover(s.Background(pal.hover)))
							}
							return s.Of(attrs...)
						}),
					)
					// Middle-click closes unpinned tabs just like a web browser.
					tabEl.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 2 {
							c.closeTab(tabDoc.ID)
						}
					})
					c.attachTabContextMenu(tabEl, tabDoc)

					tabEl.Children(func() {
						ui.Show(isActive, func() {
							ui.Box().PassThrough(true).Style(
								s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(2), s.Background(pal.accent),
							)
						})
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(kindFg), s.NoShrink(true))
						ui.Text(tabDoc.Name).Style(
							s.FontSize(12), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
								}
								return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
							}),
						)

						ui.Show(isPinned, func() {
							ui.ButtonBase().Tooltip("取消固定标签").Style(
								s.Width(16), s.Height(16), s.Radius(3),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.Hover(s.Background(pal.selected)),
							).OnClick(func() {
								c.togglePinTab(tabDoc.ID)
							}).Children(func() {
								ui.Icon(lucide.Pin()).Style(s.Width(10), s.Height(10), s.TextColor(pal.accent))
							})
						}, func() {
							ui.ButtonBase().Tooltip("关闭标签").Style(
								s.Width(16), s.Height(16), s.Radius(3),
								s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.TextColor(pal.inkMuted),
								s.Hover(s.Background(pal.selected), s.TextColor(pal.inkPrimary)),
							).OnClick(func() {
								c.closeTab(tabDoc.ID)
							}).Children(func() {
								ui.Icon(lucide.X()).Style(s.Width(10.5), s.Height(10.5))
							})
						})
					})
				})
			})

			// Right-edge persistent Tab Manager & Batch-Close button
			ui.Row().Style(s.Align(s.Center), s.Padding(0, 0, 3, 2), s.Gap(3), s.NoShrink(true)).Children(func() {
				mgrBtn := ui.Row().Tooltip("管理已打开标签页").Style(
					s.Height(24), s.Padding(0, 7), s.Gap(4), s.Radius(5),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						if c.tabMenuOpen.Get() {
							return s.Background(pal.subtle)
						}
						return s.Hover(s.Background(pal.subtle))
					}),
				).OnClick(func() {
					c.tabMenuOpen.Set(!c.tabMenuOpen.Peek())
				})
				mgrBtn.Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("%d", len(syncedTabsMemo.Get()))
					}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
					ui.Icon(lucide.ChevronDown()).Style(s.Width(11), s.Height(11), s.TextColor(pal.inkMuted))
				})

				ui.PopoverBase(mgrBtn, c.tabMenuOpen, func(panel ui.Element) {
					panel.Style(
						s.Width(256), s.Padding(6), s.Radius(7),
						s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(15, 23, 42, 0.12)}),
						mygoui.PopupMotion(true),
					)
					panel.Children(func() {
						ui.Dynamic(func() {
							tabs := syncedTabsMemo.Get()
							anchor := c.selectedDocID.Get()
							ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
								batchRow := func(label string, icon *ui.SVG, disabled bool, danger bool, onClick func()) {
									fg := pal.inkPrimary
									if danger {
										fg = pal.crimson
									}
									if disabled {
										fg = pal.inkMuted
									}
									attrs := []s.Attr{
										s.Height(28), s.Padding(0, 8), s.Gap(7), s.Radius(4),
										s.Align(s.Center), s.AlignSelf(s.Stretch),
									}
									if !disabled {
										attrs = append(attrs, s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.subtle)))
									}
									r := ui.Row().Style(attrs...)
									if !disabled && onClick != nil {
										r.OnClick(onClick)
									}
									r.Children(func() {
										ui.Icon(icon).Style(s.Width(12.5), s.Height(12.5), s.TextColor(fg))
										ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.NoWrap(true))
									})
								}

								batchRow("关闭其他标签", lucide.XCircle(), c.countClosableOther(anchor) == 0, false, func() {
									c.closeOtherTabs(anchor)
								})
								batchRow("关闭右侧标签", lucide.ArrowRightToLine(), c.countClosableRight(anchor) == 0, false, func() {
									c.closeTabsToRight(anchor)
								})
								batchRow("关闭左侧标签", lucide.ArrowLeftToLine(), c.countClosableLeft(anchor) == 0, false, func() {
									c.closeTabsToLeft(anchor)
								})
								batchRow("关闭全部未固定标签", lucide.Trash2(), c.countClosableAll() == 0, true, func() {
									c.closeAllTabs()
								})

								ui.Box().Style(s.Height(1), s.AlignSelf(s.Stretch), s.Background(pal.border), s.Margin(3, 0))
								ui.Text(fmt.Sprintf("已打开标签 (%d)", len(tabs))).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Padding(2, 8))

								ui.ScrollView().Style(s.MaxHeight(220), s.AlignSelf(s.Stretch)).Children(func() {
									ui.Column().Style(s.Gap(2), s.AlignSelf(s.Stretch)).Children(func() {
										for _, td := range tabs {
											td := td
											isAct := td.ID == anchor
											_, dotCol, _ := kindBadgeStyle(td.Kind)
											rAttrs := []s.Attr{
												s.Height(27), s.Padding(0, 7), s.Gap(6), s.Radius(4),
												s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
											}
											if isAct {
												rAttrs = append(rAttrs, s.Background(pal.selected))
											} else {
												rAttrs = append(rAttrs, s.Hover(s.Background(pal.subtle)))
											}
											ui.Row().Style(rAttrs...).OnClick(func() {
												c.openDocInTab(td.ID)
											}).Children(func() {
												ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
												fw := s.Regular
												if isAct {
													fw = s.Semibold
												}
												ui.Text(td.Name).Style(s.FontSize(12), s.FontWeight(fw), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
												ui.Show(func() bool { return c.pinnedTabs.Has(td.ID) }, func() {
													ui.Icon(lucide.Pin()).Style(s.Width(10.5), s.Height(10.5), s.TextColor(pal.accent), s.NoShrink(true))
												}, func() {
													ui.ButtonBase().Style(
														s.Width(18), s.Height(18), s.Radius(3),
														s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
														s.Hover(s.Background(pal.hover)),
													).OnClick(func() {
														c.closeTab(td.ID)
													}).Children(func() {
														ui.Icon(lucide.X()).Style(s.Width(10.5), s.Height(10.5), s.TextColor(pal.inkMuted))
													})
												})
											})
										}
									})
								})
							})
						})
					})
				}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4, SwallowOutside: true})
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
