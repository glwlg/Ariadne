package diskradar

import (
	"hash/fnv"
	"path/filepath"
	"strings"

	dr "fancun/internal/diskradar"

	"github.com/egoist/mygo/ui"
)

type tileVisual struct {
	fill          ui.Color
	border        ui.Color
	accent        ui.Color
	text          ui.Color
	subText       ui.Color
	pillBg        ui.Color
	pillText      ui.Color
	showAccentBar bool
	badgeText     string
}

// modernCanvasBg returns the crisp neutral canvas surface behind Bento treemap cards.
func modernCanvasBg(isDark bool) ui.Color {
	if isDark {
		return ui.Hex("#0D1117")
	}
	return ui.Hex("#F1F5F9")
}

// folderAccentHue deterministically assigns a calm modern semantic accent dot
// to each directory so major branches remain visually distinguishable at a glance.
func folderAccentHue(name string, isDark bool) ui.Color {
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
		return ui.Hex(darkAccents[idx])
	}
	return ui.Hex(lightAccents[idx])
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

// modernTileVisual computes a clean, modern DaisyDisk / Linear / Apple-Storage-inspired
// visual treatment for each tile — completely replacing retro khaki/brown SpaceSniffer styling.
func modernTileVisual(tr dr.NestedTreemapRect, isDark bool) tileVisual {
	n := tr.Node
	if n == nil {
		return tileVisual{
			fill:   modernCanvasBg(isDark),
			border: ui.Hex("#CBD5E1"),
			accent: ui.Hex("#64748B"),
			text:   ui.Hex("#0F172A"),
		}
	}

	// 1. Free disk space block: calm fresh emerald
	if tr.IsFreeSpace {
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#0F291E"),
				border:        ui.Hex("#1F5A40"),
				accent:        ui.Hex("#34D399"),
				text:          ui.Hex("#D1FAE5"),
				subText:       ui.Hex("#6EE7B7"),
				pillBg:        ui.RGBA(52, 211, 153, 0.16),
				pillText:      ui.Hex("#6EE7B7"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          ui.Hex("#ECFDF5"),
			border:        ui.Hex("#A7F3D0"),
			accent:        ui.Hex("#10B981"),
			text:          ui.Hex("#064E3B"),
			subText:       ui.Hex("#047857"),
			pillBg:        ui.RGBA(16, 185, 129, 0.14),
			pillText:      ui.Hex("#047857"),
			showAccentBar: true,
		}
	}

	// 2. Cloud-only 0B placeholder: airy cyan dashed tile
	if n.CloudOnly {
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#0D2731"),
				border:        ui.Hex("#0E7490"),
				accent:        ui.Hex("#22D3EE"),
				text:          ui.Hex("#CFFAFE"),
				subText:       ui.Hex("#67E8F9"),
				pillBg:        ui.RGBA(34, 211, 238, 0.16),
				pillText:      ui.Hex("#67E8F9"),
				showAccentBar: false,
				badgeText:     "云端 0B",
			}
		}
		return tileVisual{
			fill:          ui.Hex("#ECFEFF"),
			border:        ui.Hex("#67E8F9"),
			accent:        ui.Hex("#06B6D4"),
			text:          ui.Hex("#164E63"),
			subText:       ui.Hex("#0E7490"),
			pillBg:        ui.RGBA(6, 182, 212, 0.14),
			pillText:      ui.Hex("#0E7490"),
			showAccentBar: false,
			badgeText:     "云端 0B",
		}
	}

	// 3. Sparse / Virtual disk files (.vhdx, .vmdk, .qcow2): modern indigo-violet
	if n.Sparse {
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#1E1B4B"),
				border:        ui.Hex("#4338CA"),
				accent:        ui.Hex("#818CF8"),
				text:          ui.Hex("#E0E7FF"),
				subText:       ui.Hex("#A5B4FC"),
				pillBg:        ui.RGBA(129, 140, 248, 0.18),
				pillText:      ui.Hex("#C7D2FE"),
				showAccentBar: true,
				badgeText:     "稀疏",
			}
		}
		return tileVisual{
			fill:          ui.Hex("#EEF2FF"),
			border:        ui.Hex("#C7D2FE"),
			accent:        ui.Hex("#6366F1"),
			text:          ui.Hex("#1E1B4B"),
			subText:       ui.Hex("#4338CA"),
			pillBg:        ui.RGBA(99, 102, 241, 0.13),
			pillText:      ui.Hex("#4338CA"),
			showAccentBar: true,
			badgeText:     "稀疏",
		}
	}

	// 4. Cleanable developer caches (node_modules, target, uv cache, *.previous-*): crisp warm amber
	if n.DevCacheCategory != "" {
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#2B1F0C"),
				border:        ui.Hex("#92400E"),
				accent:        ui.Hex("#FBBF24"),
				text:          ui.Hex("#FEF3C7"),
				subText:       ui.Hex("#FCD34D"),
				pillBg:        ui.RGBA(251, 191, 36, 0.16),
				pillText:      ui.Hex("#FDE68A"),
				showAccentBar: true,
				badgeText:     "可清缓存",
			}
		}
		return tileVisual{
			fill:          ui.Hex("#FFFBEB"),
			border:        ui.Hex("#FDE68A"),
			accent:        ui.Hex("#F59E0B"),
			text:          ui.Hex("#78350F"),
			subText:       ui.Hex("#B45309"),
			pillBg:        ui.RGBA(245, 158, 11, 0.14),
			pillText:      ui.Hex("#B45309"),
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
				fill:    ui.Hex(fills[idx]),
				border:  ui.Hex(borders[idx]),
				accent:  dotAccent,
				text:    ui.Hex("#E6EDF3"),
				subText: ui.Hex("#8B949E"),
			}
		}
		fills := []string{"#FFFFFF", "#F8FAFC", "#F1F5F9", "#EAF0F6"}
		borders := []string{"#CBD5E1", "#D8E1EC", "#CBD5E1", "#C2CDD9"}
		idx := min(tr.Depth, len(fills)-1)
		return tileVisual{
			fill:    ui.Hex(fills[idx]),
			border:  ui.Hex(borders[idx]),
			accent:  dotAccent,
			text:    ui.Hex("#0F172A"),
			subText: ui.Hex("#64748B"),
		}
	}

	// 6. Collapsed folders (leaf directories): soft tinted modern cards (zero muddy brown!)
	if n.IsDir {
		dotAccent := folderAccentHue(n.Name, isDark)
		if isDark {
			base := ui.Hex("#1E2633")
			fill := base.Mix(dotAccent, 0.14)
			bdr := ui.Hex("#313D4F").Mix(dotAccent, 0.25)
			return tileVisual{
				fill:          fill,
				border:        bdr,
				accent:        dotAccent,
				text:          ui.Hex("#E6EDF3"),
				subText:       ui.Hex("#94A3B8"),
				showAccentBar: false,
			}
		}
		base := ui.Hex("#FFFFFF")
		fill := base.Mix(dotAccent, 0.08)
		bdr := ui.Hex("#CBD5E1").Mix(dotAccent, 0.22)
		return tileVisual{
			fill:          fill,
			border:        bdr,
			accent:        dotAccent,
			text:          ui.Hex("#0F172A"),
			subText:       ui.Hex("#475569"),
			showAccentBar: false,
		}
	}

	// 7. Regular files: semantic modern category palette
	switch classifyFileExt(n.Name) {
	case catModel:
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#142642"),
				border:        ui.Hex("#1E4B8C"),
				accent:        ui.Hex("#60A5FA"),
				text:          ui.Hex("#DBEAFE"),
				subText:       ui.Hex("#93C5FD"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          ui.Hex("#EFF6FF"),
			border:        ui.Hex("#BFDBFE"),
			accent:        ui.Hex("#3B82F6"),
			text:          ui.Hex("#1E3A8A"),
			subText:       ui.Hex("#2563EB"),
			showAccentBar: true,
		}

	case catMedia:
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#0E2927"),
				border:        ui.Hex("#145C56"),
				accent:        ui.Hex("#2DD4BF"),
				text:          ui.Hex("#CCFBF1"),
				subText:       ui.Hex("#5EEAD4"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          ui.Hex("#F0FDFA"),
			border:        ui.Hex("#99F6E4"),
			accent:        ui.Hex("#14B8A6"),
			text:          ui.Hex("#134E4A"),
			subText:       ui.Hex("#0F766E"),
			showAccentBar: true,
		}

	case catArchive:
		if isDark {
			return tileVisual{
				fill:          ui.Hex("#102738"),
				border:        ui.Hex("#18547D"),
				accent:        ui.Hex("#38BDF8"),
				text:          ui.Hex("#E0F2FE"),
				subText:       ui.Hex("#7DD3FC"),
				showAccentBar: true,
			}
		}
		return tileVisual{
			fill:          ui.Hex("#F0F9FF"),
			border:        ui.Hex("#BAE6FD"),
			accent:        ui.Hex("#0EA5E9"),
			text:          ui.Hex("#0C4A6E"),
			subText:       ui.Hex("#0284C7"),
			showAccentBar: true,
		}

	default:
		if isDark {
			return tileVisual{
				fill:    ui.Hex("#1D2532"),
				border:  ui.Hex("#334155"),
				accent:  ui.Hex("#94A3B8"),
				text:    ui.Hex("#E2E8F0"),
				subText: ui.Hex("#94A3B8"),
			}
		}
		return tileVisual{
			fill:    ui.Hex("#F8FAFC"),
			border:  ui.Hex("#CBD5E1"),
			accent:  ui.Hex("#64748B"),
			text:    ui.Hex("#1E293B"),
			subText: ui.Hex("#475569"),
		}
	}
}
