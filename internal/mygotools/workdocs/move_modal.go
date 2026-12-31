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

// workdocDragPayload carries either one or more document IDs OR a folder relative path
// during native in-window drag-and-drop onto directory tree rows, pins, or breadcrumbs.
type workdocDragPayload struct {
	DocIDs    []string
	FolderRel string
	Label     string
}

type movedDocUndoItem struct {
	newDocID  string
	oldDirRel string
	name      string
}

type moveUndoRecord struct {
	workspaceID  string
	isFolder     bool
	newFolderRel string
	oldParentRel string
	docs         []movedDocUndoItem
}

type moveTreeEntry struct {
	isRoot      bool
	relPath     string
	displayName string
	depth       int
	docCount    int
	access      wd.DirAccess
	hasChildren bool
	expanded    bool
	disabled    bool
	isCurrent   bool
}

func (c *controller) isDocSelected(docID string) bool {
	if docID == "" {
		return false
	}
	if len(c.selectedDocIDs) > 0 {
		return c.selectedDocIDs[docID]
	}
	return c.selectedDocID == docID
}

func (c *controller) selectedDocIDList() []string {
	if len(c.selectedDocIDs) == 0 {
		if c.selectedDocID != "" {
			return []string{c.selectedDocID}
		}
		return nil
	}
	out := make([]string, 0, len(c.selectedDocIDs))
	// Preserve visible order from cachedHits first.
	seen := make(map[string]bool, len(c.selectedDocIDs))
	for _, h := range c.cachedHits {
		if c.selectedDocIDs[h.Doc.ID] {
			out = append(out, h.Doc.ID)
			seen[h.Doc.ID] = true
		}
	}
	for id := range c.selectedDocIDs {
		if !seen[id] {
			out = append(out, id)
		}
	}
	return out
}

func (c *controller) clearMultiSelect() {
	if len(c.selectedDocIDs) > 0 {
		c.selectedDocIDs = make(map[string]bool)
	}
}

func (c *controller) handleDocCardClick(d wd.Document, mods ui.Modifiers) {
	switch {
	case mods&ui.Ctrl != 0:
		if c.selectedDocIDs == nil {
			c.selectedDocIDs = make(map[string]bool)
		}
		if len(c.selectedDocIDs) == 0 && c.selectedDocID != "" && c.selectedDocID != d.ID {
			c.selectedDocIDs[c.selectedDocID] = true
		}
		if c.selectedDocIDs[d.ID] {
			delete(c.selectedDocIDs, d.ID)
		} else {
			c.selectedDocIDs[d.ID] = true
			c.selectionAnchorID = d.ID
		}
		c.invalidate()
	case mods&ui.Shift != 0:
		anchor := c.selectionAnchorID
		if anchor == "" {
			anchor = c.selectedDocID
		}
		startIdx, endIdx := -1, -1
		for i, h := range c.cachedHits {
			if h.Doc.ID == anchor {
				startIdx = i
			}
			if h.Doc.ID == d.ID {
				endIdx = i
			}
		}
		if startIdx >= 0 && endIdx >= 0 {
			if startIdx > endIdx {
				startIdx, endIdx = endIdx, startIdx
			}
			c.selectedDocIDs = make(map[string]bool, endIdx-startIdx+1)
			for i := startIdx; i <= endIdx; i++ {
				c.selectedDocIDs[c.cachedHits[i].Doc.ID] = true
			}
			c.invalidate()
			return
		}
		c.openDocInTab(d.ID)
	default:
		c.clearMultiSelect()
		c.selectionAnchorID = d.ID
		c.openDocInTab(d.ID)
	}
}

func (c *controller) docDragPayloadFor(d wd.Document) workdocDragPayload {
	if len(c.selectedDocIDs) > 1 && c.selectedDocIDs[d.ID] {
		ids := c.selectedDocIDList()
		return workdocDragPayload{
			DocIDs: ids,
			Label:  fmt.Sprintf("%d 份文档", len(ids)),
		}
	}
	return workdocDragPayload{
		DocIDs: []string{d.ID},
		Label:  d.Name,
	}
}

func (c *controller) canDropPayloadOnDir(p workdocDragPayload, targetDirRel string) bool {
	if p.FolderRel != "" {
		if targetDirRel == p.FolderRel || strings.HasPrefix(targetDirRel, p.FolderRel+"/") {
			return false
		}
		curParent := parentRelPath(p.FolderRel)
		return curParent != targetDirRel
	}
	if len(p.DocIDs) == 0 || c.deps.Service == nil {
		return false
	}
	for _, id := range p.DocIDs {
		if doc, ok := c.deps.Service.GetDocument(id); ok && !doc.CloudOnly && doc.DirRel != targetDirRel {
			return true
		}
	}
	return false
}

func (c *controller) noteDragHoverDir(relPath string, hasChildren, expanded bool) {
	if !hasChildren || expanded {
		if c.dragHoverDir == relPath {
			c.dragHoverDir = ""
		}
		return
	}
	now := time.Now()
	if c.dragHoverDir != relPath {
		c.dragHoverDir = relPath
		c.dragHoverSince = now
		target := relPath
		time.AfterFunc(580*time.Millisecond, func() {
			c.invalidate()
		})
		_ = target
		return
	}
	if now.Sub(c.dragHoverSince) >= 550*time.Millisecond {
		c.dragHoverDir = ""
		c.toggleDirExpanded(relPath)
	}
}

func (c *controller) executeDragDrop(p workdocDragPayload, targetDirRel string) {
	c.dragHoverDir = ""
	if p.FolderRel != "" {
		c.executeMoveFolder(p.FolderRel, targetDirRel)
		return
	}
	if len(p.DocIDs) > 0 {
		c.executeMoveDocs(p.DocIDs, targetDirRel)
	}
}

func parentRelPath(rel string) string {
	idx := strings.LastIndexByte(rel, '/')
	if idx < 0 {
		return ""
	}
	return rel[:idx]
}

func displayDirTarget(dirRel string) string {
	if strings.TrimSpace(dirRel) == "" {
		return "工作区根目录"
	}
	return strings.ReplaceAll(dirRel, "/", " / ")
}

func (c *controller) recordRecentMoveTarget(wsID, dirRel string) {
	if wsID == "" {
		return
	}
	if c.recentMoveDirsByWS == nil {
		c.recentMoveDirsByWS = make(map[string][]string)
	}
	prev := c.recentMoveDirsByWS[wsID]
	next := make([]string, 0, 5)
	next = append(next, dirRel)
	for _, d := range prev {
		if d == dirRel {
			continue
		}
		next = append(next, d)
		if len(next) >= 5 {
			break
		}
	}
	c.recentMoveDirsByWS[wsID] = next
}

func (c *controller) showUndoToast(msg string, rec moveUndoRecord) {
	until := time.Now().Add(6 * time.Second)
	c.lastMoveUndo = &rec
	c.mu.Lock()
	c.toast = msg
	c.toastHasUndo = true
	c.toastUntil = until
	c.mu.Unlock()
	c.invalidate()
	go func(msg string, expectedUntil time.Time) {
		time.Sleep(6200 * time.Millisecond)
		c.mu.Lock()
		cleared := false
		if c.toast == msg && c.toastUntil.Equal(expectedUntil) && time.Now().After(c.toastUntil) {
			c.toast = ""
			c.toastHasUndo = false
			cleared = true
		}
		c.mu.Unlock()
		if cleared {
			c.invalidate()
		}
	}(msg, until)
}

func (c *controller) executeMoveDocs(docIDs []string, targetDirRel string) {
	if c.deps.Service == nil || len(docIDs) == 0 {
		return
	}
	var movedItems []movedDocUndoItem
	var skippedCloud, skippedSame, failCount int
	var lastErr string

	for _, id := range docIDs {
		doc, ok := c.deps.Service.GetDocument(id)
		if !ok {
			continue
		}
		if doc.CloudOnly {
			skippedCloud++
			continue
		}
		if doc.DirRel == targetDirRel {
			skippedSame++
			continue
		}
		moved, err := c.deps.Service.MoveDocument(id, targetDirRel)
		if err != nil {
			failCount++
			lastErr = err.Error()
			continue
		}
		c.replaceTabID(id, moved.ID)
		movedItems = append(movedItems, movedDocUndoItem{
			newDocID:  moved.ID,
			oldDirRel: doc.DirRel,
			name:      moved.Name,
		})
	}

	c.clearMultiSelect()
	c.closeMoveModal()

	if len(movedItems) == 0 {
		switch {
		case lastErr != "":
			c.showToast("移动失败：" + lastErr)
		case skippedCloud > 0:
			c.showToast("纯云端文件请先同步到本地后再移动")
		case skippedSame > 0:
			c.showToast("文件已在目标目录中")
		}
		return
	}

	c.recordRecentMoveTarget(c.activeWorkspaceID, targetDirRel)
	c.expandAncestors(targetDirRel)

	destName := displayDirTarget(targetDirRel)
	var msg string
	if len(movedItems) == 1 {
		msg = fmt.Sprintf("已移动「%s」至 %s", clipText(movedItems[0].name, 26), destName)
	} else {
		msg = fmt.Sprintf("已移动 %d 份文档至 %s", len(movedItems), destName)
	}
	if failCount > 0 {
		msg += fmt.Sprintf("（%d 份失败）", failCount)
	}
	c.showUndoToast(msg, moveUndoRecord{
		workspaceID: c.activeWorkspaceID,
		docs:        movedItems,
	})
}

func (c *controller) executeMoveFolder(srcDirRel, targetParentRel string) {
	if c.deps.Service == nil || srcDirRel == "" {
		return
	}
	oldParent := parentRelPath(srcDirRel)
	newRel, err := c.deps.Service.MoveFolder(c.activeWorkspaceID, srcDirRel, targetParentRel)
	if err != nil {
		c.showToast(err.Error())
		return
	}
	c.closeMoveModal()
	if newRel == srcDirRel {
		return
	}

	// Update active folder & expanded tree entries so the UI stays consistent.
	if c.activeDirRel == srcDirRel {
		c.activeDirRel = newRel
	} else if strings.HasPrefix(c.activeDirRel, srcDirRel+"/") {
		c.activeDirRel = newRel + strings.TrimPrefix(c.activeDirRel, srcDirRel)
	}
	nextExp := make(map[string]bool, len(c.expandedDirs)+2)
	for rel, v := range c.expandedDirs {
		if !v {
			continue
		}
		if rel == srcDirRel {
			nextExp[newRel] = true
		} else if strings.HasPrefix(rel, srcDirRel+"/") {
			nextExp[newRel+strings.TrimPrefix(rel, srcDirRel)] = true
		} else {
			nextExp[rel] = true
		}
	}
	c.expandedDirs = nextExp
	c.expandAncestors(targetParentRel)
	c.expandRev++
	c.recordRecentMoveTarget(c.activeWorkspaceID, targetParentRel)
	c.persistUIState()

	c.showUndoToast(
		fmt.Sprintf("已移动文件夹「%s」至 %s", filepath.Base(newRel), displayDirTarget(targetParentRel)),
		moveUndoRecord{
			workspaceID:  c.activeWorkspaceID,
			isFolder:     true,
			newFolderRel: newRel,
			oldParentRel: oldParent,
		},
	)
}

func (c *controller) undoLastMove() {
	if c.deps.Service == nil || c.lastMoveUndo == nil {
		return
	}
	rec := *c.lastMoveUndo
	c.lastMoveUndo = nil
	c.mu.Lock()
	c.toastHasUndo = false
	c.mu.Unlock()

	if rec.isFolder {
		restored, err := c.deps.Service.MoveFolder(rec.workspaceID, rec.newFolderRel, rec.oldParentRel)
		if err != nil {
			c.showToast("撤销失败：" + err.Error())
			return
		}
		if c.activeDirRel == rec.newFolderRel {
			c.activeDirRel = restored
		} else if strings.HasPrefix(c.activeDirRel, rec.newFolderRel+"/") {
			c.activeDirRel = restored + strings.TrimPrefix(c.activeDirRel, rec.newFolderRel)
		}
		c.persistUIState()
		c.showToast("已撤销移动文件夹「" + filepath.Base(restored) + "」")
		return
	}

	restoredCount := 0
	for _, it := range rec.docs {
		if moved, err := c.deps.Service.MoveDocument(it.newDocID, it.oldDirRel); err == nil {
			c.replaceTabID(it.newDocID, moved.ID)
			restoredCount++
		}
	}
	if restoredCount == 0 {
		c.showToast("撤销移动失败")
		return
	}
	if restoredCount == 1 {
		c.showToast("已撤销移动「" + clipText(rec.docs[0].name, 26) + "」")
	} else {
		c.showToast(fmt.Sprintf("已撤销移动 %d 份文档", restoredCount))
	}
}

func (c *controller) expandAncestors(dirRel string) {
	if dirRel == "" {
		return
	}
	parts := strings.Split(dirRel, "/")
	changed := false
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		if !c.expandedDirs[prefix] {
			c.expandedDirs[prefix] = true
			changed = true
		}
	}
	if changed {
		c.expandRev++
	}
}

// buildFilteredFlatTree flattens the folder tree. When query is non-empty, it keeps
// every matching folder along with its full ancestor chain (auto-expanded) so deep
// hierarchies stay crystal clear instead of losing parent context.
func buildFilteredFlatTree(roots []*wd.FolderNode, expanded map[string]bool, query string) []flatTreeRow {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		out := make([]flatTreeRow, 0, len(roots)*2)
		var walk func(nodes []*wd.FolderNode)
		walk = func(nodes []*wd.FolderNode) {
			for _, n := range nodes {
				hasCh := len(n.Children) > 0
				exp := hasCh && expanded[n.RelPath]
				out = append(out, flatTreeRow{node: n, hasChildren: hasCh, expanded: exp})
				if exp {
					walk(n.Children)
				}
			}
		}
		walk(roots)
		return out
	}

	matchMemo := make(map[string]bool)
	var subtreeMatches func(n *wd.FolderNode) bool
	subtreeMatches = func(n *wd.FolderNode) bool {
		if v, ok := matchMemo[n.RelPath]; ok {
			return v
		}
		hit := strings.Contains(strings.ToLower(n.DisplayName), q) || strings.Contains(strings.ToLower(n.RelPath), q)
		for _, ch := range n.Children {
			if subtreeMatches(ch) {
				hit = true
			}
		}
		matchMemo[n.RelPath] = hit
		return hit
	}

	var out []flatTreeRow
	var walkFiltered func(nodes []*wd.FolderNode)
	walkFiltered = func(nodes []*wd.FolderNode) {
		for _, n := range nodes {
			if !subtreeMatches(n) {
				continue
			}
			hasCh := len(n.Children) > 0
			childMatch := false
			for _, ch := range n.Children {
				if subtreeMatches(ch) {
					childMatch = true
					break
				}
			}
			out = append(out, flatTreeRow{node: n, hasChildren: hasCh, expanded: childMatch})
			if childMatch {
				walkFiltered(n.Children)
			}
		}
	}
	walkFiltered(roots)
	return out
}

func (c *controller) beginMoveDocs(docIDs []string) {
	if c.deps.Service == nil || len(docIDs) == 0 {
		return
	}
	valid := make([]string, 0, len(docIDs))
	firstDir := ""
	for _, id := range docIDs {
		if d, ok := c.deps.Service.GetDocument(id); ok && !d.CloudOnly {
			valid = append(valid, id)
			if len(valid) == 1 {
				firstDir = d.DirRel
			}
		}
	}
	if len(valid) == 0 {
		c.showToast("纯云端占位文件请先同步到本地后再移动")
		return
	}
	c.clearInlineListBars()
	c.moveModalOpen = true
	c.moveModalDocIDs = valid
	c.moveModalFolderRel = ""
	c.moveModalTargetDir = firstDir
	c.moveModalTargetSet = false
	c.moveModalSearch = ""
	c.moveModalFocusSearch = true
	c.moveModalNewFolderOpen = false
	c.moveModalNewFolderName = ""
	c.initMoveModalExpansion(firstDir)
	c.invalidate()
}

func (c *controller) beginMoveFolder(dirRel string) {
	if c.deps.Service == nil || strings.TrimSpace(dirRel) == "" {
		return
	}
	c.clearInlineListBars()
	c.moveModalOpen = true
	c.moveModalDocIDs = nil
	c.moveModalFolderRel = dirRel
	c.moveModalTargetDir = parentRelPath(dirRel)
	c.moveModalTargetSet = false
	c.moveModalSearch = ""
	c.moveModalFocusSearch = true
	c.moveModalNewFolderOpen = false
	c.moveModalNewFolderName = ""
	c.initMoveModalExpansion(parentRelPath(dirRel))
	c.invalidate()
}

func (c *controller) initMoveModalExpansion(focusDir string) {
	exp := make(map[string]bool, len(c.expandedDirs)+4)
	for rel, v := range c.expandedDirs {
		if v {
			exp[rel] = true
		}
	}
	if focusDir != "" {
		parts := strings.Split(focusDir, "/")
		for i := range parts {
			exp[strings.Join(parts[:i+1], "/")] = true
		}
	}
	c.moveModalExpanded = exp
}

func (c *controller) closeMoveModal() {
	c.moveModalOpen = false
	c.moveModalDocIDs = nil
	c.moveModalFolderRel = ""
	c.moveModalTargetDir = ""
	c.moveModalTargetSet = false
	c.moveModalSearch = ""
	c.moveModalNewFolderOpen = false
	c.moveModalNewFolderName = ""
}

func (c *controller) renderMoveTreeModal(ctx *ui.Context) {
	if !c.moveModalOpen || c.deps.Service == nil {
		return
	}
	isFolderMove := c.moveModalFolderRel != ""
	var title, subtitle, currentDir string
	if isFolderMove {
		title = "移动文件夹「" + filepath.Base(c.moveModalFolderRel) + "」"
		currentDir = parentRelPath(c.moveModalFolderRel)
		subtitle = "当前位于：" + displayDirTarget(currentDir)
	} else if len(c.moveModalDocIDs) == 1 {
		doc, ok := c.deps.Service.GetDocument(c.moveModalDocIDs[0])
		if !ok {
			c.closeMoveModal()
			return
		}
		title = "移动「" + doc.Name + "」"
		currentDir = doc.DirRel
		subtitle = "当前位于：" + displayDirTarget(currentDir)
	} else {
		title = fmt.Sprintf("批量移动 %d 份文档", len(c.moveModalDocIDs))
		subtitle = "选择目标目录树节点，支持一键撤销"
		currentDir = "\x00" // multiple sources may be in different dirs
	}

	// Ensure uncompacted full folder tree is cached for the Move Tree Modal so every
	// intermediate folder (even single-child parents) is individually selectable.
	rev := c.deps.Service.Revision()
	if c.moveModalTreeRev != rev || c.moveModalTreeWS != c.activeWorkspaceID || c.moveModalTree == nil {
		c.moveModalTree = c.deps.Service.FullFolderTree(c.activeWorkspaceID)
		c.moveModalTreeRev = rev
		c.moveModalTreeWS = c.activeWorkspaceID
	}

	// Build filtered hierarchical entries
	filtered := buildFilteredFlatTree(c.moveModalTree, c.moveModalExpanded, c.moveModalSearch)
	entries := make([]moveTreeEntry, 0, len(filtered)+1)
	q := strings.ToLower(strings.TrimSpace(c.moveModalSearch))
	if q == "" || strings.Contains("工作区根目录root", q) {
		entries = append(entries, moveTreeEntry{
			isRoot:      true,
			relPath:     "",
			displayName: "工作区根目录",
			depth:       0,
			docCount:    c.cachedStats.TotalDocs,
			isCurrent:   currentDir == "",
		})
	}
	for _, row := range filtered {
		n := row.node
		disabled := false
		if isFolderMove && (n.RelPath == c.moveModalFolderRel || strings.HasPrefix(n.RelPath, c.moveModalFolderRel+"/")) {
			disabled = true
		}
		entries = append(entries, moveTreeEntry{
			relPath:     n.RelPath,
			displayName: n.DisplayName,
			depth:       n.Depth + 1,
			docCount:    n.DocCount,
			access:      n.Access,
			hasChildren: row.hasChildren,
			expanded:    row.expanded,
			disabled:    disabled,
			isCurrent:   n.RelPath == currentDir,
		})
	}

	canConfirm := c.moveModalTargetSet && c.moveModalTargetDir != currentDir
	if isFolderMove && (c.moveModalTargetDir == c.moveModalFolderRel || strings.HasPrefix(c.moveModalTargetDir, c.moveModalFolderRel+"/")) {
		canConfirm = false
	}

	// Backdrop overlay (click outside card to cancel)
	backdrop := ui.Column(ctx.Key("move-modal-backdrop")).
		Absolute().Top(0).Right(0).Bottom(0).Left(0).
		Background(ui.RGBA(28, 25, 23, 0.36)).
		AlignItems(ui.Center).Justify(ui.Center)

	backdrop.Children(func() {
		card := ui.Column(ctx.Key("move-modal-card")).
			Width(560).
			MaxHeight(580).
			Radius(10).
			Background(pal.canvas).
			Border(1, pal.borderStrong).
			Shadow(0, 18, 48, 0, ui.RGBA(28, 25, 23, 0.22)).
			Clip()

		card.Children(func() {
			// 1. Header
			ui.Row(ctx).
				Padding(14, 18, 12, 18).Gap(10).
				AlignItems(ui.Center).AlignSelf(ui.Stretch).
				Background(pal.toolbar).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Row(ctx).Size(32, 32).Radius(7).Background(pal.accentBg).Border(1, pal.accentBorder).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
						ui.Icon(ctx, lucide.FolderInput()).Size(16, 16).TextColor(pal.accent)
					})
					ui.Column(ctx).Gap(2).Grow(1).MinWidth(0).Children(func() {
						ui.Text(ctx, title).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
						ui.Text(ctx, subtitle).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
					})
					closeBtn := ui.ButtonBase(ctx.Key("mm-close")).Size(26, 26).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if closeBtn.Hovered() {
						closeBtn.Background(pal.hover)
					}
					closeBtn.Children(func() {
						ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(pal.inkSecondary)
					})
					if closeBtn.Clicked() {
						c.closeMoveModal()
						c.invalidate()
					}
				})

			// 2. Search bar + quick expand/collapse + new subfolder trigger
			ui.Column(ctx).Padding(12, 18, 8, 18).Gap(8).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					inp := field.Input(ctx.Key("mm-search"), &c.moveModalSearch, field.InputProps{
						Size:        theme.Small,
						Placeholder: "搜索目录名快速定位（保留树形层级）…",
						Prefix:      lucide.Search(),
					}).Grow(1)
					if c.moveModalFocusSearch {
						inp.Focus()
						c.moveModalFocusSearch = false
					}
					if inp.Changed() {
						c.invalidate()
					}
					if obsidianButton(ctx.Key("mm-exp-all"), "全展开", false).Height(28).Clicked() {
						var expandAll func(nodes []*wd.FolderNode)
						expandAll = func(nodes []*wd.FolderNode) {
							for _, n := range nodes {
								if len(n.Children) > 0 {
									c.moveModalExpanded[n.RelPath] = true
									expandAll(n.Children)
								}
							}
						}
						expandAll(c.moveModalTree)
						c.invalidate()
					}
					if obsidianButton(ctx.Key("mm-col-all"), "全收起", false).Height(28).Clicked() {
						c.moveModalExpanded = make(map[string]bool)
						c.invalidate()
					}
				})

				// Quick access chips: Recent Move Destinations + Pinned Projects
				if q == "" {
					type quickChip struct {
						rel   string
						label string
						isPin bool
					}
					var chips []quickChip
					seen := make(map[string]bool)
					for _, rel := range c.recentMoveDirsByWS[c.activeWorkspaceID] {
						if isFolderMove && (rel == c.moveModalFolderRel || strings.HasPrefix(rel, c.moveModalFolderRel+"/")) {
							continue
						}
						if seen[rel] {
							continue
						}
						seen[rel] = true
						lbl := "根目录"
						if rel != "" {
							lbl = filepath.Base(rel)
						}
						chips = append(chips, quickChip{rel: rel, label: lbl})
					}
					for _, p := range c.cachedPins {
						if len(chips) >= 6 {
							break
						}
						if isFolderMove && (p.RelPath == c.moveModalFolderRel || strings.HasPrefix(p.RelPath, c.moveModalFolderRel+"/")) {
							continue
						}
						if seen[p.RelPath] {
							continue
						}
						seen[p.RelPath] = true
						chips = append(chips, quickChip{rel: p.RelPath, label: p.Name, isPin: true})
					}
					if len(chips) > 0 {
						ui.Row(ctx).Gap(5).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "快捷目标：").FontSize(11).TextColor(pal.inkMuted).SingleLine()
							for _, ch := range chips {
								ch := ch
								sel := c.moveModalTargetSet && c.moveModalTargetDir == ch.rel
								pill := ui.Row(ctx.Key("mm-q-"+ch.rel)).
									Height(22).Padding(0, 8).Gap(4).Radius(5).
									AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if sel {
									pill.Background(pal.accent)
								} else {
									pill.Background(pal.subtle).Border(1, pal.border)
									if pill.Hovered() {
										pill.Background(pal.selected).BorderColor(pal.accentBorder)
									}
								}
								pill.Children(func() {
									icCol := pal.accent
									fg := pal.inkSecondary
									if sel {
										icCol = pal.white
										fg = pal.white
									}
									if ch.isPin {
										ui.Icon(ctx, lucide.Pin()).Size(10, 10).TextColor(icCol)
									} else {
										ui.Icon(ctx, lucide.Clock()).Size(10, 10).TextColor(icCol)
									}
									ui.Text(ctx, ch.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
								})
								if pill.Clicked() {
									c.moveModalTargetDir = ch.rel
									c.moveModalTargetSet = true
									c.initMoveModalExpansion(ch.rel)
									c.invalidate()
								}
							}
						})
					}
				}
			})

			// 3. Virtualized Interactive Directory Tree
			ui.Column(ctx).
				Height(310).
				Margin(0, 18, 0, 18).
				Radius(7).
				Background(pal.rail).
				Border(1, pal.border).
				AlignSelf(ui.Stretch).
				Clip().
				Children(func() {
					if len(entries) == 0 {
						ui.Column(ctx).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
							ui.Icon(ctx, lucide.FolderSearch()).Size(24, 24).TextColor(pal.inkMuted)
							ui.Text(ctx, "没有匹配的目录").FontSize(12).TextColor(pal.inkMuted)
						})
						return
					}
					c.moveModalListState.Key = func(i int) any {
						if i >= 0 && i < len(entries) {
							if entries[i].isRoot {
								return "__root__"
							}
							return entries[i].relPath
						}
						return i
					}
					ui.List(ctx, &c.moveModalListState, len(entries), func(idx int) {
						if idx < 0 || idx >= len(entries) {
							return
						}
						e := entries[idx]
						selected := c.moveModalTargetSet && c.moveModalTargetDir == e.relPath
						indent := float32(10 + min(e.depth, 7)*18)

						row := ui.Row(ctx.Key("mm-row-"+e.relPath)).
							Height(30).
							Padding(0, 10, 0, indent).
							Gap(4).
							AlignItems(ui.Center).
							AlignSelf(ui.Stretch)
						if !e.disabled {
							row.Cursor(ui.CursorPointer)
						}
						if selected {
							row.Background(pal.selected).BorderWidth(0, 0, 0, 3).BorderColor(pal.accent)
						} else if !e.disabled && row.Hovered() {
							row.Background(pal.hover)
						}

						row.Children(func() {
							if e.hasChildren {
								chev := ui.ButtonBase(ctx.Key("mm-chev-"+e.relPath)).
									Size(18, 22).Radius(4).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if chev.Hovered() {
									chev.Background(pal.selected)
								}
								chev.Children(func() {
									if e.expanded {
										ui.Icon(ctx, lucide.ChevronDown()).Size(12, 12).TextColor(pal.inkMuted)
									} else {
										ui.Icon(ctx, lucide.ChevronRight()).Size(12, 12).TextColor(pal.inkMuted)
									}
								})
								if chev.Clicked() {
									if c.moveModalExpanded[e.relPath] {
										delete(c.moveModalExpanded, e.relPath)
									} else {
										c.moveModalExpanded[e.relPath] = true
									}
									c.invalidate()
								}
							} else {
								ui.Box(ctx).Width(18).Height(22).Shrink(0)
							}

							body := ui.Row(ctx.Key("mm-body-"+e.relPath)).
								FillHeight().Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center)
							body.Children(func() {
								icColor := pal.inkSecondary
								if e.disabled {
									icColor = pal.inkMuted
								} else if selected || e.expanded {
									icColor = pal.accent
								}
								switch {
								case e.isRoot:
									ui.Icon(ctx, lucide.HardDrive()).Size(13, 13).TextColor(icColor)
								case e.access == wd.AccessDeny:
									ui.Icon(ctx, lucide.Lock()).Size(13, 13).TextColor(pal.crimson)
								case e.expanded:
									ui.Icon(ctx, lucide.FolderOpen()).Size(13, 13).TextColor(icColor)
								default:
									ui.Icon(ctx, lucide.Folder()).Size(13, 13).TextColor(icColor)
								}

								fg := pal.inkPrimary
								fw := 400
								if e.disabled {
									fg = pal.inkMuted
								} else if selected {
									fg = pal.accentText
									fw = 600
								}
								ui.Text(ctx, e.displayName).FontSize(13).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

								if e.isCurrent {
									ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, "当前位置").FontSize(10).TextColor(pal.inkMuted).SingleLine()
									})
								} else if e.disabled {
									ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, "不可选").FontSize(10).TextColor(pal.inkMuted).SingleLine()
									})
								} else if selected {
									ui.Icon(ctx, lucide.Check()).Size(13, 13).TextColor(pal.accent).Shrink(0)
								}
								if e.docCount > 0 {
									ui.Text(ctx, fmt.Sprintf("%d", e.docCount)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine().Shrink(0)
								}
							})
							if !e.disabled {
								if body.DoubleClicked() {
									if e.hasChildren {
										if c.moveModalExpanded[e.relPath] {
											delete(c.moveModalExpanded, e.relPath)
										} else {
											c.moveModalExpanded[e.relPath] = true
										}
										c.moveModalTargetDir = e.relPath
										c.moveModalTargetSet = true
										c.invalidate()
									} else if e.relPath != currentDir {
										if isFolderMove {
											c.executeMoveFolder(c.moveModalFolderRel, e.relPath)
										} else {
											c.executeMoveDocs(c.moveModalDocIDs, e.relPath)
										}
									}
								} else if body.Clicked() {
									c.moveModalTargetDir = e.relPath
									c.moveModalTargetSet = true
									c.invalidate()
								}
							}
						})
					}).Fill().Grow(1).MinHeight(0)
				})

			// 4. Optional inline "Create subfolder inside selected target" bar
			ui.Column(ctx).Padding(8, 18, 0, 18).Gap(6).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
				if c.moveModalNewFolderOpen {
					ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						inp := field.Input(ctx.Key("mm-newdir-inp"), &c.moveModalNewFolderName, field.InputProps{
							Size:        theme.Small,
							Placeholder: "在「" + displayDirTarget(c.moveModalTargetDir) + "」下新建文件夹…",
						}).Grow(1)
						sub := inp.Submitted()
						if inp.Changed() {
							c.invalidate()
						}
						if obsidianButton(ctx.Key("mm-newdir-ok"), "创建并选中", true).Height(26).Clicked() || sub {
							parent := c.moveModalTargetDir
							if rel, err := c.deps.Service.CreateFolder(c.activeWorkspaceID, parent, c.moveModalNewFolderName); err != nil {
								c.showToast(err.Error())
							} else {
								if parent != "" {
									c.moveModalExpanded[parent] = true
									c.expandedDirs[parent] = true
									c.expandRev++
								}
								c.moveModalTargetDir = rel
								c.moveModalTargetSet = true
								c.moveModalNewFolderOpen = false
								c.moveModalNewFolderName = ""
								c.invalidate()
							}
						}
						if obsidianButton(ctx.Key("mm-newdir-cancel"), "取消", false).Height(26).Clicked() {
							c.moveModalNewFolderOpen = false
							c.moveModalNewFolderName = ""
							c.invalidate()
						}
					})
				} else {
					newDirBtn := ui.Row(ctx.Key("mm-newdir-open")).Height(24).Padding(0, 6).Gap(5).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if newDirBtn.Hovered() {
						newDirBtn.Background(pal.subtle)
					}
					newDirBtn.Children(func() {
						ui.Icon(ctx, lucide.FolderPlus()).Size(13, 13).TextColor(pal.accent)
						ui.Text(ctx, "在所选目录下新建子文件夹…").FontSize(12).FontWeight(500).TextColor(pal.accentText).SingleLine()
					})
					if newDirBtn.Clicked() {
						c.moveModalNewFolderOpen = true
						c.moveModalNewFolderName = ""
						c.invalidate()
					}
				}
			})

			// 5. Footer: Live target breadcrumb + Cancel / Confirm
			ui.Row(ctx).
				Padding(12, 18, 14, 18).Gap(10).
				AlignItems(ui.Center).AlignSelf(ui.Stretch).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).
				Margin(8, 0, 0, 0).
				Background(pal.toolbar).Shrink(0).
				Children(func() {
					destLabel := "请在上方目录树点击目标位置"
					destCol := pal.inkMuted
					if c.moveModalTargetSet {
						destLabel = "目标：" + displayDirTarget(c.moveModalTargetDir)
						destCol = pal.inkSecondary
					}
					ui.Text(ctx, destLabel).FontSize(12).TextColor(destCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

					if obsidianButton(ctx.Key("mm-cancel"), "取消", false).Height(28).Clicked() {
						c.closeMoveModal()
						c.invalidate()
					}
					confirmBtn := ui.ButtonBase(ctx.Key("mm-confirm")).
						Height(28).Padding(0, 14).Radius(6).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0)
					if canConfirm {
						confirmBtn.Background(pal.accent).Cursor(ui.CursorPointer)
						if confirmBtn.Hovered() {
							confirmBtn.Background(pal.accentHover)
						}
					} else {
						confirmBtn.Background(pal.borderStrong)
					}
					confirmBtn.Children(func() {
						ui.Text(ctx, "移动到此处").FontSize(12).FontWeight(600).TextColor(pal.white).SingleLine()
					})
					if confirmBtn.Clicked() && canConfirm {
						if isFolderMove {
							c.executeMoveFolder(c.moveModalFolderRel, c.moveModalTargetDir)
						} else {
							c.executeMoveDocs(c.moveModalDocIDs, c.moveModalTargetDir)
						}
					}
				})
		})
	})
}
