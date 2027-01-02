package diskradar

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	dr "fancun/internal/diskradar"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

// ---------------------------------------------------------------------------
// Split Workspace: Reactive Memo Treemap Canvas + Category Donut + OutlineTable
// ---------------------------------------------------------------------------

func (c *controller) renderTreemapSplitWorkspace(
	sigs *viewSignals,
	curNodeMemo *ui.Memo[*dr.Node],
	atRootMemo *ui.Memo[bool],
	debouncedFilter *ui.Signal[string],
) {
	ui.Split(
		sigs.splitWidth,
		func() {
			c.renderTreemapCanvas(sigs, curNodeMemo, atRootMemo, debouncedFilter)
		},
		func() {
			c.renderDirectorySidebar(sigs, curNodeMemo, debouncedFilter)
		},
	).
		Second().
		Collapsed(sigs.sidebarCollapsed).
		Limits(ui.SplitLimits{FirstMin: 360, SecondMin: 260, SecondMax: 520}).
		Reset(330).
		Gap(6).
		Label("空间热图与目录结构分隔条").
		Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch))
}

func (c *controller) renderTreemapCanvas(
	sigs *viewSignals,
	curNodeMemo *ui.Memo[*dr.Node],
	atRootMemo *ui.Memo[bool],
	debouncedFilter *ui.Signal[string],
) {
	var canvasBox ui.Element
	canvasBox = ui.Box().Style(
		s.Grow(1),
		s.MinHeight(240),
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Overflow(s.Clip),
		s.Background(s.LightDark(modernCanvasBg(false), modernCanvasBg(true))),
	)

	canvasSize := canvasBox.Size()

	// CRITICAL CPU FIX: ComputeNestedTreemap runs strictly inside this reactive Memo
	// keyed by snapshot rev, root path, filter query, depth/options, and viewport bounds.
	// canvasBox.Draw NEVER calls ComputeNestedTreemap — it only paints cached rects!
	treemapMemo := ui.NewMemoFunc(func() []dr.NestedTreemapRect {
		_ = sigs.resultRev.Get()
		res := sigs.result.Get()
		curNode := curNodeMemo.Get()
		metric := sigs.metric.Get()
		showCloud := sigs.showCloud.Get()
		showFree := sigs.showFreeSpace.Get()
		atRoot := atRootMemo.Get()
		maxDepth := sigs.maxDepth.Get()
		_ = sigs.expandedRev.Get()
		query := strings.TrimSpace(debouncedFilter.Get())
		drives := sigs.drives.Get()
		sz := canvasSize.Get()

		const pad float32 = 8
		innerW := sz.Width - pad*2
		innerH := sz.Height - pad*2
		if res == nil || curNode == nil || innerW <= 4 || innerH <= 4 {
			return nil
		}

		var freeBytes uint64
		if showFree && atRoot {
			normRoot := dr.NormalizePathLower(res.Root)
			for _, d := range drives {
				if dr.NormalizePathLower(d.Path) == normRoot {
					freeBytes = d.FreeBytes
					break
				}
			}
		}

		c.mu.Lock()
		expCopy := make(map[string]int, len(c.state.expandedDepth))
		for k, v := range c.state.expandedDepth {
			expCopy[k] = v
		}
		c.mu.Unlock()

		c.treemapComputes.Add(1)
		return dr.ComputeNestedTreemap(curNode, pad, pad, innerW, innerH, dr.NestedTreemapOptions{
			Metric:                metric,
			ShowCloudPlaceholders: showCloud,
			MaxDepth:              maxDepth,
			ExpandedDepth:         expCopy,
			FilterQuery:           query,
			FreeSpaceBytes:        freeBytes,
		})
	}, nil)

	// Sync computed rects for hit-testing & trigger canvas repaint whenever layout or visual state changes.
	ui.Effect(func() {
		rects := treemapMemo.Get()
		c.mu.Lock()
		c.lastRects = rects
		if c.hoverActive {
			c.hoveredRect = hitTestNestedRects(rects, c.hoverX, c.hoverY)
		}
		c.mu.Unlock()
		canvasBox.Repaint()
	})

	ui.Effect(func() {
		_ = sigs.selectedPath.Get()
		_ = sigs.hoveredPath.Get()
		_ = sigs.deletingRev.Get()
		_ = ui.Current().Theme()
		canvasBox.Repaint()
	})

	// Pointer interactions (hover, single-click select/expand, double-click zoom/open, Ctrl+Scroll depth)
	canvasBox.OnScroll(func(ev ui.ScrollEvent) bool {
		if ev.Mods&ui.Ctrl != 0 && ev.DY != 0 {
			if ev.DY < 0 {
				c.adjustDetailLevel(1)
			} else {
				c.adjustDetailLevel(-1)
			}
			return true
		}
		return false
	})

	canvasBox.OnHover(func(in bool) {
		if !in {
			c.mu.Lock()
			wasActive := c.hoverActive
			c.hoverActive = false
			c.hoveredRect = nil
			c.mu.Unlock()
			if wasActive {
				sigs.hoveredPath.Set("")
				sigs.hoveredNode.Set(nil)
				canvasBox.Repaint()
			}
		}
	})

	canvasBox.OnPointerMove(func(x, y float32) {
		c.mu.Lock()
		hit := hitTestNestedRects(c.lastRects, x, y)
		newPath := ""
		var hitNode *dr.Node
		if hit != nil && hit.Node != nil {
			newPath = hit.Node.Path
			hitNode = hit.Node
		}
		movedEnough := math.Abs(float64(x-c.hoverX)) >= 2 || math.Abs(float64(y-c.hoverY)) >= 2
		changed := !c.hoverActive || newPath != c.state.hoveredPath || (hit != nil && movedEnough)
		c.hoverX = x
		c.hoverY = y
		c.hoverActive = true
		c.hoveredRect = hit
		c.state.hoveredPath = newPath
		if c.lastSingleExpandPath != "" {
			if math.Abs(float64(x-c.lastSingleExpandX)) > 6 || math.Abs(float64(y-c.lastSingleExpandY)) > 6 {
				c.lastSingleExpandPath = ""
			}
		}
		c.mu.Unlock()

		if changed {
			sigs.hoveredPath.Set(newPath)
			sigs.hoveredNode.Set(hitNode)
			canvasBox.Repaint()
		}
	})

	canvasBox.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress || ev.Button != 0 {
			return
		}
		c.mu.Lock()
		rectsCopy := c.lastRects
		c.mu.Unlock()

		hit := hitTestNestedRects(rectsCopy, ev.X, ev.Y)
		if hit == nil || hit.Node == nil || hit.IsFreeSpace {
			return
		}

		if ev.Clicks >= 2 {
			c.mu.Lock()
			recentExpand := c.lastSingleExpandPath
			nearRecent := recentExpand != "" &&
				math.Abs(float64(ev.X-c.lastSingleExpandX)) <= 6 &&
				math.Abs(float64(ev.Y-c.lastSingleExpandY)) <= 6
			c.lastSingleExpandPath = ""
			c.mu.Unlock()

			if nearRecent {
				c.navigateTo(recentExpand)
				return
			}
			if hit.Node.IsDir && !hit.Node.Synthetic {
				c.navigateTo(hit.Node.Path)
				return
			}
			if !hit.Node.IsDir && !hit.Node.Synthetic {
				c.openFolder(hit.Node.Path)
				return
			}
			return
		}

		normPath := dr.NormalizePathLower(hit.Node.Path)
		expandedChanged := false
		c.mu.Lock()
		c.state.selectedPath = hit.Node.Path
		c.state.confirmDelete = ""
		c.lastSingleExpandPath = ""
		if hit.Collapsed && normPath != "" {
			if c.state.expandedDepth == nil {
				c.state.expandedDepth = make(map[string]int)
			}
			c.state.expandedDepth[normPath]++
			c.state.expandedRev++
			c.lastSingleExpandPath = hit.Node.Path
			c.lastSingleExpandX = ev.X
			c.lastSingleExpandY = ev.Y
			expandedChanged = true
		} else if hit.Expanded && hit.HeaderH > 0 && ev.Y <= hit.Y+hit.HeaderH && normPath != "" {
			if c.state.expandedDepth[normPath] > 0 {
				c.state.expandedDepth[normPath]--
				if c.state.expandedDepth[normPath] <= 0 {
					delete(c.state.expandedDepth, normPath)
				}
				c.state.expandedRev++
				expandedChanged = true
			}
		}
		expRev := c.state.expandedRev
		c.mu.Unlock()

		sigs.selectedPath.Set(hit.Node.Path)
		sigs.confirmDelete.Set("")
		if expandedChanged {
			sigs.expandedRev.Set(expRev)
		}
	})

	// Native mygo 1.0 ContextMenu with exact right-click hit test via OnMenuPress
	canvasBox.OnMenuPress(func(at ui.Point) {
		lx, ly, ok := canvasBox.WindowToLocal(at.X, at.Y)
		if !ok {
			c.mu.Lock()
			c.menuTarget = nil
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		hit := hitTestNestedRects(c.lastRects, lx, ly)
		if hit == nil || hit.Node == nil || hit.IsFreeSpace || hit.Node.Synthetic {
			c.menuTarget = nil
			c.mu.Unlock()
			return
		}
		c.menuTarget = hit
		c.state.selectedPath = hit.Node.Path
		c.state.confirmDelete = ""
		c.mu.Unlock()

		sigs.selectedPath.Set(hit.Node.Path)
		sigs.confirmDelete.Set("")
		sigs.optionsOpen.Set(false)
	})

	canvasBox.ContextMenu(func(m *ui.Menu) {
		c.mu.Lock()
		hit := c.menuTarget
		var locallyExpanded bool
		if hit != nil && hit.Node != nil {
			locallyExpanded = c.state.expandedDepth[dr.NormalizePathLower(hit.Node.Path)] > 0
		}
		c.mu.Unlock()
		if hit == nil || hit.Node == nil {
			return
		}
		node := hit.Node
		if node.IsDir {
			m.Item("放大进入目录").OnClick(func() {
				c.navigateTo(node.Path)
			})
			if locallyExpanded {
				m.Item("收起内部").OnClick(func() {
					c.collapseInPlace(node.Path)
				})
			} else if len(node.Children) > 0 {
				m.Item("展开内部").OnClick(func() {
					c.expandInPlace(node.Path)
				})
			}
			m.Separator()
		}
		m.Item("在资源管理器中打开").OnClick(func() {
			c.openFolder(node.Path)
		})
		m.Item("复制完整路径").OnClick(func() {
			c.copyPath(node.Path)
		})
		m.Separator()
		if node.Protected {
			m.Item("🔒 受安全白名单保护").Disabled(true)
		} else {
			m.Item("移入回收站").Danger().OnClick(func() {
				c.requestDelete(node.Path)
			})
		}
	})

	// Paint ONLY cached rects from treemapMemo.Peek() — zero layout math, zero .Get() reads!
	canvasBox.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 8 || r.H <= 8 {
			return
		}
		tk := mygoui.TokensFrom(p.Theme())
		isDark := tk.Dark
		canvasBg := modernCanvasBg(isDark)

		targetRects := treemapMemo.Peek()
		curNode := curNodeMemo.Peek()
		metric := sigs.metric.Peek()
		selectedPath := sigs.selectedPath.Peek()
		filterQuery := strings.TrimSpace(debouncedFilter.Peek())
		hasFilter := filterQuery != ""
		normSel := dr.NormalizePathLower(selectedPath)

		var hoveredKey string
		var hoveredRect *dr.NestedTreemapRect
		var hoverX, hoverY float32
		var hoverActive bool

		c.mu.Lock()
		c.lastCanvasR = r
		hoverActive = c.hoverActive
		hoverX = c.hoverX
		hoverY = c.hoverY
		if hoverActive {
			hoveredRect = hitTestNestedRects(targetRects, hoverX, hoverY)
			c.hoveredRect = hoveredRect
			if hoveredRect != nil {
				hoveredKey = rectAnimKey(*hoveredRect)
			}
		}
		deletingSnap := make(map[string]deletingItem, len(c.state.deleting))
		for k, v := range c.state.deleting {
			deletingSnap[k] = v
		}
		rootKey := ""
		if curNode != nil {
			rootKey = dr.NormalizePathLower(curNode.Path)
		}
		drawList, exitingList, animating := c.anim.Step(p.Now(), rootKey, r.W, r.H, targetRects, hoveredKey)
		c.mu.Unlock()

		if animating && !p.ReduceMotion() {
			p.AnimationFrameRate(30)
		}

		if len(drawList) == 0 && len(exitingList) == 0 {
			paintText(p, r.X+18, r.Y+20, r.W-36, "当前目录无可显示的占用块", 12, s.Regular, false, tk.TextSecondary)
			return
		}

		var hoveredDrawItem *animatedTile
		anyTileDeleting := false
		for i := range drawList {
			item := &drawList[i]
			tr := item.rect
			if item.w < 2 || item.h < 2 || tr.Node == nil || item.alpha <= 0.02 {
				continue
			}

			gap := tileGapForDepth(tr.Depth)
			cell := ui.Rect{
				X: r.X + item.x + gap,
				Y: r.Y + item.y + gap,
				W: item.w - gap*2,
				H: item.h - gap*2,
			}
			if cell.W < 1 || cell.H < 1 {
				continue
			}

			normNode := dr.NormalizePathLower(tr.Node.Path)
			isSelected := !tr.IsFreeSpace && !tr.Node.Synthetic && normNode != "" && normNode == normSel
			_, isTileDeleting := deletingSnap[normNode]
			key := rectAnimKey(tr)
			if hoveredKey != "" && key == hoveredKey {
				hoveredDrawItem = item
			}

			vis := modernTileVisual(tr, isDark)
			dimmed := hasFilter && !tr.FilterMatched
			if isTileDeleting {
				anyTileDeleting = true
				pulse := float32(0.55 + 0.20*math.Sin(float64(p.Now().UnixNano())/1e9*5.0))
				vis.fill = vis.fill.Mix(s.Hex("#F59E0B"), 0.14)
				vis.border = s.Hex("#F59E0B").Alpha(pulse)
				item.alpha *= pulse
			} else if dimmed {
				vis.fill = vis.fill.Mix(canvasBg, 0.72)
				vis.border = vis.border.Alpha(0.35)
				vis.text = vis.text.Alpha(0.35)
				vis.subText = vis.subText.Alpha(0.35)
				vis.accent = vis.accent.Alpha(0.35)
			} else if item.hoverBlend > 0.01 && !tr.Expanded {
				blendAmt := 0.10 * item.hoverBlend
				if isDark {
					vis.fill = vis.fill.Mix(s.RGB(255, 255, 255), blendAmt)
				} else {
					vis.fill = vis.fill.Mix(vis.accent, blendAmt*0.7)
				}
			}

			a := item.alpha
			radius := tileRadiusForDepth(tr.Depth, cell)

			if tr.Depth == 0 && tr.Expanded && !isDark && cell.W >= 40 && cell.H >= 40 {
				p.Shadow(cell, radius, 0, 1, 4, 0, s.RGBA(15, 23, 42, 0.05*a))
			}

			p.Fill(cell, vis.fill.Alpha(a), radius)

			if vis.showAccentBar && !tr.Expanded && cell.W >= 44 && cell.H >= 24 {
				p.Clip(cell, radius, func() {
					p.Fill(ui.Rect{X: cell.X, Y: cell.Y, W: 3, H: cell.H}, vis.accent.Alpha(a), 0)
				})
			}

			switch {
			case tr.Node.CloudOnly:
				p.StrokeDashed(cell, vis.border.Alpha(a), radius, 1.3)
			case hasFilter && tr.FilterMatched && !tr.Expanded:
				ring := s.Hex("#F59E0B")
				if !isDark {
					ring = s.Hex("#D97706")
				}
				p.Border(cell, ring.Alpha(a), 1.8, radius)
			case isSelected:
				selRing := s.Hex("#2563EB")
				if isDark {
					selRing = s.Hex("#60A5FA")
				}
				p.Border(cell, selRing.Alpha(a), 1.8, radius)
			default:
				p.Border(cell, vis.border.Alpha(a), 1, radius)
			}

			if tr.Expanded && tr.HeaderH > 0 {
				drawModernFolderHeader(p, cell, tr, metric, vis, a)
			} else {
				drawModernLeafTile(p, cell, tr, metric, vis, a)
			}
		}

		if anyTileDeleting && !p.ReduceMotion() {
			p.AnimationFrameRate(30)
		}

		for _, ex := range exitingList {
			if ex.w < 2 || ex.h < 2 || ex.rect.Node == nil || ex.alpha <= 0.02 {
				continue
			}
			gap := tileGapForDepth(ex.rect.Depth)
			cell := ui.Rect{
				X: r.X + ex.x + gap,
				Y: r.Y + ex.y + gap,
				W: ex.w - gap*2,
				H: ex.h - gap*2,
			}
			if cell.W < 1 || cell.H < 1 {
				continue
			}
			vis := modernTileVisual(ex.rect, isDark)
			rad := tileRadiusForDepth(ex.rect.Depth, cell)
			p.Fill(cell, vis.fill.Alpha(ex.alpha*0.85), rad)
			p.Border(cell, vis.border.Alpha(ex.alpha*0.7), 1, rad)
		}

		if hoverActive && hoveredRect != nil && hoveredDrawItem != nil {
			gap := tileGapForDepth(hoveredRect.Depth)
			hr := ui.Rect{
				X: r.X + hoveredDrawItem.x + gap,
				Y: r.Y + hoveredDrawItem.y + gap,
				W: hoveredDrawItem.w - gap*2,
				H: hoveredDrawItem.h - gap*2,
			}
			if hr.W >= 2 && hr.H >= 2 {
				rad := tileRadiusForDepth(hoveredRect.Depth, hr)
				hovAlpha := hoveredDrawItem.hoverBlend
				if hovAlpha < 0.25 {
					hovAlpha = 0.25
				}
				hovStroke := s.Hex("#2563EB").Alpha(hovAlpha)
				if isDark {
					hovStroke = s.Hex("#60A5FA").Alpha(hovAlpha)
				}
				p.Border(hr, hovStroke, 2, rad)
			}

			if hoveredRect.Node != nil {
				drawModernTooltip(p, r, hoverX, hoverY, hoveredRect, curNode, isDark)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Right Sidebar: ui/chart Category Donut + Virtualized ui.OutlineTable
// ---------------------------------------------------------------------------

func (c *controller) renderDirectorySidebar(
	sigs *viewSignals,
	curNodeMemo *ui.Memo[*dr.Node],
	debouncedFilter *ui.Signal[string],
) {
	categoriesMemo := ui.NewMemoFunc(func() []breakdownCategory {
		_ = sigs.resultRev.Get()
		return summarizeNodeCategories(curNodeMemo.Get())
	}, nil)

	rootsMemo := ui.NewMemoFunc(func() []*dr.Node {
		_ = sigs.resultRev.Get()
		cur := curNodeMemo.Get()
		if cur == nil || len(cur.Children) == 0 {
			return nil
		}
		query := strings.TrimSpace(debouncedFilter.Get())
		ord := sigs.outlineSort.Get()
		filtered := make([]*dr.Node, 0, len(cur.Children))
		for _, ch := range cur.Children {
			if ch == nil {
				continue
			}
			if query != "" && !dr.MatchesFilter(ch, query) {
				continue
			}
			filtered = append(filtered, ch)
		}
		return sortNodes(filtered, ord)
	}, nil)

	totalBytesMemo := ui.NewMemo(func() uint64 {
		_ = sigs.resultRev.Get()
		cur := curNodeMemo.Get()
		if cur == nil {
			return 0
		}
		return cur.PhysicalBytes
	})

	cols := []ui.TableColumn{
		{ID: "name", Title: "名称", MinWidth: 108, Sortable: true},
		{ID: "physical", Title: "实占", Width: 74, Align: s.End, Sortable: true},
		{ID: "share", Title: "占比", Width: 50, Align: s.End, Sortable: true},
		{ID: "files", Title: "文件", Width: 52, Align: s.End, Sortable: true},
	}

	ui.Column().Style(
		s.Grow(1),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
	).Children(func() {
		// Top section: Interactive Category Breakdown Donut (ui/chart)
		c.renderCategoryDonutCard(categoriesMemo, curNodeMemo)
		mygoui.DividerH()

		// Header for directory breakdown outline table
		ui.Row().Style(
			s.Padding(7, 10),
			s.Gap(6),
			s.Align(s.Center),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.02), s.RGBA(255, 255, 255, 0.03))),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.FolderTree()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("目录明细").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.NoWrap(true))
			ui.Text(func() string {
				return fmt.Sprintf("%d 项", len(rootsMemo.Get()))
			}).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
		})
		mygoui.DividerH()

		hasItems := ui.NewMemo(func() bool { return len(rootsMemo.Get()) > 0 })
		ui.Show(hasItems, func() {
			ui.OutlineTable(
				rootsMemo,
				nodeOutlineKey,
				func(n *dr.Node) []*dr.Node {
					if n == nil || !n.IsDir || n.Synthetic || len(n.Children) == 0 {
						return nil
					}
					return sortNodes(n.Children, sigs.outlineSort.Peek())
				},
				cols,
				func(n *dr.Node, col int) {
					switch col {
					case 0:
						ui.Row().Style(s.Gap(5), s.Align(s.Center), s.MinWidth(0)).Children(func() {
							var ic *ui.SVG
							icCol := s.Palette.TextMuted
							switch {
							case n.Protected:
								ic = lucide.Lock()
								icCol = s.Palette.Danger
							case n.DevCacheCategory != "":
								ic = lucide.Sparkles()
								icCol = s.Palette.Warning
							case n.CloudOnly:
								ic = lucide.Cloud()
								icCol = s.LightDark(s.Hex("#0891B2"), s.Hex("#22D3EE"))
							case n.IsDir:
								ic = lucide.Folder()
								icCol = s.Palette.Accent
							default:
								ic = lucide.File()
							}
							ui.Icon(ic).Style(s.Width(12), s.Height(12), s.TextColor(icCol), s.NoShrink(true))
							ui.Text(mygoui.SingleLineText(n.Name)).Style(
								s.FontSize(11.5),
								s.TextColor(s.Palette.Text),
								s.Grow(1),
								s.MinWidth(0),
								s.NoWrap(true),
								s.Ellipsis("…"),
							)
						})
					case 1:
						ui.Text(formatBytesShort(n.PhysicalBytes)).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11),
							s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.NoWrap(true),
						)
					case 2:
						total := totalBytesMemo.Peek()
						pct := 0.0
						if total > 0 {
							pct = float64(n.PhysicalBytes) * 100.0 / float64(total)
						}
						ui.Text(fmt.Sprintf("%.1f%%", pct)).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11),
							s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
						)
					case 3:
						ui.Text(formatCountCompact(n.FileCount)).Style(
							s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11),
							s.TextColor(s.Palette.TextMuted), s.NoWrap(true),
						)
					}
				},
			).
				Expanded(sigs.outlineExpanded).
				Select(sigs.selectedPath).
				Sort(sigs.outlineSort).
				RowHeight(28).
				KeepOffset(true).
				Label("目录空间明细树").
				OnActivate(func(n *dr.Node) {
					if n == nil || n.Synthetic {
						return
					}
					if n.IsDir {
						c.navigateTo(n.Path)
					} else {
						c.openFolder(n.Path)
					}
				}).
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		}, func() {
			mygoui.EmptyState(lucide.Folder(), "暂无可显示的目录项", "", nil)
		})
	})
}

func (c *controller) renderCategoryDonutCard(
	categoriesMemo *ui.Memo[[]breakdownCategory],
	curNodeMemo *ui.Memo[*dr.Node],
) {
	slicesMemo := ui.NewMemoFunc(func() []chart.Slice {
		cats := categoriesMemo.Get()
		if len(cats) == 0 {
			return nil
		}
		vals := make([]float64, len(cats))
		for i, cat := range cats {
			vals[i] = float64(cat.Bytes)
		}
		return chart.Pie(vals, 0.03)
	}, nil)

	hoveredSlice := ui.NewSignal(-1)

	ui.Column().Style(
		s.Padding(10, 12),
		s.Gap(8),
		s.NoShrink(true),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text("空间构成").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.NoWrap(true))
			ui.Text(func() string {
				if cur := curNodeMemo.Get(); cur != nil {
					return formatBytesU64(cur.PhysicalBytes)
				}
				return "0 B"
			}).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
		})

		ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
			var donutBox ui.Element
			donutBox = ui.Box().Style(s.Width(86), s.Height(86), s.NoShrink(true))
			donutBox.OnPointerMove(func(x, y float32) {
				b := donutBox.Bounds()
				slices := slicesMemo.Peek()
				if len(slices) == 0 || b.W <= 0 || b.H <= 0 {
					hoveredSlice.Set(-1)
					return
				}
				cx, cy := b.W*0.5, b.H*0.5
				outer := min(b.W, b.H)*0.5 - 2
				inner := outer * 0.56
				if idx, ok := chart.SliceAt(slices, x-cx, y-cy, inner, outer); ok {
					hoveredSlice.Set(idx)
				} else {
					hoveredSlice.Set(-1)
				}
			})
			donutBox.OnHover(func(in bool) {
				if !in {
					hoveredSlice.Set(-1)
				}
			})
			donutBox.Draw(func(p *ui.Painter, r ui.Rect) {
				cats := categoriesMemo.Peek()
				slices := slicesMemo.Peek()
				tk := mygoui.TokensFrom(p.Theme())
				cx, cy := r.X+r.W*0.5, r.Y+r.H*0.5
				outer := min(r.W, r.H)*0.5 - 2
				inner := outer * 0.56
				if len(slices) == 0 || outer <= inner {
					p.Border(ui.Rect{X: cx - outer, Y: cy - outer, W: outer * 2, H: outer * 2}, tk.BorderSecondary, outer-inner, outer)
					return
				}
				hi := hoveredSlice.Peek()
				var total uint64
				for _, cat := range cats {
					total += cat.Bytes
				}
				for i, sl := range slices {
					if i >= len(cats) {
						break
					}
					radOuter := outer
					if hi == i {
						radOuter += 2
					}
					col := p.Theme().Resolve(cats[i].Color)
					if hi >= 0 && hi != i {
						col = col.Alpha(0.45)
					}
					if path := chart.Sector(cx, cy, inner, radOuter, sl); path != nil {
						p.FillPath(path, col)
					}
				}
				centerText := fmt.Sprintf("%d 类", len(cats))
				if hi >= 0 && hi < len(cats) && total > 0 {
					centerText = fmt.Sprintf("%.0f%%", float64(cats[hi].Bytes)*100/float64(total))
				}
				layout := p.ShapeText(centerText, s.Of(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5), s.FontWeight(s.Semibold)), inner*2)
				if layout != nil {
					p.Text(layout, cx-layout.Width*0.5, cy-layout.Height*0.5, tk.Text)
				}
			})

			ui.Effect(func() {
				_ = slicesMemo.Get()
				_ = hoveredSlice.Get()
				_ = ui.Current().Theme()
				donutBox.Repaint()
			})

			ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Dynamic(func() {
					cats := categoriesMemo.Get()
					if len(cats) == 0 {
						ui.Text("暂无分类数据").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						return
					}
					var total uint64
					for _, cat := range cats {
						total += cat.Bytes
					}
					hi := hoveredSlice.Get()
					limit := min(len(cats), 5)
					for i := 0; i < limit; i++ {
						cat := cats[i]
						pct := 0.0
						if total > 0 {
							pct = float64(cat.Bytes) * 100 / float64(total)
						}
						weight := s.Regular
						if hi == i {
							weight = s.Semibold
						}
						ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(cat.Color), s.NoShrink(true))
							ui.Text(cat.Label).Style(s.FontSize(11), s.FontWeight(weight), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
							ui.Text(fmt.Sprintf("%.0f%%", pct)).Style(s.Font(mygoui.MonoFont), s.FontFeatures("tnum"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						})
					}
				})
			})
		})
	})
}

func nodeOutlineKey(n *dr.Node) string {
	if n == nil {
		return ""
	}
	if n.Synthetic {
		return "__syn__:" + n.Path + ":" + n.Name
	}
	return n.Path
}

func sortNodes(nodes []*dr.Node, ord ui.SortOrder) []*dr.Node {
	out := append([]*dr.Node(nil), nodes...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		var cmp int
		switch ord.Column {
		case "name":
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case "files":
			cmp = cmpUint64(a.FileCount, b.FileCount)
		default: // physical / share
			cmp = cmpUint64(a.PhysicalBytes, b.PhysicalBytes)
		}
		if cmp == 0 {
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			return cmp < 0
		}
		if ord.Descending {
			return cmp > 0
		}
		return cmp < 0
	})
	return out
}

func cmpUint64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func formatCountCompact(n uint64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.FormatUint(n, 10)
	}
}

// ---------------------------------------------------------------------------
// Treemap Tile & Tooltip Painting Helpers (mygo 1.0 Painter.ShapeText + Border)
// ---------------------------------------------------------------------------

func paintText(p *ui.Painter, x, y, maxW float32, text string, size float32, weight s.Weight, mono bool, col s.Color) float32 {
	if text == "" || maxW <= 2 {
		return 0
	}
	attrs := []s.Attr{s.FontSize(size)}
	if weight != 0 {
		attrs = append(attrs, s.FontWeight(weight))
	}
	if mono {
		attrs = append(attrs, s.Font(mygoui.MonoFont), s.FontFeatures("tnum"))
	}
	layout := p.ShapeText(text, s.Of(attrs...), maxW)
	if layout == nil {
		return 0
	}
	p.Text(layout, x, y, col)
	return layout.Width
}

func measureTextWidth(p *ui.Painter, maxW float32, text string, size float32, mono bool) float32 {
	if text == "" || maxW <= 2 {
		return 0
	}
	attrs := []s.Attr{s.FontSize(size)}
	if mono {
		attrs = append(attrs, s.Font(mygoui.MonoFont), s.FontFeatures("tnum"))
	}
	layout := p.ShapeText(text, s.Of(attrs...), maxW)
	if layout == nil {
		return 0
	}
	return layout.Width
}

func tileGapForDepth(depth int) float32 {
	switch depth {
	case 0:
		return 3.0
	case 1:
		return 2.0
	default:
		return 1.5
	}
}

func tileRadiusForDepth(depth int, cell ui.Rect) float32 {
	if cell.W < 12 || cell.H < 12 {
		return 0
	}
	var r float32 = 4.5
	switch depth {
	case 0:
		r = 8.0
	case 1:
		r = 6.0
	}
	if cell.W < 28 || cell.H < 24 {
		r = min(r, 3.0)
	}
	return r
}

func drawModernFolderHeader(p *ui.Painter, cell ui.Rect, tr dr.NestedTreemapRect, metric dr.TreemapMetric, vis tileVisual, alpha float32) {
	if cell.W < 46 || tr.HeaderH < 14 {
		return
	}
	hdrRect := ui.Rect{X: cell.X, Y: cell.Y, W: cell.W, H: tr.HeaderH}
	p.Clip(hdrRect, 4, func() {
		dotX := cell.X + 8
		dotY := cell.Y + (tr.HeaderH-6)/2
		p.Fill(ui.Rect{X: dotX, Y: dotY, W: 6, H: 6}, vis.accent.Alpha(alpha), 3)

		sizeStr := formatNodeSizeForMetric(tr.Node, metric)
		sizeW := measureTextWidth(p, cell.W, sizeStr, 10, true)

		nameX := dotX + 11
		nameText := tr.Node.Name
		if tr.Node.Protected {
			nameText = "🔒 " + nameText
		}

		availForName := cell.W - (nameX - cell.X) - 8
		showSize := cell.W >= 112 && availForName > sizeW+36
		if showSize {
			availForName -= sizeW + 10
		}
		maxChars := max(3, int(availForName/6.8))
		paintText(p, nameX, cell.Y+5, availForName, truncateRunes(nameText, maxChars), 11, s.Semibold, false, vis.text.Alpha(alpha))

		if showSize {
			paintText(p, cell.X+cell.W-sizeW-8, cell.Y+5.5, sizeW+4, sizeStr, 10, s.Regular, true, vis.subText.Alpha(alpha))
		}
	})
}

func drawModernLeafTile(p *ui.Painter, cell ui.Rect, tr dr.NestedTreemapRect, metric dr.TreemapMetric, vis tileVisual, alpha float32) {
	if cell.W < 40 || cell.H < 20 {
		return
	}
	p.Clip(cell, 3, func() {
		padX := float32(8)
		if vis.showAccentBar {
			padX = 10
		}
		availW := cell.W - padX*2
		if availW < 18 {
			return
		}
		maxChars := max(3, int(availW/6.8))

		nameLine := tr.Node.Name
		if tr.IsFreeSpace {
			nameLine = "可用空间"
		} else if tr.Node.Protected {
			nameLine = "🔒 " + nameLine
		}
		nameLine = truncateRunes(nameLine, maxChars)

		sizeLine := ""
		pillLabel := ""
		switch {
		case tr.IsFreeSpace:
			sizeLine = formatBytesU64(tr.Value)
		case tr.Node.CloudOnly:
			sizeLine = "逻辑 " + formatBytesU64(tr.Node.LogicalBytes)
			pillLabel = "云端 0B"
		case tr.Node.Sparse:
			sizeLine = formatBytesU64(tr.Node.PhysicalBytes)
			pillLabel = "稀疏 · 逻辑 " + formatBytesShort(tr.Node.LogicalBytes)
		case tr.Node.DevCacheCategory != "":
			sizeLine = formatNodeSizeForMetric(tr.Node, metric)
			pillLabel = "可清缓存"
		default:
			sizeLine = formatNodeSizeForMetric(tr.Node, metric)
		}

		showSize := cell.H >= 38 && sizeLine != ""
		showPill := cell.H >= 66 && cell.W >= 106 && pillLabel != ""

		if cell.W >= 110 && cell.H >= 52 {
			y := cell.Y + 9
			nameX := cell.X + padX
			if tr.Node.IsDir && !vis.showAccentBar {
				p.Fill(ui.Rect{X: nameX, Y: y + 4, W: 6, H: 6}, vis.accent.Alpha(alpha), 3)
				nameX += 10
				maxChars = max(3, int((cell.W-(nameX-cell.X)-8)/6.8))
				nameLine = truncateRunes(tr.Node.Name, maxChars)
				if tr.Node.Protected {
					nameLine = truncateRunes("🔒 "+tr.Node.Name, maxChars)
				}
			}
			paintText(p, nameX, y, cell.W-(nameX-cell.X)-6, nameLine, 12, s.Semibold, false, vis.text.Alpha(alpha))
			y += 18
			if showSize {
				paintText(p, cell.X+padX, y, availW, truncateRunes(sizeLine, maxChars+4), 11, s.Regular, true, vis.subText.Alpha(alpha))
				y += 20
			}
			if showPill {
				pillW := measureTextWidth(p, availW, pillLabel, 9.5, false)
				pw := min(availW, pillW+12)
				pillR := ui.Rect{X: cell.X + padX, Y: y, W: pw, H: 18}
				p.Fill(pillR, vis.pillBg.Alpha(alpha), 9)
				paintText(p, pillR.X+6, pillR.Y+3, pw-8, truncateRunes(pillLabel, maxChars+2), 9.5, s.Medium, false, vis.pillText.Alpha(alpha))
			}
			return
		}

		lines := 1
		if showSize {
			lines = 2
		}
		const lineH float32 = 15
		totalH := float32(lines) * lineH
		startY := cell.Y + (cell.H-totalH)/2
		if startY < cell.Y+3 {
			startY = cell.Y + 3
		}
		drawCenteredText(p, cell, startY, nameLine, 11, false, vis.text.Alpha(alpha))
		if lines >= 2 {
			drawCenteredText(p, cell, startY+lineH, truncateRunes(sizeLine, maxChars+2), 10, true, vis.subText.Alpha(alpha))
		}
	})
}

func drawCenteredText(p *ui.Painter, cell ui.Rect, y float32, text string, fontSize float32, mono bool, col s.Color) {
	tw := measureTextWidth(p, cell.W-6, text, fontSize, mono)
	x := cell.X + (cell.W-tw)/2
	if x < cell.X+4 {
		x = cell.X + 4
	}
	paintText(p, x, y, cell.W-6, text, fontSize, s.Medium, mono, col)
}

func drawModernTooltip(p *ui.Painter, canvasR ui.Rect, localX, localY float32, tr *dr.NestedTreemapRect, cur *dr.Node, isDark bool) {
	n := tr.Node
	if n == nil {
		return
	}

	vis := modernTileVisual(*tr, isDark)
	title := n.Name
	if tr.IsFreeSpace {
		title = "可用空间"
	}
	var badges []string
	if n.DevCacheCategory != "" {
		badges = append(badges, "可清缓存")
	}
	if n.Sparse {
		badges = append(badges, "稀疏文件")
	}
	if n.CloudOnly {
		badges = append(badges, "云端 0B")
	}
	if n.Protected {
		badges = append(badges, "🔒 受保护")
	}
	if len(badges) > 0 {
		title = title + " · " + strings.Join(badges, " / ")
	}

	pathLine := n.Path
	if tr.IsFreeSpace && cur != nil {
		pathLine = cur.Path
	}

	var sizeLine string
	switch {
	case tr.IsFreeSpace:
		sizeLine = fmt.Sprintf("剩余空间 %s", formatBytesU64(tr.Value))
	case n.CloudOnly:
		sizeLine = fmt.Sprintf("本地 0 B · 云端 %s", formatBytesU64(n.LogicalBytes))
	case n.Sparse:
		saved := uint64(0)
		if n.LogicalBytes > n.PhysicalBytes {
			saved = n.LogicalBytes - n.PhysicalBytes
		}
		sizeLine = fmt.Sprintf("实占 %s · 逻辑 %s（省 %s）", formatBytesU64(n.PhysicalBytes), formatBytesU64(n.LogicalBytes), formatBytesU64(saved))
	default:
		sizeLine = fmt.Sprintf("实占 %s", formatBytesU64(n.PhysicalBytes))
		if n.LogicalBytes != n.PhysicalBytes && n.LogicalBytes > 0 {
			sizeLine += fmt.Sprintf(" · 逻辑 %s", formatBytesU64(n.LogicalBytes))
		}
		if n.IsDir {
			sizeLine += fmt.Sprintf(" · %d 项", n.FileCount)
		}
	}

	const tipW float32 = 308
	const tipH float32 = 66

	tx := canvasR.X + localX + 16
	ty := canvasR.Y + localY + 16
	if tx+tipW > canvasR.X+canvasR.W-8 {
		tx = canvasR.X + localX - tipW - 14
	}
	if ty+tipH > canvasR.Y+canvasR.H-8 {
		ty = canvasR.Y + localY - tipH - 14
	}
	if tx < canvasR.X+8 {
		tx = canvasR.X + 8
	}
	if ty < canvasR.Y+8 {
		ty = canvasR.Y + 8
	}

	tipRect := ui.Rect{X: tx, Y: ty, W: tipW, H: tipH}
	bg := s.RGBA(255, 255, 255, 0.96)
	bdr := s.Hex("#E2E8F0")
	fg := s.Hex("#0F172A")
	sub := s.Hex("#64748B")
	acc := s.Hex("#2563EB")
	if isDark {
		bg = s.RGBA(22, 27, 34, 0.96)
		bdr = s.Hex("#30363D")
		fg = s.Hex("#F0F6FC")
		sub = s.Hex("#8B949E")
		acc = s.Hex("#60A5FA")
	}

	p.Shadow(tipRect, 10, 0, 6, 18, 0, s.RGBA(0, 0, 0, 0.18))
	p.Fill(tipRect, bg, 10)
	p.Border(tipRect, bdr, 1, 10)

	p.Clip(tipRect, 10, func() {
		p.Fill(ui.Rect{X: tipRect.X + 12, Y: tipRect.Y + 13, W: 7, H: 7}, vis.accent, 3.5)
		paintText(p, tipRect.X+24, tipRect.Y+9, tipW-34, truncateRunes(title, 36), 11.5, s.Semibold, false, fg)
		if pathLine != "" {
			paintText(p, tipRect.X+12, tipRect.Y+28, tipW-24, truncateRunes(pathLine, 44), 10, s.Regular, true, sub)
		}
		paintText(p, tipRect.X+12, tipRect.Y+45, tipW-24, truncateRunes(sizeLine, 42), 11, s.Semibold, true, acc)
	})
}
