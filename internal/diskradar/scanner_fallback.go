package diskradar

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"
)

const (
	fallbackMaxChildren      = 120
	fallbackMaxDevCaches     = 500
	fallbackMaxLargestSparse = 200
)

// scanGoFallback performs a clean, symlink-safe Go scan used on non-Windows platforms
// or on Windows when `fancun_diskradar.dll` is not available.
func scanGoFallback(
	ctx context.Context,
	root string,
	maxDepth int,
	onProgress func(files, dirs, bytes uint64),
	onSnapshot func(*ScanResult),
) (*ScanResult, error) {
	started := time.Now()
	cleanRoot := filepath.Clean(root)
	info, err := os.Lstat(cleanRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("扫描路径不是目录: %s", cleanRoot)
	}

	var filesCnt, dirsCnt, bytesCnt atomic.Uint64
	dirsCnt.Store(1)
	lastTick := time.Now()
	lastSnap := time.Now()

	rootName := filepath.Base(cleanRoot)
	if rootName == "" || rootName == "." || rootName == string(filepath.Separator) {
		rootName = cleanRoot
	}

	prot, protReason := IsProtectedPath(cleanRoot)
	tree := &Node{
		Name:            rootName,
		Path:            cleanRoot,
		IsDir:           true,
		Protected:       prot,
		ProtectedReason: protReason,
	}

	entries, err := os.ReadDir(cleanRoot)
	if err == nil {
		tree.Children = make([]*Node, 0, len(entries))
		for idx, entry := range entries {
			if ctx != nil && ctx.Err() != nil {
				return nil, ErrScanCancelled
			}
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			childPath := filepath.Join(cleanRoot, entry.Name())
			if entry.IsDir() {
				dirsCnt.Add(1)
				sub, wErr := walkFallback(ctx, childPath, entry.Name(), 1, &filesCnt, &dirsCnt, &bytesCnt, &lastTick, onProgress)
				if wErr != nil {
					return nil, wErr
				}
				tree.Children = append(tree.Children, sub)
			} else {
				fi, infoErr := entry.Info()
				if infoErr != nil {
					continue
				}
				logical := uint64(max(int64(0), fi.Size()))
				physical, cloudOnly, sparse := inspectFallbackFile(childPath, fi, logical)
				cProt, cReason := IsProtectedPath(childPath)
				tree.Children = append(tree.Children, &Node{
					Name:            entry.Name(),
					Path:            childPath,
					IsDir:           false,
					PhysicalBytes:   physical,
					LogicalBytes:    logical,
					FileCount:       1,
					CloudOnly:       cloudOnly,
					Sparse:          sparse,
					Protected:       cProt,
					ProtectedReason: cReason,
				})
				filesCnt.Add(1)
				bytesCnt.Add(physical)
			}

			if onSnapshot != nil && bytesCnt.Load() > 0 && (idx == 0 || time.Since(lastSnap) >= 180*time.Millisecond) {
				snapTree := cloneShallowTree(tree, 0, 3)
				var tmpRollup fallbackRollup
				rollupFallback(snapTree, nil, false, &tmpRollup)
				pruneFallbackTree(snapTree, 0, 3)
				onSnapshot(&ScanResult{
					Root:          cleanRoot,
					Mode:          ModeGoFallback,
					ElapsedMs:     uint64(time.Since(started).Milliseconds()),
					Partial:       true,
					TotalPhysical: snapTree.PhysicalBytes,
					TotalLogical:  snapTree.LogicalBytes,
					TotalFiles:    filesCnt.Load(),
					TotalDirs:     dirsCnt.Load(),
					Tree:          snapTree,
				})
				lastSnap = time.Now()
			}
		}
	}

	if onProgress != nil {
		onProgress(filesCnt.Load(), dirsCnt.Load(), bytesCnt.Load())
	}

	if maxDepth <= 0 {
		maxDepth = 8
	}
	return finalizeFallbackScan(tree, cleanRoot, ModeGoFallback, uint64(time.Since(started).Milliseconds()), maxDepth), nil
}

func cloneShallowTree(n *Node, depth, maxDepth int) *Node {
	if n == nil {
		return nil
	}
	cp := *n
	cp.Children = nil
	if n.IsDir && depth < maxDepth && len(n.Children) > 0 {
		cp.Children = make([]*Node, 0, len(n.Children))
		for _, ch := range n.Children {
			cp.Children = append(cp.Children, cloneShallowTree(ch, depth+1, maxDepth))
		}
	}
	return &cp
}

func walkFallback(
	ctx context.Context,
	dirPath, name string,
	depth int,
	filesCnt, dirsCnt, bytesCnt *atomic.Uint64,
	lastTick *time.Time,
	onProgress func(files, dirs, bytes uint64),
) (*Node, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ErrScanCancelled
	}

	prot, protReason := IsProtectedPath(dirPath)
	node := &Node{
		Name:            name,
		Path:            dirPath,
		IsDir:           true,
		Protected:       prot,
		ProtectedReason: protReason,
	}
	if depth > 128 {
		return node, nil
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return node, nil
	}

	node.Children = make([]*Node, 0, len(entries))
	for _, entry := range entries {
		if ctx != nil && ctx.Err() != nil {
			return nil, ErrScanCancelled
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childPath := filepath.Join(dirPath, entry.Name())
		if entry.IsDir() {
			dirsCnt.Add(1)
			sub, err := walkFallback(ctx, childPath, entry.Name(), depth+1, filesCnt, dirsCnt, bytesCnt, lastTick, onProgress)
			if err != nil {
				return nil, err
			}
			node.Children = append(node.Children, sub)
		} else {
			fi, err := entry.Info()
			if err != nil {
				continue
			}
			logical := uint64(max(int64(0), fi.Size()))
			physical, cloudOnly, sparse := inspectFallbackFile(childPath, fi, logical)
			cProt, cReason := IsProtectedPath(childPath)
			node.Children = append(node.Children, &Node{
				Name:            entry.Name(),
				Path:            childPath,
				IsDir:           false,
				PhysicalBytes:   physical,
				LogicalBytes:    logical,
				FileCount:       1,
				CloudOnly:       cloudOnly,
				Sparse:          sparse,
				Protected:       cProt,
				ProtectedReason: cReason,
			})
			filesCnt.Add(1)
			bytesCnt.Add(physical)
		}

		if onProgress != nil && time.Since(*lastTick) >= 120*time.Millisecond {
			*lastTick = time.Now()
			onProgress(filesCnt.Load(), dirsCnt.Load(), bytesCnt.Load())
		}
	}

	return node, nil
}

type fallbackRollup struct {
	cloudFiles   uint64
	cloudSaved   uint64
	sparseFiles  uint64
	sparseSaved  uint64
	devCaches    []DevCacheEntry
	largestSpars []SparseEntry
}

func finalizeFallbackScan(root *Node, rootPath string, mode ScanMode, elapsedMs uint64, maxDepth int) *ScanResult {
	var st fallbackRollup
	rollupFallback(root, nil, false, &st)

	sort.Slice(st.devCaches, func(i, j int) bool {
		if st.devCaches[i].PhysicalBytes != st.devCaches[j].PhysicalBytes {
			return st.devCaches[i].PhysicalBytes > st.devCaches[j].PhysicalBytes
		}
		return st.devCaches[i].Path < st.devCaches[j].Path
	})
	if len(st.devCaches) > fallbackMaxDevCaches {
		st.devCaches = st.devCaches[:fallbackMaxDevCaches]
	}

	sort.Slice(st.largestSpars, func(i, j int) bool {
		if st.largestSpars[i].SavedBytes != st.largestSpars[j].SavedBytes {
			return st.largestSpars[i].SavedBytes > st.largestSpars[j].SavedBytes
		}
		return st.largestSpars[i].Path < st.largestSpars[j].Path
	})
	if len(st.largestSpars) > fallbackMaxLargestSparse {
		st.largestSpars = st.largestSpars[:fallbackMaxLargestSparse]
	}

	totalPhys := root.PhysicalBytes
	totalLogi := root.LogicalBytes
	totalFiles := root.FileCount
	totalDirs := root.DirCount

	pruneFallbackTree(root, 0, maxDepth)

	return &ScanResult{
		Root:              rootPath,
		Mode:              mode,
		ElapsedMs:         elapsedMs,
		TotalPhysical:     totalPhys,
		TotalLogical:      totalLogi,
		TotalFiles:        totalFiles,
		TotalDirs:         totalDirs,
		CloudOnlyFiles:    st.cloudFiles,
		CloudLogicalSaved: st.cloudSaved,
		SparseFiles:       st.sparseFiles,
		SparseSaved:       st.sparseSaved,
		Tree:              root,
		DevCaches:         st.devCaches,
		LargestSparse:     st.largestSpars,
	}
}

func rollupFallback(node *Node, siblingNames []string, insideCache bool, st *fallbackRollup) {
	if !node.IsDir {
		if node.CloudOnly {
			st.cloudFiles++
			st.cloudSaved += node.LogicalBytes
			node.PhysicalBytes = 0
		}
		if node.Sparse {
			st.sparseFiles++
			var saved uint64
			if node.LogicalBytes > node.PhysicalBytes {
				saved = node.LogicalBytes - node.PhysicalBytes
			}
			st.sparseSaved += saved
			if saved > 0 || node.LogicalBytes >= 1024*1024 {
				st.largestSpars = append(st.largestSpars, SparseEntry{
					Path:          node.Path,
					Name:          node.Name,
					PhysicalBytes: node.PhysicalBytes,
					LogicalBytes:  node.LogicalBytes,
					SavedBytes:    saved,
				})
			}
		}
		return
	}

	childNames := make([]string, 0, len(node.Children))
	for _, c := range node.Children {
		childNames = append(childNames, c.Name)
	}

	isCache := false
	if !node.Protected {
		if cat, lbl := ClassifyDevCache(node.Path, node.Name, childNames, siblingNames); cat != "" {
			node.DevCacheCategory = cat
			node.DevCacheLabel = lbl
			isCache = true
		}
	}

	nextInside := insideCache || isCache
	var phys, logi, files, dirs uint64
	for _, ch := range node.Children {
		rollupFallback(ch, childNames, nextInside, st)
		phys += ch.PhysicalBytes
		logi += ch.LogicalBytes
		files += ch.FileCount
		dirs += ch.DirCount
		if ch.IsDir {
			dirs++
		}
	}

	node.PhysicalBytes = phys
	node.LogicalBytes = logi
	node.FileCount = files
	node.DirCount = dirs

	if isCache && !insideCache && (node.PhysicalBytes > 0 || node.FileCount > 0) {
		st.devCaches = append(st.devCaches, DevCacheEntry{
			Path:            node.Path,
			Name:            node.Name,
			Category:        node.DevCacheCategory,
			Label:           node.DevCacheLabel,
			PhysicalBytes:   node.PhysicalBytes,
			LogicalBytes:    node.LogicalBytes,
			FileCount:       node.FileCount,
			Protected:       node.Protected,
			ProtectedReason: node.ProtectedReason,
		})
	}
}

func pruneFallbackTree(node *Node, depth, maxDepth int) {
	if !node.IsDir || len(node.Children) == 0 {
		return
	}
	if depth >= maxDepth {
		node.Children = nil
		return
	}
	sort.Slice(node.Children, func(i, j int) bool {
		a, b := node.Children[i], node.Children[j]
		if a.PhysicalBytes != b.PhysicalBytes {
			return a.PhysicalBytes > b.PhysicalBytes
		}
		if a.LogicalBytes != b.LogicalBytes {
			return a.LogicalBytes > b.LogicalBytes
		}
		return a.Name < b.Name
	})

	if len(node.Children) > fallbackMaxChildren {
		tail := node.Children[fallbackMaxChildren:]
		node.Children = node.Children[:fallbackMaxChildren]
		var aggPhys, aggLogi, aggFiles, aggDirs uint64
		aggCloud := true
		for _, item := range tail {
			aggPhys += item.PhysicalBytes
			aggLogi += item.LogicalBytes
			aggFiles += item.FileCount
			aggDirs += item.DirCount
			if item.IsDir {
				aggDirs++
			}
			if !item.CloudOnly {
				aggCloud = false
			}
		}
		node.Children = append(node.Children, &Node{
			Name:            fmt.Sprintf("其他小文件 (%d 项)", len(tail)),
			Path:            node.Path,
			IsDir:           false,
			PhysicalBytes:   aggPhys,
			LogicalBytes:    aggLogi,
			FileCount:       aggFiles,
			DirCount:        aggDirs,
			CloudOnly:       aggCloud && aggPhys == 0 && aggLogi > 0,
			Protected:       true,
			ProtectedReason: "聚合项不可直接删除",
			Synthetic:       true,
		})
	}

	for _, ch := range node.Children {
		if ch.IsDir {
			pruneFallbackTree(ch, depth+1, maxDepth)
		}
	}
}
