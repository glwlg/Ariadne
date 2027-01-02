package diskradar

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// ComputeTreemap computes a classic Bruls-Huizing-van Wijk Squarified Treemap
// over `nodes` inside the bounding rectangle (x, y, w, h), sized by PhysicalBytes descending.
func ComputeTreemap(nodes []*Node, x, y, w, h float32) []TreemapRect {
	return ComputeTreemapWithMetric(nodes, x, y, w, h, MetricPhysical, false)
}

// ComputeTreemapWithMetric computes a Squarified Treemap using either physical or logical bytes.
// When `showCloudPlaceholders` is true in MetricPhysical mode, cloud-only nodes with 0 physical bytes
// are given a small visual weight so users can inspect them directly in the treemap.
func ComputeTreemapWithMetric(
	nodes []*Node,
	x, y, w, h float32,
	metric TreemapMetric,
	showCloudPlaceholders bool,
) []TreemapRect {
	if len(nodes) == 0 || w <= 1 || h <= 1 {
		return nil
	}

	type item struct {
		node   *Node
		value  uint64
		weight float64
	}

	var totalVal uint64
	items := make([]item, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		var val uint64
		switch metric {
		case MetricLogical:
			val = n.LogicalBytes
			if val == 0 {
				val = n.PhysicalBytes
			}
		default:
			val = n.PhysicalBytes
		}
		if val > 0 {
			items = append(items, item{node: n, value: val, weight: float64(val)})
			totalVal += val
		} else if showCloudPlaceholders && n.CloudOnly && n.LogicalBytes > 0 {
			items = append(items, item{node: n, value: 0, weight: 0})
		}
	}

	if len(items) == 0 {
		return nil
	}

	// Assign a strictly bounded visual weight budget to 0B cloud-only placeholders so
	// even dozens/hundreds of cloud placeholders never distort real local files' visual area.
	var totalWeight float64
	if showCloudPlaceholders {
		cloudCount := 0
		for i := range items {
			if items[i].weight == 0 {
				cloudCount++
			}
		}
		if cloudCount > 0 {
			if totalVal == 0 {
				for i := range items {
					if items[i].weight == 0 {
						w := float64(items[i].node.LogicalBytes)
						if w < 1 {
							w = 1
						}
						items[i].weight = w
					}
					totalWeight += items[i].weight
				}
			} else {
				const (
					maxPerCloudFrac   = 0.012
					maxTotalCloudFrac = 0.06
				)
				perCloud := float64(totalVal) * maxPerCloudFrac
				capped := (float64(totalVal) * maxTotalCloudFrac) / float64(cloudCount)
				if capped < perCloud {
					perCloud = capped
				}
				if perCloud <= 0 {
					perCloud = 1e-6
				}
				for i := range items {
					if items[i].weight == 0 {
						items[i].weight = perCloud
					}
					totalWeight += items[i].weight
				}
			}
		} else {
			totalWeight = float64(totalVal)
		}
	} else {
		totalWeight = float64(totalVal)
	}

	if totalWeight <= 0 {
		return nil
	}

	// Sort descending by weight (stable tie-break by logical size then name).
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].weight != items[j].weight {
			return items[i].weight > items[j].weight
		}
		if items[i].node.LogicalBytes != items[j].node.LogicalBytes {
			return items[i].node.LogicalBytes > items[j].node.LogicalBytes
		}
		return items[i].node.Name < items[j].node.Name
	})

	totalArea := float64(w) * float64(h)
	scale := totalArea / totalWeight

	areas := make([]float64, len(items))
	for i, it := range items {
		areas[i] = it.weight * scale
	}

	out := make([]TreemapRect, 0, len(items))
	rx, ry, rw, rh := float64(x), float64(y), float64(w), float64(h)

	idx := 0
	for idx < len(items) && rw > 0.01 && rh > 0.01 {
		shortSide := math.Min(rw, rh)
		rowStart := idx
		rowSum := areas[idx]
		rowMin := areas[idx]
		rowMax := areas[idx]
		idx++

		bestWorst := worstAspectRatio(rowMin, rowMax, rowSum, shortSide)
		for idx < len(items) {
			nextArea := areas[idx]
			candSum := rowSum + nextArea
			candMin := math.Min(rowMin, nextArea)
			candMax := math.Max(rowMax, nextArea)
			candWorst := worstAspectRatio(candMin, candMax, candSum, shortSide)
			if candWorst <= bestWorst {
				rowSum = candSum
				rowMin = candMin
				rowMax = candMax
				bestWorst = candWorst
				idx++
			} else {
				break
			}
		}

		// Lay out items[rowStart:idx] along the shorter side.
		if rw >= rh {
			// Vertical strip on the left edge (width = stripW, height = rh)
			stripW := rowSum / rh
			if stripW > rw {
				stripW = rw
			}
			curY := ry
			for k := rowStart; k < idx; k++ {
				var cellH float64
				if k == idx-1 {
					cellH = (ry + rh) - curY
				} else if rowSum > 0 {
					cellH = (areas[k] / rowSum) * rh
				}
				if cellH < 0 {
					cellH = 0
				}
				share := 0.0
				if totalVal > 0 {
					share = float64(items[k].value) / float64(totalVal)
				}
				out = append(out, TreemapRect{
					Node:  items[k].node,
					X:     float32(rx),
					Y:     float32(curY),
					W:     float32(stripW),
					H:     float32(cellH),
					Value: items[k].value,
					Share: share,
				})
				curY += cellH
			}
			rx += stripW
			rw -= stripW
		} else {
			// Horizontal strip along the top edge (width = rw, height = stripH)
			stripH := rowSum / rw
			if stripH > rh {
				stripH = rh
			}
			curX := rx
			for k := rowStart; k < idx; k++ {
				var cellW float64
				if k == idx-1 {
					cellW = (rx + rw) - curX
				} else if rowSum > 0 {
					cellW = (areas[k] / rowSum) * rw
				}
				if cellW < 0 {
					cellW = 0
				}
				share := 0.0
				if totalVal > 0 {
					share = float64(items[k].value) / float64(totalVal)
				}
				out = append(out, TreemapRect{
					Node:  items[k].node,
					X:     float32(curX),
					Y:     float32(ry),
					W:     float32(cellW),
					H:     float32(stripH),
					Value: items[k].value,
					Share: share,
				})
				curX += cellW
			}
			ry += stripH
			rh -= stripH
		}
	}

	return out
}

func worstAspectRatio(minArea, maxArea, sumArea, side float64) float64 {
	if minArea <= 0 || sumArea <= 0 || side <= 0 {
		return math.Inf(1)
	}
	s2 := side * side
	sum2 := sumArea * sumArea
	r1 := (s2 * maxArea) / sum2
	r2 := sum2 / (s2 * minArea)
	if r1 > r2 {
		return r1
	}
	return r2
}

// NestedTreemapOptions configures SpaceSniffer-style recursive nested treemap layout.
type NestedTreemapOptions struct {
	Metric                TreemapMetric
	ShowCloudPlaceholders bool
	MaxDepth              int            // 1..5, defaults to 3 when <= 0
	ExpandedDepth         map[string]int // per-folder extra depth granted on single-click in-place expand
	FilterQuery           string         // supports *.ext glob, >100mb / <10mb / >1gb size, or case-insensitive substring
	FreeSpaceBytes        uint64         // when > 0, includes a synthetic green "可用空间" block at depth 0
}

// NestedTreemapRect is a single container or leaf rectangle produced by ComputeNestedTreemap,
// emitted in painter order (parent containers before their children).
type NestedTreemapRect struct {
	Node          *Node
	X             float32
	Y             float32
	W             float32
	H             float32
	HeaderH       float32 // non-zero (19px) for expanded folder containers
	Depth         int     // 0 = top level inside current root
	Expanded      bool    // true when children were laid out inside this folder rect
	Collapsed     bool    // true when Node.IsDir && len(Node.Children) > 0 && !Expanded
	IsFreeSpace   bool
	FilterMatched bool
	Value         uint64
	Share         float64
}

const (
	nestedHeaderHeight float32 = 24
	nestedInnerPad     float32 = 5
	nestedMinExpandW   float32 = 88
	nestedMinExpandH   float32 = 58
	nestedMaxDepthCap  int     = 6
)

// ComputeNestedTreemap computes a SpaceSniffer-style recursive Squarified Treemap
// starting from root.Children inside (x, y, w, h). Parent containers are emitted
// before their children (painter order), so reverse scanning hits the deepest block.
func ComputeNestedTreemap(root *Node, x, y, w, h float32, opts NestedTreemapOptions) []NestedTreemapRect {
	if root == nil || w <= 1 || h <= 1 {
		return nil
	}

	baseMaxDepth := opts.MaxDepth
	if baseMaxDepth <= 0 {
		baseMaxDepth = 3
	}
	if baseMaxDepth > nestedMaxDepthCap {
		baseMaxDepth = nestedMaxDepthCap
	}

	var normExpanded map[string]int
	if len(opts.ExpandedDepth) > 0 {
		normExpanded = make(map[string]int, len(opts.ExpandedDepth))
		for k, v := range opts.ExpandedDepth {
			if v > 0 {
				normExpanded[NormalizePathLower(k)] = v
			}
		}
	}

	trimmedQuery := strings.TrimSpace(opts.FilterQuery)
	terms := parseFilterTerms(trimmedQuery)
	var filterMemo map[*Node]bool
	if len(terms) > 0 {
		filterMemo = make(map[*Node]bool)
	}
	nodeMatches := func(n *Node) bool {
		if len(terms) == 0 {
			return true
		}
		return matchesFilterMemo(n, terms, filterMemo)
	}

	var freeNode *Node
	topNodes := root.Children
	if opts.FreeSpaceBytes > 0 {
		freeNode = &Node{
			Name:          "可用空间",
			Path:          "",
			IsDir:         false,
			PhysicalBytes: opts.FreeSpaceBytes,
			LogicalBytes:  opts.FreeSpaceBytes,
			Synthetic:     true,
		}
		combined := make([]*Node, 0, len(root.Children)+1)
		combined = append(combined, root.Children...)
		combined = append(combined, freeNode)
		topNodes = combined
	}

	if len(topNodes) == 0 {
		return nil
	}

	var out []NestedTreemapRect
	var layoutLevel func(nodes []*Node, lx, ly, lw, lh float32, depth int, parentLimit int)
	layoutLevel = func(nodes []*Node, lx, ly, lw, lh float32, depth int, parentLimit int) {
		if len(nodes) == 0 || lw <= 1 || lh <= 1 {
			return
		}
		flat := ComputeTreemapWithMetric(nodes, lx, ly, lw, lh, opts.Metric, opts.ShowCloudPlaceholders)
		for _, tr := range flat {
			n := tr.Node
			if n == nil {
				continue
			}
			isFree := freeNode != nil && n == freeNode
			matched := nodeMatches(n)

			extra := 0
			if !isFree && len(normExpanded) > 0 && n.Path != "" {
				extra = normExpanded[NormalizePathLower(n.Path)]
			}
			effectiveMaxDepth := parentLimit + extra
			if effectiveMaxDepth > nestedMaxDepthCap {
				effectiveMaxDepth = nestedMaxDepthCap
			}

			canExpand := !isFree &&
				n.IsDir &&
				!n.Synthetic &&
				len(n.Children) > 0 &&
				depth < effectiveMaxDepth &&
				tr.W >= nestedMinExpandW &&
				tr.H >= nestedMinExpandH

			if canExpand {
				ix := tr.X + nestedInnerPad
				iy := tr.Y + nestedHeaderHeight
				iw := tr.W - nestedInnerPad*2
				ih := tr.H - nestedHeaderHeight - nestedInnerPad

				// Reserve parent container slot in painter order, then lay out children.
				parentIdx := len(out)
				out = append(out, NestedTreemapRect{
					Node:          n,
					X:             tr.X,
					Y:             tr.Y,
					W:             tr.W,
					H:             tr.H,
					HeaderH:       nestedHeaderHeight,
					Depth:         depth,
					Expanded:      true,
					Collapsed:     false,
					IsFreeSpace:   false,
					FilterMatched: matched,
					Value:         tr.Value,
					Share:         tr.Share,
				})
				beforeChildren := len(out)
				layoutLevel(n.Children, ix, iy, iw, ih, depth+1, effectiveMaxDepth)
				if len(out) == beforeChildren {
					// Children produced no visible rects (e.g. all 0B cloud-only hidden);
					// convert container back into a standard folder tile.
					out[parentIdx].HeaderH = 0
					out[parentIdx].Expanded = false
					out[parentIdx].Collapsed = true
				}
				continue
			}

			collapsed := !isFree && n.IsDir && !n.Synthetic && len(n.Children) > 0
			out = append(out, NestedTreemapRect{
				Node:          n,
				X:             tr.X,
				Y:             tr.Y,
				W:             tr.W,
				H:             tr.H,
				HeaderH:       0,
				Depth:         depth,
				Expanded:      false,
				Collapsed:     collapsed,
				IsFreeSpace:   isFree,
				FilterMatched: matched,
				Value:         tr.Value,
				Share:         tr.Share,
			})
		}
	}

	layoutLevel(topNodes, x, y, w, h, 0, baseMaxDepth)
	return out
}

type filterTermKind int

const (
	filterSubstring filterTermKind = iota
	filterGlob
	filterSize
)

type sizeOp int

const (
	opGT sizeOp = iota
	opGE
	opLT
	opLE
)

type filterTerm struct {
	kind      filterTermKind
	rawLower  string
	hasSlash  bool
	sizeOp    sizeOp
	sizeBytes uint64
}

// MatchesFilter returns true if `node` (or any descendant when `node` is a directory)
// satisfies `query`. Supported syntax:
//   - Wildcard globs: `*.vhdx`, `node_*`, `*.log`
//   - Size thresholds: `>100mb`, `>1gb`, `<10mb`, `>=500kb`, `<=2gb`
//   - Case-insensitive substring matching against name or path
// Multiple space-separated terms are ANDed together.
func MatchesFilter(node *Node, query string) bool {
	if node == nil {
		return false
	}
	terms := parseFilterTerms(strings.TrimSpace(query))
	if len(terms) == 0 {
		return true
	}
	return matchesFilterMemo(node, terms, nil)
}

func matchesFilterMemo(node *Node, terms []filterTerm, memo map[*Node]bool) bool {
	if node == nil {
		return false
	}
	if memo != nil {
		if v, ok := memo[node]; ok {
			return v
		}
	}
	matched := matchesNodeSelf(node, terms)
	if !matched && node.IsDir {
		for _, ch := range node.Children {
			if matchesFilterMemo(ch, terms, memo) {
				matched = true
				break
			}
		}
	}
	if memo != nil {
		memo[node] = matched
	}
	return matched
}

func matchesNodeSelf(node *Node, terms []filterTerm) bool {
	if node == nil {
		return false
	}
	nameLower := strings.ToLower(node.Name)
	pathLower := NormalizePathLower(node.Path)

	for _, t := range terms {
		switch t.kind {
		case filterSize:
			// Size predicates apply strictly to actual files — never to directories (including
			// pruned depth-capped folders whose aggregate PhysicalBytes sums thousands of tiny files)
			// and never to synthetic small-file aggregate buckets.
			if node.IsDir || node.Synthetic {
				return false
			}
			sz := node.PhysicalBytes
			switch t.sizeOp {
			case opGT:
				if !(sz > t.sizeBytes) {
					return false
				}
			case opGE:
				if !(sz >= t.sizeBytes) {
					return false
				}
			case opLT:
				if !(sz < t.sizeBytes) {
					return false
				}
			case opLE:
				if !(sz <= t.sizeBytes) {
					return false
				}
			}
		case filterGlob:
			if t.hasSlash {
				if !wildcardMatch(pathLower, t.rawLower) {
					return false
				}
			} else if !wildcardMatch(nameLower, t.rawLower) {
				return false
			}
		default:
			if !strings.Contains(nameLower, t.rawLower) && !strings.Contains(pathLower, t.rawLower) {
				return false
			}
		}
	}
	return true
}

func parseFilterTerms(query string) []filterTerm {
	if query == "" {
		return nil
	}
	fields := strings.Fields(query)
	if len(fields) == 0 {
		return nil
	}
	out := make([]filterTerm, 0, len(fields))
	for _, f := range fields {
		lower := strings.ToLower(strings.TrimSpace(f))
		if lower == "" {
			continue
		}
		if op, bytes, ok := parseSizePredicate(lower); ok {
			out = append(out, filterTerm{
				kind:      filterSize,
				rawLower:  lower,
				sizeOp:    op,
				sizeBytes: bytes,
			})
			continue
		}
		if strings.ContainsAny(lower, "*?") {
			norm := strings.ReplaceAll(lower, "\\", "/")
			out = append(out, filterTerm{
				kind:     filterGlob,
				rawLower: norm,
				hasSlash: strings.Contains(norm, "/"),
			})
			continue
		}
		out = append(out, filterTerm{
			kind:     filterSubstring,
			rawLower: strings.ReplaceAll(lower, "\\", "/"),
		})
	}
	return out
}

func parseSizePredicate(s string) (sizeOp, uint64, bool) {
	var op sizeOp
	var rest string
	switch {
	case strings.HasPrefix(s, ">="):
		op = opGE
		rest = s[2:]
	case strings.HasPrefix(s, "<="):
		op = opLE
		rest = s[2:]
	case strings.HasPrefix(s, ">"):
		op = opGT
		rest = s[1:]
	case strings.HasPrefix(s, "<"):
		op = opLT
		rest = s[1:]
	default:
		return 0, 0, false
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return 0, 0, false
	}

	// Split numeric prefix from unit suffix.
	numEnd := 0
	dotSeen := false
	for numEnd < len(rest) {
		ch := rest[numEnd]
		if ch >= '0' && ch <= '9' {
			numEnd++
		} else if ch == '.' && !dotSeen {
			dotSeen = true
			numEnd++
		} else {
			break
		}
	}
	if numEnd == 0 {
		return 0, 0, false
	}
	val, err := strconv.ParseFloat(rest[:numEnd], 64)
	if err != nil || val < 0 {
		return 0, 0, false
	}

	unit := strings.TrimSpace(rest[numEnd:])
	var mult float64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1024
	case "m", "mb", "mib":
		mult = 1024 * 1024
	case "g", "gb", "gib":
		mult = 1024 * 1024 * 1024
	case "t", "tb", "tib":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, 0, false
	}
	return op, uint64(val * mult), true
}

// wildcardMatch matches s against pattern with '*' (0+ runes) and '?' (1 rune).
func wildcardMatch(s, pattern string) bool {
	sr := []rune(s)
	pr := []rune(pattern)
	si, pi := 0, 0
	starIdx, matchIdx := -1, 0

	for si < len(sr) {
		if pi < len(pr) && (pr[pi] == '?' || pr[pi] == sr[si]) {
			si++
			pi++
		} else if pi < len(pr) && pr[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pr) && pr[pi] == '*' {
		pi++
	}
	return pi == len(pr)
}
