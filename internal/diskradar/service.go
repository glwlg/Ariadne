package diskradar

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Service coordinates async disk scans, progressive live snapshots, cancellation,
// live filesystem watching, tree navigation, cached scan results, and
// whitelist-enforced Recycle Bin cleanup.
type Service struct {
	mu           sync.Mutex
	scanning     bool
	cancelFn     context.CancelFunc
	progress     ScanProgress
	lastResult   *ScanResult
	scanSeq      uint64
	stopWatcher  func()
	onLiveUpdate func(*ScanResult)

	// Debounced external FS change queue
	pendingMu      sync.Mutex
	pendingUpserts map[string]struct{}
	flushTimer     *time.Timer
	notifyTimer    *time.Timer
}

// NewService constructs a ready-to-use Disk Radar Service.
func NewService() *Service {
	return &Service{}
}

// ListDrives returns mounted volumes with capacity info.
func (s *Service) ListDrives() []DriveInfo {
	return ListDrives()
}

// SetOnLiveUpdate registers a callback invoked whenever the cached ScanResult
// is mutated live (e.g., in-app Recycle Bin deletion or external Explorer changes).
func (s *Service) SetOnLiveUpdate(cb func(*ScanResult)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onLiveUpdate = cb
	s.mu.Unlock()
}

// StopWatching stops any active live filesystem watcher cleanly.
func (s *Service) StopWatching() {
	if s == nil {
		return
	}
	s.mu.Lock()
	stop := s.stopWatcher
	s.stopWatcher = nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}

	s.pendingMu.Lock()
	if s.flushTimer != nil {
		s.flushTimer.Stop()
		s.flushTimer = nil
	}
	if s.notifyTimer != nil {
		s.notifyTimer.Stop()
		s.notifyTimer = nil
	}
	s.pendingUpserts = nil
	s.pendingMu.Unlock()
}

// Progress returns the latest scan progress snapshot.
func (s *Service) Progress() ScanProgress {
	if s == nil {
		return ScanProgress{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// LastResult returns the most recent ScanResult (may be nil).
func (s *Service) LastResult() *ScanResult {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastResult
}

// SetResult replaces the cached ScanResult (useful for testing or restoring snapshots).
func (s *Service) SetResult(res *ScanResult) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.lastResult = res
	s.mu.Unlock()
}

// CancelScan cancels any active in-flight scan and stops any live watcher cleanly.
func (s *Service) CancelScan() {
	if s == nil {
		return
	}
	s.StopWatching()
	s.mu.Lock()
	cancel := s.cancelFn
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	cancelNativeScan()
}

// StartScan launches an asynchronous scan of `root` (non-streaming wrapper).
func (s *Service) StartScan(
	root string,
	onProgress func(ScanProgress),
	onDone func(*ScanResult, error),
) error {
	return s.StartScanStreaming(root, onProgress, nil, onDone)
}

// StartScanStreaming launches an asynchronous scan of `root` that streams partial
// tree snapshots via `onSnapshot` while scanning so the Treemap renders progressively,
// and attaches a lightweight filesystem watcher upon completion so external deletions
// update the Treemap live.
func (s *Service) StartScanStreaming(
	root string,
	onProgress func(ScanProgress),
	onSnapshot func(*ScanResult),
	onDone func(*ScanResult, error),
) error {
	if s == nil {
		return errors.New("diskradar service is nil")
	}
	target := strings.TrimSpace(root)
	if target == "" {
		return errors.New("请先选择要扫描的磁盘或目录")
	}

	s.CancelScan()

	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()

	s.mu.Lock()
	s.scanSeq++
	seq := s.scanSeq
	s.scanning = true
	s.cancelFn = cancel
	s.progress = ScanProgress{
		Scanning: true,
		Root:     target,
	}
	s.mu.Unlock()

	if onProgress != nil {
		onProgress(ScanProgress{Scanning: true, Root: target})
	}

	go func() {
		res, err := s.ScanSyncStreaming(
			ctx,
			target,
			func(p ScanProgress) {
				p.ElapsedMs = uint64(time.Since(started).Milliseconds())
				s.mu.Lock()
				if s.scanSeq == seq {
					s.progress = p
				}
				s.mu.Unlock()
				if onProgress != nil {
					onProgress(p)
				}
			},
			func(snap *ScanResult) {
				if snap == nil || snap.Tree == nil {
					return
				}
				s.mu.Lock()
				stillActive := s.scanSeq == seq && s.scanning
				if stillActive {
					s.lastResult = snap
				}
				s.mu.Unlock()
				if stillActive && onSnapshot != nil {
					onSnapshot(snap)
				}
			},
		)

		var shouldWatchRoot string
		s.mu.Lock()
		if s.scanSeq == seq {
			s.scanning = false
			s.cancelFn = nil
			s.progress.Scanning = false
			s.progress.ElapsedMs = uint64(time.Since(started).Milliseconds())
			if err == nil && res != nil {
				s.lastResult = res
				s.progress.Files = res.TotalFiles
				s.progress.Dirs = res.TotalDirs
				s.progress.Bytes = res.TotalPhysical
				s.progress.Mode = res.Mode
				shouldWatchRoot = res.Root
			}
		}
		s.mu.Unlock()

		if shouldWatchRoot != "" {
			s.startWatchingRoot(shouldWatchRoot, seq)
		}

		if onDone != nil {
			onDone(res, err)
		}
	}()

	return nil
}

// ScanSync executes a synchronous scan of `root` using the native Rust DLL when available
// (falling back cleanly to the Go parallel scanner otherwise).
func (s *Service) ScanSync(
	ctx context.Context,
	root string,
	onProgress func(ScanProgress),
) (*ScanResult, error) {
	return s.ScanSyncStreaming(ctx, root, onProgress, nil)
}

// ScanSyncStreaming executes a synchronous scan of `root` with optional live partial snapshots.
func (s *Service) ScanSyncStreaming(
	ctx context.Context,
	root string,
	onProgress func(ScanProgress),
	onSnapshot func(*ScanResult),
) (*ScanResult, error) {
	target := strings.TrimSpace(root)
	if target == "" {
		return nil, errors.New("扫描路径为空")
	}
	started := time.Now()
	res, err := scanPathBackend(
		ctx,
		target,
		8,
		func(files, dirs, bytes uint64) {
			if onProgress != nil {
				onProgress(ScanProgress{
					Scanning:  true,
					Root:      target,
					Files:     files,
					Dirs:      dirs,
					Bytes:     bytes,
					ElapsedMs: uint64(time.Since(started).Milliseconds()),
				})
			}
		},
		onSnapshot,
	)
	if err != nil {
		return nil, err
	}
	if s != nil {
		s.mu.Lock()
		s.lastResult = res
		s.mu.Unlock()
	}
	return res, nil
}

func (s *Service) startWatchingRoot(root string, seq uint64) {
	stop := startFSWatcher(root, func(ev fsWatchEvent) {
		s.handleFSWatchEvent(ev, seq)
	})
	s.mu.Lock()
	if s.scanSeq != seq {
		s.mu.Unlock()
		stop()
		return
	}
	prev := s.stopWatcher
	s.stopWatcher = stop
	s.mu.Unlock()
	if prev != nil {
		prev()
	}
}

func (s *Service) handleFSWatchEvent(ev fsWatchEvent, seq uint64) {
	s.mu.Lock()
	active := s.scanSeq == seq && !s.scanning && s.lastResult != nil
	s.mu.Unlock()
	if !active {
		return
	}

	switch ev.Action {
	case fsActionRemoved, fsActionRenamedOld:
		if s.ApplyPathRemoved(ev.Path) {
			s.scheduleLiveNotify()
		}
	case fsActionAdded, fsActionModified, fsActionRenamedNew:
		s.enqueuePendingUpsert(ev.Path, seq)
	}
}

func (s *Service) enqueuePendingUpsert(path string, seq uint64) {
	s.pendingMu.Lock()
	if s.pendingUpserts == nil {
		s.pendingUpserts = make(map[string]struct{})
	}
	// Cap pending batch to prevent unbounded growth during heavy disk churn.
	if len(s.pendingUpserts) < 256 {
		s.pendingUpserts[path] = struct{}{}
	}
	if s.flushTimer == nil {
		s.flushTimer = time.AfterFunc(450*time.Millisecond, func() {
			s.flushPendingUpserts(seq)
		})
	}
	s.pendingMu.Unlock()
}

func (s *Service) flushPendingUpserts(seq uint64) {
	s.pendingMu.Lock()
	batch := s.pendingUpserts
	s.pendingUpserts = nil
	s.flushTimer = nil
	s.pendingMu.Unlock()

	if len(batch) == 0 {
		return
	}
	s.mu.Lock()
	active := s.scanSeq == seq && !s.scanning && s.lastResult != nil
	s.mu.Unlock()
	if !active {
		return
	}

	changed := false
	for p := range batch {
		if s.ApplyPathUpsert(p) {
			changed = true
		}
	}
	if changed {
		s.scheduleLiveNotify()
	}
}

func (s *Service) scheduleLiveNotify() {
	s.pendingMu.Lock()
	if s.notifyTimer == nil {
		s.notifyTimer = time.AfterFunc(140*time.Millisecond, func() {
			s.pendingMu.Lock()
			s.notifyTimer = nil
			s.pendingMu.Unlock()
			s.emitLiveUpdate()
		})
	}
	s.pendingMu.Unlock()
}

func (s *Service) emitLiveUpdate() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cb := s.onLiveUpdate
	res := s.lastResult
	s.mu.Unlock()
	if cb != nil && res != nil {
		cb(res)
	}
}

// DeleteToRecycleBin enforces the safety whitelist, moves `path` to the Recycle Bin,
// and updates the cached ScanResult tree, totals, DevCaches, and LargestSparse live.
// Returns the estimated reclaimed physical bytes.
func (s *Service) DeleteToRecycleBin(path string) (uint64, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if protected, reason := IsProtectedPath(clean); protected {
		return 0, errors.New(ErrProtectedPath.Error() + ": " + reason)
	}

	expectedReclaim := s.estimatePhysicalBytes(clean)

	if err := SafeDeleteToRecycleBin(clean); err != nil {
		return 0, err
	}

	var reclaimed uint64
	if s != nil {
		var mutated bool
		reclaimed, mutated = s.applyRemovalLocked(clean, true)
		// If the live FS watcher pruned the node milliseconds before SHFileOperationW returned,
		// ensure we still credit ReclaimedBytes and report the actual freed size.
		if !mutated && reclaimed == 0 && expectedReclaim > 0 {
			s.mu.Lock()
			if s.lastResult != nil {
				s.lastResult.ReclaimedBytes += expectedReclaim
			}
			s.mu.Unlock()
			reclaimed = expectedReclaim
		}
		s.emitLiveUpdate()
	}
	return reclaimed, nil
}

func (s *Service) estimatePhysicalBytes(clean string) uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := s.lastResult
	if res == nil {
		return 0
	}
	normTarget := NormalizePathLower(clean)
	for _, dc := range res.DevCaches {
		if NormalizePathLower(dc.Path) == normTarget && !dc.Deleted && dc.PhysicalBytes > 0 {
			return dc.PhysicalBytes
		}
	}
	if res.Tree != nil {
		if n := FindNodeByPath(res.Tree, clean); n != nil {
			return n.PhysicalBytes
		}
	}
	return 0
}

// ApplyPathRemoved prunes `path` from the cached ScanResult tree and updates totals,
// DevCaches, and LargestSparse in-place (used by live FS watcher and tests).
// Returns true if the ScanResult was modified.
func (s *Service) ApplyPathRemoved(path string) bool {
	if s == nil || strings.TrimSpace(path) == "" {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	_, mutated := s.applyRemovalLocked(clean, false)
	return mutated
}

func (s *Service) applyRemovalLocked(clean string, trackReclaimed bool) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res := s.lastResult
	if res == nil {
		return 0, false
	}

	normTarget := NormalizePathLower(clean)
	normPrefix := normTarget
	if !strings.HasSuffix(normPrefix, `\`) {
		normPrefix += `\`
	}

	var reclaimed uint64
	var mutated bool

	// Mark matching or descendant dev cache entries deleted
	for i := range res.DevCaches {
		normDC := NormalizePathLower(res.DevCaches[i].Path)
		if (normDC == normTarget || strings.HasPrefix(normDC, normPrefix)) && !res.DevCaches[i].Deleted {
			res.DevCaches[i].Deleted = true
			if normDC == normTarget && res.DevCaches[i].PhysicalBytes > reclaimed {
				reclaimed = res.DevCaches[i].PhysicalBytes
			}
			mutated = true
		}
	}

	// Remove matching or descendant sparse entries
	if len(res.LargestSparse) > 0 {
		kept := res.LargestSparse[:0]
		for _, sp := range res.LargestSparse {
			normSP := NormalizePathLower(sp.Path)
			if normSP == normTarget || strings.HasPrefix(normSP, normPrefix) {
				if res.SparseFiles > 0 {
					res.SparseFiles--
				}
				if res.SparseSaved >= sp.SavedBytes {
					res.SparseSaved -= sp.SavedBytes
				} else {
					res.SparseSaved = 0
				}
				mutated = true
				continue
			}
			kept = append(kept, sp)
		}
		res.LargestSparse = kept
	}

	// Prune from tree and roll up exact decrements to root
	if res.Tree != nil {
		if rp, rl, rf, rd, ok := removeNodeByPath(res.Tree, normTarget); ok {
			mutated = true
			if rp > reclaimed {
				reclaimed = rp
			}
			res.TotalPhysical = subSat(res.TotalPhysical, rp)
			res.TotalLogical = subSat(res.TotalLogical, rl)
			res.TotalFiles = subSat(res.TotalFiles, rf)
			res.TotalDirs = subSat(res.TotalDirs, rd)
		}
	}

	if trackReclaimed && reclaimed > 0 {
		res.ReclaimedBytes += reclaimed
	}
	return reclaimed, mutated
}

// ApplyPathUpsert refreshes metadata for a modified or newly added file in the cached tree.
// Returns true if the tree was updated.
func (s *Service) ApplyPathUpsert(path string) bool {
	if s == nil || strings.TrimSpace(path) == "" {
		return false
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	fi, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return s.ApplyPathRemoved(clean)
		}
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
		return false
	}

	logical := uint64(max(int64(0), fi.Size()))
	physical, cloudOnly, sparse := inspectFallbackFile(clean, fi, logical)

	s.mu.Lock()
	defer s.mu.Unlock()

	res := s.lastResult
	if res == nil || res.Tree == nil {
		return false
	}

	normTarget := NormalizePathLower(clean)
	if existing := FindNodeByPath(res.Tree, clean); existing != nil && !existing.IsDir && !existing.Synthetic {
		if existing.PhysicalBytes == physical && existing.LogicalBytes == logical && existing.CloudOnly == cloudOnly && existing.Sparse == sparse {
			return false
		}
		oldPhys := existing.PhysicalBytes
		oldLogi := existing.LogicalBytes
		existing.PhysicalBytes = physical
		existing.LogicalBytes = logical
		existing.CloudOnly = cloudOnly
		existing.Sparse = sparse

		chain := BuildBreadcrumbs(res.Tree, filepath.Dir(clean))
		for _, anc := range chain {
			anc.PhysicalBytes = addSubSat(anc.PhysicalBytes, physical, oldPhys)
			anc.LogicalBytes = addSubSat(anc.LogicalBytes, logical, oldLogi)
		}
		res.TotalPhysical = addSubSat(res.TotalPhysical, physical, oldPhys)
		res.TotalLogical = addSubSat(res.TotalLogical, logical, oldLogi)
		return true
	}

	// Newly created file whose parent directory is already in the visible tree
	parentPath := filepath.Dir(clean)
	if NormalizePathLower(parentPath) == normTarget {
		return false
	}
	parent := FindNodeByPath(res.Tree, parentPath)
	if parent == nil || !parent.IsDir || parent.Synthetic || len(parent.Children) >= fallbackMaxChildren {
		return false
	}
	cProt, cReason := IsProtectedPath(clean)
	newNode := &Node{
		Name:            filepath.Base(clean),
		Path:            clean,
		IsDir:           false,
		PhysicalBytes:   physical,
		LogicalBytes:    logical,
		FileCount:       1,
		CloudOnly:       cloudOnly,
		Sparse:          sparse,
		Protected:       cProt,
		ProtectedReason: cReason,
	}
	parent.Children = append(parent.Children, newNode)
	chain := BuildBreadcrumbs(res.Tree, parentPath)
	for _, anc := range chain {
		anc.PhysicalBytes += physical
		anc.LogicalBytes += logical
		anc.FileCount++
	}
	res.TotalPhysical += physical
	res.TotalLogical += logical
	res.TotalFiles++
	return true
}

func subSat(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return 0
}

func addSubSat(base, add, sub uint64) uint64 {
	if add >= sub {
		return base + (add - sub)
	}
	return subSat(base, sub-add)
}

func removeNodeByPath(cur *Node, normTarget string) (removedPhys, removedLogi, removedFiles, removedDirs uint64, found bool) {
	if cur == nil || len(cur.Children) == 0 {
		return 0, 0, 0, 0, false
	}
	for i, ch := range cur.Children {
		if ch != nil && !ch.Synthetic && NormalizePathLower(ch.Path) == normTarget {
			removedPhys = ch.PhysicalBytes
			removedLogi = ch.LogicalBytes
			removedFiles = ch.FileCount
			removedDirs = ch.DirCount
			if ch.IsDir {
				removedDirs++
			}
			cur.Children = append(cur.Children[:i], cur.Children[i+1:]...)
			cur.PhysicalBytes = subSat(cur.PhysicalBytes, removedPhys)
			cur.LogicalBytes = subSat(cur.LogicalBytes, removedLogi)
			cur.FileCount = subSat(cur.FileCount, removedFiles)
			cur.DirCount = subSat(cur.DirCount, removedDirs)
			return removedPhys, removedLogi, removedFiles, removedDirs, true
		}
		if ch != nil && ch.IsDir {
			if rp, rl, rf, rd, ok := removeNodeByPath(ch, normTarget); ok {
				cur.PhysicalBytes = subSat(cur.PhysicalBytes, rp)
				cur.LogicalBytes = subSat(cur.LogicalBytes, rl)
				cur.FileCount = subSat(cur.FileCount, rf)
				cur.DirCount = subSat(cur.DirCount, rd)
				return rp, rl, rf, rd, true
			}
		}
	}
	return 0, 0, 0, 0, false
}

// FindNodeByPath locates a node in `root` matching `targetPath` (case/separator insensitive).
func FindNodeByPath(root *Node, targetPath string) *Node {
	if root == nil {
		return nil
	}
	normTarget := NormalizePathLower(targetPath)
	if NormalizePathLower(root.Path) == normTarget {
		return root
	}
	for _, ch := range root.Children {
		if ch == nil || ch.Synthetic {
			continue
		}
		if NormalizePathLower(ch.Path) == normTarget {
			return ch
		}
		if ch.IsDir {
			if found := FindNodeByPath(ch, targetPath); found != nil {
				return found
			}
		}
	}
	return nil
}

// BuildBreadcrumbs returns the chain of directory nodes from `root` down to `targetPath`.
func BuildBreadcrumbs(root *Node, targetPath string) []*Node {
	if root == nil {
		return nil
	}
	normTarget := NormalizePathLower(targetPath)
	var chain []*Node
	if buildBreadcrumbDFS(root, normTarget, &chain) {
		return chain
	}
	return []*Node{root}
}

func buildBreadcrumbDFS(cur *Node, normTarget string, chain *[]*Node) bool {
	*chain = append(*chain, cur)
	if NormalizePathLower(cur.Path) == normTarget {
		return true
	}
	for _, ch := range cur.Children {
		if ch != nil && ch.IsDir && !ch.Synthetic {
			if buildBreadcrumbDFS(ch, normTarget, chain) {
				return true
			}
		}
	}
	*chain = (*chain)[:len(*chain)-1]
	return false
}
