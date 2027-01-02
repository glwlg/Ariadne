package diskradar

import (
	"hash/fnv"
	"path/filepath"
	"strings"

	dr "fancun/internal/diskradar"

	s "github.com/egoist/mygo/style"
)

type tileVisual struct {
	fill          s.Color
	border        s.Color
	accent        s.Color
	text          s.Color
	subText       s.Color
	pillBg        s.Color
	pillText      s.Color
	showAccentBar bool
	badgeText     string
}

// modernCanvasBg returns the crisp neutral canvas surface behind Bento treemap cards.
func modernCanvasBg(isDark bool) s.Color {
	if isDark {
		return s.Hex("#0D1117")
	}
	return s.Hex("#F1F5F9")
}

// folderAccentHue deterministically assigns a calm modern semantic accent dot
// to each directory so major branches remain visually distinguishable at a glance.
func folderAccentHue(name string, isDark bool) s.Color {
	lightAccents := []string{
		"#3B82F6", // Blue
		"#6366F1", // Indigo
		"#14B8A6", // Teal
		"#8B5CF6", // Violet
		"#0EA5E9", // Sky
		"#EC4899", // Rose
	}
	darkAccents := []string{
		"#60A5FA",
		"#818CF8",
		"#2DD4BF",
		"#A78BFA",
		"#38BDF8",
		"#F472B6",
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(name))))
	idx := int(h.Sum32()) % len(lightAccents)
	if isDark {
		return s.Hex(darkAccents[idx])
	}
	return s.Hex(lightAccents[idx])
}

type fileCategory int

const (
	catGeneral fileCategory = iota
	catModel
	catArchive
	catMedia
	catCode
)

func classifyFileExt(name string) fileCategory {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".safetensors", ".ckpt", ".gguf", ".onnx", ".pt", ".pth", ".bin", ".model", ".weights", ".ggml", ".pb":
		return catModel
	case ".zip", ".7z", ".rar", ".tar", ".gz", ".xz", ".zst", ".bz2", ".iso", ".cab", ".msi", ".exe", ".dll", ".whl", ".nupkg":
		return catArchive
	case ".mp4", ".mkv", ".mov", ".avi", ".webm", ".wmv", ".flv", ".mp3", ".wav", ".flac", ".aac", ".ogg",
		".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff", ".avif", ".heic", ".psd", ".raw", ".svg":
		return catMedia
	case ".go", ".rs", ".ts", ".tsx", ".js", ".jsx", ".py", ".c", ".cpp", ".h", ".cs", ".java", ".json", ".yaml", ".yml", ".toml", ".md", ".sql", ".db", ".sqlite", ".log":
		return catCode
	default:
		return catGeneral
	}
}

type breakdownCategory struct {
	ID    string
	Label string
	Bytes uint64
	Color s.Color
}

// summarizeNodeCategories computes a clean semantic storage breakdown of `root`
// for the interactive ui/chart donut chart.
func summarizeNodeCategories(root *dr.Node) []breakdownCategory {
	if root == nil {
		return nil
	}
	var cacheBytes, sparseBytes, modelBytes, mediaBytes, archiveBytes, otherBytes uint64

	var walk func(n *dr.Node, depth int)
	walk = func(n *dr.Node, depth int) {
		if n == nil || n.PhysicalBytes == 0 {
			return
		}
		if n.DevCacheCategory != "" {
			cacheBytes += n.PhysicalBytes
			return
		}
		if n.Sparse {
			sparseBytes += n.PhysicalBytes
			return
		}
		if n.IsDir && len(n.Children) > 0 && depth < 6 {
			var childSum uint64
			for _, ch := range n.Children {
				if ch != nil {
					childSum += ch.PhysicalBytes
					walk(ch, depth+1)
				}
			}
			if n.PhysicalBytes > childSum {
				otherBytes += n.PhysicalBytes - childSum
			}
			return
		}
		if !n.IsDir {
			switch classifyFileExt(n.Name) {
			case catModel:
				modelBytes += n.PhysicalBytes
				return
			case catMedia:
				mediaBytes += n.PhysicalBytes
				return
			case catArchive:
				archiveBytes += n.PhysicalBytes
				return
			}
		}
		otherBytes += n.PhysicalBytes
	}

	if len(root.Children) > 0 {
		for _, ch := range root.Children {
			walk(ch, 0)
		}
	} else {
		walk(root, 0)
	}

	all := []breakdownCategory{
		{ID: "model", Label: "模型/数据", Bytes: modelBytes, Color: s.LightDark(s.Hex("#3B82F6"), s.Hex("#60A5FA"))},
		{ID: "sparse", Label: "稀疏虚拟盘", Bytes: sparseBytes, Color: s.LightDark(s.Hex("#6366F1"), s.Hex("#818CF8"))},
		{ID: "cache", Label: "开发缓存", Bytes: cacheBytes, Color: s.LightDark(s.Hex("#F59E0B"), s.Hex("#FBBF24"))},
		{ID: "media", Label: "媒体影音", Bytes: mediaBytes, Color: s.LightDark(s.Hex("#14B8A6"), s.Hex("#2DD4BF"))},
		{ID: "archive", Label: "归档/程序", Bytes: archiveBytes, Color: s.LightDark(s.Hex("#0EA5E9"), s.Hex("#38BDF8"))},
		{ID: "other", Label: "其他内容", Bytes: otherBytes, Color: s.LightDark(s.Hex("#94A3B8"), s.Hex("#64748B"))},
	}

	out := make([]breakdownCategory, 0, len(all))
	for _, cat := range all {
		if cat.Bytes > 0 {
			out = append(out, cat)
		}
	}
	return out
}

// modernTileVisual computes a clean, modern DaisyDisk / Linear / Apple-Storage-inspired
// visual treatment for each tile.
func modernTileVisual(tr dr.NestedTreemapRect, isDark bool) tileVisual {
	n := tr.Node
	if n == nil {
		return tileVisual{
			fill:   modernCanvasBg(isDark),
			border: s.Hex("#CBD5E1"),
			accent: s.Hex("#64748B"),
			text:   s.Hex("#0F172A"),
		}
	}

	// 1. Free disk space block: calm fresh emerald
	if tr.IsFreeSpace {
		if isDark {
			return tileVisual{
				fill:          s.Hex("#0F291E"),
				border:        s.Hex("#1F5A40"),
				accent:        s.Hex("#34D399"),
				text:          s.Hex("#D1FAE5"),
				subText:       s.Hex("#6EE7B7"),
				pillBg:        s.RGBA(52, 211, 153, 0.16),
				pillText:      s.Hex("#6EE7B7"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          s.Hex("#ECFDF5"),
			border:        s.Hex("#A7F3D0"),
			accent:        s.Hex("#10B981"),
			text:          s.Hex("#064E3B"),
			subText:       s.Hex("#047857"),
			pillBg:        s.RGBA(16, 185, 129, 0.14),
			pillText:      s.Hex("#047857"),
			showAccentBar: true,
		}
	}

	// 2. Cloud-only 0B placeholder: airy cyan dashed tile
	if n.CloudOnly {
		if isDark {
			return tileVisual{
				fill:          s.Hex("#0D2731"),
				border:        s.Hex("#0E7490"),
				accent:        s.Hex("#22D3EE"),
				text:          s.Hex("#CFFAFE"),
				subText:       s.Hex("#67E8F9"),
				pillBg:        s.RGBA(34, 211, 238, 0.16),
				pillText:      s.Hex("#67E8F9"),
				showAccentBar: false,
				badgeText:     "云端 0B",
			}
		}
		return tileVisual{
			fill:          s.Hex("#ECFEFF"),
			border:        s.Hex("#67E8F9"),
			accent:        s.Hex("#06B6D4"),
			text:          s.Hex("#164E63"),
			subText:       s.Hex("#0E7490"),
			pillBg:        s.RGBA(6, 182, 212, 0.14),
			pillText:      s.Hex("#0E7490"),
			showAccentBar: false,
			badgeText:     "云端 0B",
		}
	}

	// 3. Sparse / Virtual disk files (.vhdx, .vmdk, .qcow2): modern indigo-violet
	if n.Sparse {
		if isDark {
			return tileVisual{
				fill:          s.Hex("#1E1B4B"),
				border:        s.Hex("#4338CA"),
				accent:        s.Hex("#818CF8"),
				text:          s.Hex("#E0E7FF"),
				subText:       s.Hex("#A5B4FC"),
				pillBg:        s.RGBA(129, 140, 248, 0.18),
				pillText:      s.Hex("#C7D2FE"),
				showAccentBar: true,
				badgeText:     "稀疏",
			}
		}
		return tileVisual{
			fill:          s.Hex("#EEF2FF"),
			border:        s.Hex("#C7D2FE"),
			accent:        s.Hex("#6366F1"),
			text:          s.Hex("#1E1B4B"),
			subText:       s.Hex("#4338CA"),
			pillBg:        s.RGBA(99, 102, 241, 0.13),
			pillText:      s.Hex("#4338CA"),
			showAccentBar: true,
			badgeText:     "稀疏",
		}
	}

	// 4. Cleanable developer caches (node_modules, target, uv cache, *.previous-*): crisp warm amber
	if n.DevCacheCategory != "" {
		if isDark {
			return tileVisual{
				fill:          s.Hex("#2B1F0C"),
				border:        s.Hex("#92400E"),
				accent:        s.Hex("#FBBF24"),
				text:          s.Hex("#FEF3C7"),
				subText:       s.Hex("#FCD34D"),
				pillBg:        s.RGBA(251, 191, 36, 0.16),
				pillText:      s.Hex("#FDE68A"),
				showAccentBar: true,
				badgeText:     "可清缓存",
			}
		}
		return tileVisual{
			fill:          s.Hex("#FFFBEB"),
			border:        s.Hex("#FDE68A"),
			accent:        s.Hex("#F59E0B"),
			text:          s.Hex("#78350F"),
			subText:       s.Hex("#B45309"),
			pillBg:        s.RGBA(245, 158, 11, 0.14),
			pillText:      s.Hex("#B45309"),
			showAccentBar: true,
			badgeText:     "可清缓存",
		}
	}

	// 5. Expanded folder containers: clean neutral elevated Bento shells
	if tr.Expanded && n.IsDir {
		dotAccent := folderAccentHue(n.Name, isDark)
		if isDark {
			fills := []string{"#161B22", "#1B212A", "#212834", "#27303E"}
			borders := []string{"#2C3543", "#333E4F", "#3C485C", "#455369"}
			idx := min(tr.Depth, len(fills)-1)
			return tileVisual{
				fill:    s.Hex(fills[idx]),
				border:  s.Hex(borders[idx]),
				accent:  dotAccent,
				text:    s.Hex("#E6EDF3"),
				subText: s.Hex("#8B949E"),
			}
		}
		fills := []string{"#FFFFFF", "#F8FAFC", "#F1F5F9", "#EAF0F6"}
		borders := []string{"#CBD5E1", "#D8E1EC", "#CBD5E1", "#C2CDD9"}
		idx := min(tr.Depth, len(fills)-1)
		return tileVisual{
			fill:    s.Hex(fills[idx]),
			border:  s.Hex(borders[idx]),
			accent:  dotAccent,
			text:    s.Hex("#0F172A"),
			subText: s.Hex("#64748B"),
		}
	}

	// 6. Collapsed folders (leaf directories): soft tinted modern cards
	if n.IsDir {
		dotAccent := folderAccentHue(n.Name, isDark)
		if isDark {
			base := s.Hex("#1E2633")
			fill := base.Mix(dotAccent, 0.14)
			bdr := s.Hex("#313D4F").Mix(dotAccent, 0.25)
			return tileVisual{
				fill:          fill,
				border:        bdr,
				accent:        dotAccent,
				text:          s.Hex("#E6EDF3"),
				subText:       s.Hex("#94A3B8"),
				showAccentBar: false,
			}
		}
		base := s.Hex("#FFFFFF")
		fill := base.Mix(dotAccent, 0.08)
		bdr := s.Hex("#CBD5E1").Mix(dotAccent, 0.22)
		return tileVisual{
			fill:          fill,
			border:        bdr,
			accent:        dotAccent,
			text:          s.Hex("#0F172A"),
			subText:       s.Hex("#475569"),
			showAccentBar: false,
		}
	}

	// 7. Regular files: semantic modern category palette
	switch classifyFileExt(n.Name) {
	case catModel:
		if isDark {
			return tileVisual{
				fill:          s.Hex("#142642"),
				border:        s.Hex("#1E4B8C"),
				accent:        s.Hex("#60A5FA"),
				text:          s.Hex("#DBEAFE"),
				subText:       s.Hex("#93C5FD"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          s.Hex("#EFF6FF"),
			border:        s.Hex("#BFDBFE"),
			accent:        s.Hex("#3B82F6"),
			text:          s.Hex("#1E3A8A"),
			subText:       s.Hex("#2563EB"),
			showAccentBar: true,
		}

	case catMedia:
		if isDark {
			return tileVisual{
				fill:          s.Hex("#0E2927"),
				border:        s.Hex("#145C56"),
				accent:        s.Hex("#2DD4BF"),
				text:          s.Hex("#CCFBF1"),
				subText:       s.Hex("#5EEAD4"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          s.Hex("#F0FDFA"),
			border:        s.Hex("#99F6E4"),
			accent:        s.Hex("#14B8A6"),
			text:          s.Hex("#134E4A"),
			subText:       s.Hex("#0F766E"),
			showAccentBar: true,
		}

	case catArchive:
		if isDark {
			return tileVisual{
				fill:          s.Hex("#102738"),
				border:        s.Hex("#18547D"),
				accent:        s.Hex("#38BDF8"),
				text:          s.Hex("#E0F2FE"),
				subText:       s.Hex("#7DD3FC"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          s.Hex("#F0F9FF"),
			border:        s.Hex("#BAE6FD"),
			accent:        s.Hex("#0EA5E9"),
			text:          s.Hex("#0C4A6E"),
			subText:       s.Hex("#0284C7"),
			showAccentBar: true,
		}

	default:
		if isDark {
			return tileVisual{
				fill:    s.Hex("#1D2532"),
				border:  s.Hex("#334155"),
				accent:  s.Hex("#94A3B8"),
				text:    s.Hex("#E2E8F0"),
				subText: s.Hex("#94A3B8"),
			}
		}
		return tileVisual{
			fill:    s.Hex("#F8FAFC"),
			border:  s.Hex("#CBD5E1"),
			accent:  s.Hex("#64748B"),
			text:    s.Hex("#1E293B"),
			subText: s.Hex("#475569"),
		}
	}
}
