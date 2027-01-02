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

const modalRootTreeKey = "__root__"

type modalDirTreeNode struct {
	key         string
	isRoot      bool
	relPath     string
	displayName string
	docCount    int
	access      wd.DirAccess
	disabled    bool
	isCurrent   bool
	children    []*modalDirTreeNode
}

func buildModalDirTree(roots []*wd.FolderNode, query, currentDir, forbidSubtreeRel string, rootDocCount int) ([]*modalDirTreeNode, []string) {
	q := strings.ToLower(strings.TrimSpace(query))

	var expandMatches []string
	var filterNode func(n *wd.FolderNode) (*modalDirTreeNode, bool)
	filterNode = func(n *wd.FolderNode) (*modalDirTreeNode, bool) {
		var keptChildren []*modalDirTreeNode
		childMatched := false
		for _, ch := range n.Children {
			if cn, ok := filterNode(ch); ok {
				keptChildren = append(keptChildren, cn)
				childMatched = true
			}
		}
		selfMatched := q == "" ||
			strings.Contains(strings.ToLower(n.DisplayName), q) ||
			strings.Contains(strings.ToLower(n.RelPath), q)
		if !selfMatched && !childMatched {
			return nil, false
		}
		if q != "" && childMatched {
			expandMatches = append(expandMatches, n.RelPath)
		}
		disabled := forbidSubtreeRel != "" &&
			(n.RelPath == forbidSubtreeRel || strings.HasPrefix(n.RelPath, forbidSubtreeRel+"/"))
		return &modalDirTreeNode{
			key:         n.RelPath,
			relPath:     n.RelPath,
			displayName: n.DisplayName,
			docCount:    n.DocCount,
			access:      n.Access,
			disabled:    disabled,
			isCurrent:   n.RelPath == currentDir,
			children:    keptChildren,
		}, true
	}

	var topChildren []*modalDirTreeNode
	for _, r := range roots {
		if cn, ok := filterNode(r); ok {
			topChildren = append(topChildren, cn)
		}
	}

	rootMatched := q == "" || strings.Contains("工作区根目录root", q) || len(topChildren) > 0
	if !rootMatched {
		return nil, expandMatches
	}
	if q != "" && len(topChildren) > 0 {
		expandMatches = append(expandMatches, modalRootTreeKey)
	}
	rootNode := &modalDirTreeNode{
		key:         modalRootTreeKey,
		isRoot:      true,
		relPath:     "",
		displayName: "工作区根目录",
		docCount:    rootDocCount,
		isCurrent:   currentDir == "",
		children:    topChildren,
	}
	return []*modalDirTreeNode{rootNode}, expandMatches
}

func modalKeyToRel(key string) string {
	if key == modalRootTreeKey {
		return ""
	}
	return key
}

func modalRelToKey(rel string) string {
	if rel == "" {
		return modalRootTreeKey
	}
	return rel
}

func (c *controller) isDocSelected(docID string) bool {
	if docID == "" {
		return false
	}
	if c.selectedDocIDs.Len() > 0 {
		return c.selectedDocIDs.Has(docID)
	}
	return c.selectedDocID.Get() == docID
}

func (c *controller) selectedDocIDList() []string {
	if c.selectedDocIDs.PeekLen() == 0 {
		if id := c.selectedDocID.Peek(); id != "" {
			return []string{id}
		}
		return nil
	}
	keys := c.selectedDocIDs.PeekKeys()
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, h := range c.lastHits {
		if c.selectedDocIDs.PeekHas(h.Doc.ID) {
			out = append(out, h.Doc.ID)
			seen[h.Doc.ID] = true
		}
	}
	for _, id := range keys {
		if !seen[id] {
			out = append(out, id)
		}
	}
	return out
}

func (c *controller) clearMultiSelect() {
	if c.selectedDocIDs.PeekLen() > 0 {
		c.selectedDocIDs.Clear()
	}
}

func (c *controller) handleDocCardClick(d wd.Document, mods ui.Modifiers) {
	switch {
	case mods&(ui.Ctrl|ui.Cmd) != 0:
		cur := c.selectedDocID.Peek()
		if c.selectedDocIDs.PeekLen() == 0 && cur != "" && cur != d.ID {
			c.selectedDocIDs.Add(cur)
		}
		if c.selectedDocIDs.PeekHas(d.ID) {
			c.selectedDocIDs.Delete(d.ID)
		} else {
			c.selectedDocIDs.Add(d.ID)
			c.selectionAnchorID = d.ID
		}
	case mods&ui.Shift != 0:
		anchor := c.selectionAnchorID
		if anchor == "" {
			anchor = c.selectedDocID.Peek()
		}
		startIdx, endIdx := -1, -1
		for i, h := range c.lastHits {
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
			sel := make([]string, 0, endIdx-startIdx+1)
			for i := startIdx; i <= endIdx; i++ {
				sel = append(sel, c.lastHits[i].Doc.ID)
			}
			c.selectedDocIDs.Replace(sel...)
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
	if c.selectedDocIDs.PeekLen() > 1 && c.selectedDocIDs.PeekHas(d.ID) {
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
		return parentRelPath(p.FolderRel) != targetDirRel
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

func (c *controller) cancelDragHoverDir() {
	c.mu.Lock()
	c.dragHoverDir = ""
	if c.dragHoverTimer != nil {
		c.dragHoverTimer.Stop()
		c.dragHoverTimer = nil
	}
	c.mu.Unlock()
}

func (c *controller) noteDragHoverDir(relPath string, hasChildren, expanded bool) {
	if !hasChildren || expanded {
		c.mu.Lock()
		if c.dragHoverDir == relPath {
			c.dragHoverDir = ""
			if c.dragHoverTimer != nil {
				c.dragHoverTimer.Stop()
				c.dragHoverTimer = nil
			}
		}
		c.mu.Unlock()
		return
	}
	c.mu.Lock()
	if c.dragHoverDir == relPath {
		c.mu.Unlock()
		return
	}
	c.dragHoverDir = relPath
	if c.dragHoverTimer != nil {
		c.dragHoverTimer.Stop()
	}
	target := relPath
	c.dragHoverTimer = time.AfterFunc(550*time.Millisecond, func() {
		c.mu.Lock()
		still := c.dragHoverDir == target
		if still {
			c.dragHoverDir = ""
			c.dragHoverTimer = nil
		}
		c.mu.Unlock()
		if still {
			c.post(func() {
				c.toggleDirExpanded(target)
			})
		}
	})
	c.mu.Unlock()
}

func (c *controller) executeDragDrop(p workdocDragPayload, targetDirRel string) {
	c.cancelDragHoverDir()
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

	wsID := c.activeWorkspaceID.Peek()
	c.recordRecentMoveTarget(wsID, targetDirRel)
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
		workspaceID: wsID,
		docs:        movedItems,
	})
}

func (c *controller) executeMoveFolder(srcDirRel, targetParentRel string) {
	if c.deps.Service == nil || srcDirRel == "" {
		return
	}
	wsID := c.activeWorkspaceID.Peek()
	oldParent := parentRelPath(srcDirRel)
	newRel, err := c.deps.Service.MoveFolder(wsID, srcDirRel, targetParentRel)
	if err != nil {
		c.showToast(err.Error())
		return
	}
	c.closeMoveModal()
	if newRel == srcDirRel {
		return
	}

	curDir := c.activeDirRel.Peek()
	if curDir == srcDirRel {
		c.activeDirRel.Set(newRel)
	} else if strings.HasPrefix(curDir, srcDirRel+"/") {
		c.activeDirRel.Set(newRel + strings.TrimPrefix(curDir, srcDirRel))
	}

	oldKeys := c.expandedDirs.PeekKeys()
	nextExp := make([]string, 0, len(oldKeys)+2)
	for _, rel := range oldKeys {
		if rel == srcDirRel {
			nextExp = append(nextExp, newRel)
		} else if strings.HasPrefix(rel, srcDirRel+"/") {
			nextExp = append(nextExp, newRel+strings.TrimPrefix(rel, srcDirRel))
		} else {
			nextExp = append(nextExp, rel)
		}
	}
	c.expandedDirs.Replace(nextExp...)
	c.expandAncestors(targetParentRel)
	c.recordRecentMoveTarget(wsID, targetParentRel)
	c.persistUIState()

	c.showUndoToast(
		fmt.Sprintf("已移动文件夹「%s」至 %s", filepath.Base(newRel), displayDirTarget(targetParentRel)),
		moveUndoRecord{
			workspaceID:  wsID,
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

	if rec.isFolder {
		restored, err := c.deps.Service.MoveFolder(rec.workspaceID, rec.newFolderRel, rec.oldParentRel)
		if err != nil {
			c.showToast("撤销失败：" + err.Error())
			return
		}
		curDir := c.activeDirRel.Peek()
		if curDir == rec.newFolderRel {
			c.activeDirRel.Set(restored)
		} else if strings.HasPrefix(curDir, rec.newFolderRel+"/") {
			c.activeDirRel.Set(restored + strings.TrimPrefix(curDir, rec.newFolderRel))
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
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		c.expandedDirs.Add(prefix)
	}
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
	c.moveModalDocIDs.Set(valid)
	c.moveModalFolderRel.Set("")
	c.moveModalTargetDir.Set(firstDir)
	c.moveModalTargetSet.Set(false)
	c.moveModalSearch.Set("")
	c.moveModalNewFolderOpen.Set(false)
	c.moveModalNewFolderName.Set("")
	c.initMoveModalExpansion(firstDir)
	c.moveModalOpen.Set(true)
}

func (c *controller) beginMoveFolder(dirRel string) {
	if c.deps.Service == nil || strings.TrimSpace(dirRel) == "" {
		return
	}
	c.clearInlineListBars()
	parent := parentRelPath(dirRel)
	c.moveModalDocIDs.Set(nil)
	c.moveModalFolderRel.Set(dirRel)
	c.moveModalTargetDir.Set(parent)
	c.moveModalTargetSet.Set(false)
	c.moveModalSearch.Set("")
	c.moveModalNewFolderOpen.Set(false)
	c.moveModalNewFolderName.Set("")
	c.initMoveModalExpansion(parent)
	c.moveModalOpen.Set(true)
}

func (c *controller) initMoveModalExpansion(focusDir string) {
	keys := append([]string{modalRootTreeKey}, c.expandedDirs.PeekKeys()...)
	if focusDir != "" {
		parts := strings.Split(focusDir, "/")
		for i := range parts {
			keys = append(keys, strings.Join(parts[:i+1], "/"))
		}
	}
	c.moveModalExpanded.Replace(keys...)
}

func (c *controller) closeMoveModal() {
	c.moveModalOpen.Set(false)
	c.moveModalDocIDs.Set(nil)
	c.moveModalFolderRel.Set("")
	c.moveModalTargetDir.Set("")
	c.moveModalTargetSet.Set(false)
	c.moveModalSearch.Set("")
	c.moveModalNewFolderOpen.Set(false)
	c.moveModalNewFolderName.Set("")
}

type moveModalMeta struct {
	isFolderMove bool
	folderRel    string
	docIDs       []string
	title        string
	subtitle     string
	currentDir   string
	missingDoc   bool
}

func (c *controller) renderMoveTreeModal() {
	if c.deps.Service == nil {
		return
	}
	ui.Dialog(c.moveModalOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(560),
			s.MaxHeight(600),
			s.Padding(0),
			s.Gap(0),
			s.Radius(10),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(28, 25, 23, 0.22)}),
			s.Overflow(s.Clip),
		)

		metaMemo := ui.NewMemoFunc(func() moveModalMeta {
			_ = c.svcRev.Get()
			fRel := c.moveModalFolderRel.Get()
			ids := c.moveModalDocIDs.Get()
			if fRel != "" {
				cur := parentRelPath(fRel)
				return moveModalMeta{
					isFolderMove: true,
					folderRel:    fRel,
					title:        "移动文件夹「" + filepath.Base(fRel) + "」",
					subtitle:     "当前位于：" + displayDirTarget(cur),
					currentDir:   cur,
				}
			}
			if len(ids) == 1 {
				doc, ok := c.deps.Service.GetDocument(ids[0])
				if !ok {
					return moveModalMeta{missingDoc: true}
				}
				return moveModalMeta{
					docIDs:     ids,
					title:      "移动「" + doc.Name + "」",
					subtitle:   "当前位于：" + displayDirTarget(doc.DirRel),
					currentDir: doc.DirRel,
				}
			}
			return moveModalMeta{
				docIDs:     ids,
				title:      fmt.Sprintf("批量移动 %d 份文档", len(ids)),
				subtitle:   "选择目标目录树节点，支持一键撤销",
				currentDir: "\x00",
			}
		}, nil)

		ui.Watch(func() bool { return metaMemo.Get().missingDoc }, func(missing, _ bool) {
			if missing {
				c.closeMoveModal()
			}
		})

		rawTreeMemo := ui.NewMemoFunc(func() []*wd.FolderNode {
			_ = c.svcRev.Get()
			return c.deps.Service.FullFolderTree(c.activeWorkspaceID.Get())
		}, nil)

		statsMemo := ui.NewMemoFunc(func() wd.ServiceStats {
			_ = c.svcRev.Get()
			return c.deps.Service.Stats(c.activeWorkspaceID.Get())
		}, nil)

		pinsMemo := ui.NewMemoFunc(func() []wd.PinnedProject {
			_ = c.svcRev.Get()
			return c.deps.Service.PinnedProjects(c.activeWorkspaceID.Get())
		}, nil)

		type builtTree struct {
			roots         []*modalDirTreeNode
			expandMatches []string
		}
		treeMemo := ui.NewMemoFunc(func() builtTree {
			meta := metaMemo.Get()
			forbid := ""
			if meta.isFolderMove {
				forbid = meta.folderRel
			}
			roots, exp := buildModalDirTree(rawTreeMemo.Get(), c.moveModalSearch.Get(), meta.currentDir, forbid, statsMemo.Get().TotalDocs)
			return builtTree{roots: roots, expandMatches: exp}
		}, nil)

		treeRootsMemo := ui.NewMemoFunc(func() []*modalDirTreeNode {
			return treeMemo.Get().roots
		}, nil)

		// Auto-expand matching ancestor nodes when searching (in Watch, never during render).
		ui.Watch(func() string { return c.moveModalSearch.Get() }, func(q, _ string) {
			if strings.TrimSpace(q) != "" {
				for _, k := range treeMemo.Peek().expandMatches {
					c.moveModalExpanded.Add(k)
				}
			}
		})

		treeSel := ui.NewSignal("")
		ui.Watch(func() string {
			if !c.moveModalTargetSet.Get() {
				return ""
			}
			return modalRelToKey(c.moveModalTargetDir.Get())
		}, func(k, _ string) {
			if treeSel.Peek() != k {
				treeSel.Set(k)
			}
		})
		ui.Watch(treeSel.Get, func(k, _ string) {
			if k == "" {
				return
			}
			rel := modalKeyToRel(k)
			meta := metaMemo.Peek()
			if meta.isFolderMove && (rel == meta.folderRel || strings.HasPrefix(rel, meta.folderRel+"/")) {
				return
			}
			c.moveModalTargetDir.Set(rel)
			c.moveModalTargetSet.Set(true)
		})

		canConfirmFn := func() bool {
			if !c.moveModalTargetSet.Get() {
				return false
			}
			meta := metaMemo.Get()
			target := c.moveModalTargetDir.Get()
			if target == meta.currentDir {
				return false
			}
			if meta.isFolderMove && (target == meta.folderRel || strings.HasPrefix(target, meta.folderRel+"/")) {
				return false
			}
			return true
		}

		doConfirm := func() {
			if !c.moveModalTargetSet.Peek() {
				return
			}
			meta := metaMemo.Peek()
			target := c.moveModalTargetDir.Peek()
			if target == meta.currentDir {
				return
			}
			if meta.isFolderMove {
				if target == meta.folderRel || strings.HasPrefix(target, meta.folderRel+"/") {
					return
				}
				c.executeMoveFolder(meta.folderRel, target)
			} else {
				c.executeMoveDocs(meta.docIDs, target)
			}
		}

		// 1. Header
		ui.Row().Style(
			s.Padding(14, 18, 12, 18), s.Gap(10),
			s.Align(s.Center), s.AlignSelf(s.Stretch),
			s.Background(pal.toolbar), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(
				s.Width(32), s.Height(32), s.Radius(7),
				s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.FolderInput()).Style(s.Width(16), s.Height(16), s.TextColor(pal.accent))
			})
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(func() string { return metaMemo.Get().title }).
					Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
				ui.Text(func() string { return metaMemo.Get().subtitle }).
					Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
			ui.ButtonBase().Style(
				s.Width(26), s.Height(26), s.Radius(5),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(c.closeMoveModal).Children(func() {
				ui.Icon(lucide.X()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary))
			})
		})

		// 2. Search bar + expand/collapse + quick target chips
		ui.Column().Style(s.Padding(12, 18, 8, 18), s.Gap(8), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.SearchField(c.moveModalSearch).
					Placeholder("搜索目录名快速定位（保留树形层级）…").
					Style(s.Grow(1), s.Height(28), s.FontSize(12))
				wdButton("全展开", false, func() {
					var keys []string
					keys = append(keys, modalRootTreeKey)
					var walk func(nodes []*wd.FolderNode)
					walk = func(nodes []*wd.FolderNode) {
						for _, n := range nodes {
							if len(n.Children) > 0 {
								keys = append(keys, n.RelPath)
								walk(n.Children)
							}
						}
					}
					walk(rawTreeMemo.Peek())
					c.moveModalExpanded.Replace(keys...)
				}, s.Height(28))
				wdButton("全收起", false, func() {
					c.moveModalExpanded.Replace(modalRootTreeKey)
				}, s.Height(28))
			})

			// Quick access chips: Recent Move Destinations + Pinned Projects
			ui.Show(func() bool { return strings.TrimSpace(c.moveModalSearch.Get()) == "" }, func() {
				ui.Dynamic(func() {
					wsID := c.activeWorkspaceID.Get()
					meta := metaMemo.Get()
					pins := pinsMemo.Get()
					type quickChip struct {
						rel   string
						label string
						isPin bool
					}
					var chips []quickChip
					seen := make(map[string]bool)
					for _, rel := range c.recentMoveDirsByWS[wsID] {
						if meta.isFolderMove && (rel == meta.folderRel || strings.HasPrefix(rel, meta.folderRel+"/")) {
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
					for _, p := range pins {
						if len(chips) >= 6 {
							break
						}
						if meta.isFolderMove && (p.RelPath == meta.folderRel || strings.HasPrefix(p.RelPath, meta.folderRel+"/")) {
							continue
						}
						if seen[p.RelPath] {
							continue
						}
						seen[p.RelPath] = true
						chips = append(chips, quickChip{rel: p.RelPath, label: p.Name, isPin: true})
					}
					if len(chips) == 0 {
						return
					}
					ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("快捷目标：").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
						for _, ch := range chips {
							ch := ch
							ui.Row().Style(
								s.Height(22), s.Padding(0, 8), s.Gap(4), s.Radius(5),
								s.Align(s.Center), s.Cursor(s.CursorPointer), s.BorderWidth(1),
								s.Dynamic(func() s.Attr {
									if c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == ch.rel {
										return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
									}
									return s.Of(s.Background(pal.subtle), s.BorderColor(pal.border), s.Hover(s.Background(pal.selected), s.BorderColor(pal.accentBorder)))
								}),
							).OnClick(func() {
								c.moveModalTargetDir.Set(ch.rel)
								c.moveModalTargetSet.Set(true)
								c.initMoveModalExpansion(ch.rel)
							}).Children(func() {
								ic := lucide.Clock()
								if ch.isPin {
									ic = lucide.Pin()
								}
								ui.Icon(ic).Style(s.Width(10), s.Height(10), s.Dynamic(func() s.Attr {
									if c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == ch.rel {
										return s.TextColor(pal.white)
									}
									return s.TextColor(pal.accent)
								}))
								ui.Text(ch.label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.NoWrap(true), s.Dynamic(func() s.Attr {
									if c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == ch.rel {
										return s.TextColor(pal.white)
									}
									return s.TextColor(pal.inkSecondary)
								}))
							})
						}
					})
				})
			})
		})

		// 3. Virtualized Native ui.Tree
		ui.Column().Style(
			s.Height(300), s.Margin(0, 18, 0, 18), s.Radius(7),
			s.Background(pal.rail), s.BorderWidth(1), s.BorderColor(pal.border),
			s.AlignSelf(s.Stretch), s.Overflow(s.Clip),
		).Children(func() {
			ui.Show(func() bool { return len(treeRootsMemo.Get()) == 0 }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(lucide.FolderSearch()).Style(s.Width(24), s.Height(24), s.TextColor(pal.inkMuted))
					ui.Text("没有匹配的目录").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
			}, func() {
				ui.Tree(
					treeRootsMemo,
					func(n *modalDirTreeNode) string { return n.key },
					func(n *modalDirTreeNode) []*modalDirTreeNode { return n.children },
					func(n *modalDirTreeNode, r ui.TreeRow) {
						ui.Row().Style(
							s.Width(s.Fill), s.Height(30), s.Padding(0, 8, 0, 2), s.Gap(6),
							s.Align(s.Center),
						).Children(func() {
							ui.Dynamic(func() {
								sel := c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == n.relPath
								icCol := pal.inkSecondary
								if n.disabled {
									icCol = pal.inkMuted
								} else if sel || r.Expanded() {
									icCol = pal.accent
								}
								switch {
								case n.isRoot:
									ui.Icon(lucide.HardDrive()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
								case n.access == wd.AccessDeny:
									ui.Icon(lucide.Lock()).Style(s.Width(13), s.Height(13), s.TextColor(pal.crimson), s.NoShrink(true))
								case r.Expanded():
									ui.Icon(lucide.FolderOpen()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
								default:
									ui.Icon(lucide.Folder()).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
								}
							})

							ui.Text(n.displayName).Style(
								s.FontSize(13), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
								s.Dynamic(func() s.Attr {
									if n.disabled {
										return s.Of(s.TextColor(pal.inkMuted), s.FontWeight(s.Regular))
									}
									if c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == n.relPath {
										return s.Of(s.TextColor(pal.accentText), s.FontWeight(s.Semibold))
									}
									return s.Of(s.TextColor(pal.inkPrimary), s.FontWeight(s.Regular))
								}),
							)

							if n.isCurrent {
								ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									ui.Text("当前位置").Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
								})
							} else if n.disabled {
								ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									ui.Text("不可选").Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
								})
							} else {
								ui.Show(func() bool {
									return c.moveModalTargetSet.Get() && c.moveModalTargetDir.Get() == n.relPath
								}, func() {
									ui.Icon(lucide.Check()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent), s.NoShrink(true))
								})
							}
							if n.docCount > 0 {
								ui.Text(fmt.Sprintf("%d", n.docCount)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))
							}
						})
					},
				).
					Expanded(c.moveModalExpanded).
					Select(treeSel).
					RowHeight(30).
					Indent(16).
					OnActivate(func(n *modalDirTreeNode) {
						if n.disabled {
							return
						}
						if len(n.children) > 0 {
							c.moveModalExpanded.Toggle(n.key)
							c.moveModalTargetDir.Set(n.relPath)
							c.moveModalTargetSet.Set(true)
							return
						}
						c.moveModalTargetDir.Set(n.relPath)
						c.moveModalTargetSet.Set(true)
						doConfirm()
					}).
					Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
			})
		})

		// 4. Optional inline "Create subfolder inside selected target" bar
		ui.Column().Style(s.Padding(8, 18, 0, 18), s.Gap(6), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Show(c.moveModalNewFolderOpen, func() {
				createSub := func() {
					parent := c.moveModalTargetDir.Peek()
					name := c.moveModalNewFolderName.Peek()
					if rel, err := c.deps.Service.CreateFolder(c.activeWorkspaceID.Peek(), parent, name); err != nil {
						c.showToast(err.Error())
					} else {
						c.moveModalExpanded.Add(modalRelToKey(parent))
						if parent != "" {
							c.expandedDirs.Add(parent)
						}
						c.moveModalTargetDir.Set(rel)
						c.moveModalTargetSet.Set(true)
						c.moveModalNewFolderOpen.Set(false)
						c.moveModalNewFolderName.Set("")
					}
				}
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.TextInput(c.moveModalNewFolderName).
						Placeholder("输入新文件夹名称…").
						OnSubmit(createSub).
						Style(s.Grow(1), s.Height(26), s.FontSize(12))
					wdButton("创建并选中", true, createSub, s.Height(26))
					wdButton("取消", false, func() {
						c.moveModalNewFolderOpen.Set(false)
						c.moveModalNewFolderName.Set("")
					}, s.Height(26))
				})
			}, func() {
				ui.Row().Style(
					s.Height(24), s.Padding(0, 6), s.Gap(5), s.Radius(4),
					s.Align(s.Center), s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.subtle)),
				).OnClick(func() {
					c.moveModalNewFolderOpen.Set(true)
					c.moveModalNewFolderName.Set("")
				}).Children(func() {
					ui.Icon(lucide.FolderPlus()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent))
					ui.Text("在所选目录下新建子文件夹…").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
				})
			})
		})

		// 5. Footer: Live target breadcrumb + Cancel / Confirm
		ui.Row().Style(
			s.Padding(12, 18, 14, 18), s.Gap(10),
			s.Align(s.Center), s.AlignSelf(s.Stretch),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.Margin(8, 0, 0, 0),
			s.Background(pal.toolbar), s.NoShrink(true),
		).Children(func() {
			ui.Text(func() string {
				if c.moveModalTargetSet.Get() {
					return "目标：" + displayDirTarget(c.moveModalTargetDir.Get())
				}
				return "请在上方目录树点击目标位置"
			}).Style(
				s.FontSize(12), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
				s.Dynamic(func() s.Attr {
					if c.moveModalTargetSet.Get() {
						return s.TextColor(pal.inkSecondary)
					}
					return s.TextColor(pal.inkMuted)
				}),
			)
			wdButton("取消", false, c.closeMoveModal, s.Height(28))
			wdButtonDyn(
				func() string { return "移动到此处" },
				func() bool { return true },
				func() bool { return !canConfirmFn() },
				doConfirm,
				s.Height(28),
			)
		})
	})
}
