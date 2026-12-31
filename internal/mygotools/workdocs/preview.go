package workdocsui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

func diagramWebModeForDoc(d wd.Document) webPreviewMode {
	lower := strings.ToLower(d.Name)
	switch {
	case strings.HasSuffix(lower, ".drawio") || strings.HasSuffix(lower, ".dio") || strings.HasSuffix(lower, ".drawio.xml") || strings.HasSuffix(lower, ".drawio.svg"):
		return webModeDrawio
	case strings.HasSuffix(lower, ".mmd") || strings.HasSuffix(lower, ".mermaid"):
		return webModeMermaid
	case strings.HasSuffix(lower, ".excalidraw") || strings.HasSuffix(lower, ".excalidraw.json") || strings.HasSuffix(lower, ".excalidraw.svg"):
		return webModeExcalidraw
	case strings.HasSuffix(lower, ".xmind"):
		return webModeXMind
	default:
		return ""
	}
}

func markdownHasMermaid(text string) bool {
	return strings.Contains(strings.ToLower(text), "```mermaid")
}

func isInteractiveSheetExt(filePath string) bool {
	switch normalizedOfficeExt(filePath) {
	case ".xlsx", ".xlsm", ".csv", ".tsv":
		return true
	default:
		return false
	}
}

func isRedactedOOXMLExt(filePath string) bool {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".docx", ".pptx", ".xlsx", ".xlsm":
		return true
	default:
		return false
	}
}

func isWordOrPPTXExt(filePath string) bool {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".docx", ".pptx":
		return true
	default:
		return false
	}
}

func (c *controller) isDocRedactedView(docID string) bool {
	return docID != "" && c.redactedViewByDoc[docID]
}

func (c *controller) setDocRedactedView(docID string, on bool) {
	if docID == "" {
		return
	}
	if c.redactedViewByDoc == nil {
		c.redactedViewByDoc = make(map[string]bool)
	}
	if on {
		c.redactedViewByDoc[docID] = true
	} else {
		delete(c.redactedViewByDoc, docID)
	}
}

func (c *controller) isDocRedactedPlainText(docID string) bool {
	return docID != "" && c.redactedPlainTextByDoc[docID]
}

func (c *controller) setDocRedactedPlainText(docID string, on bool) {
	if docID == "" {
		return
	}
	if c.redactedPlainTextByDoc == nil {
		c.redactedPlainTextByDoc = make(map[string]bool)
	}
	if on {
		c.redactedPlainTextByDoc[docID] = true
	} else {
		delete(c.redactedPlainTextByDoc, docID)
	}
}

func (c *controller) renderRightPreview(ctx *ui.Context, rev uint64, doc *wd.Document, stats wd.ServiceStats) {
	ui.Column(ctx).Fill().Grow(1).MinWidth(0).Background(pal.canvas).Children(func() {
		// 0. Browser-style Document Tab Strip (open multiple files, switch back, batch close)
		c.renderDocTabBar(ctx, rev)

		if doc == nil {
			c.activeNativeSelection = ""
			c.releaseEmbeddedPreviews()
			ui.Column(ctx).Fill().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Icon(ctx, lucide.FileText()).Size(32, 32).TextColor(pal.borderStrong)
				msg := "从左侧选择文档开始阅读或脱敏预览"
				if c.closedAllTabs {
					msg = "已关闭全部标签 · 从左侧点击任意文档即可在新标签中打开"
				}
				ui.Text(ctx, msg).FontSize(13).TextColor(pal.inkMuted)
			})
			return
		}

		d := *doc
		redResult, access := c.ensurePreviewMeta(rev, d)

		isOfficeDoc := !d.CloudOnly && (d.Kind == wd.KindWord || d.Kind == wd.KindExcel || d.Kind == wd.KindPPT) && (isOfficeCOMExt(d.FullPath) || isNativeOfficeExt(d.FullPath))
		isExcelInteractive := !d.CloudOnly && d.Kind == wd.KindExcel && isInteractiveSheetExt(d.FullPath)
		isWordOrPPTX := !d.CloudOnly && isWordOrPPTXExt(d.FullPath)
		isRedactedOOXML := !d.CloudOnly && isRedactedOOXMLExt(d.FullPath)
		isPDFDoc := !d.CloudOnly && d.Kind == wd.KindPDF
		isHTMLDoc := !d.CloudOnly && d.Kind == wd.KindHTML
		isSVGDoc := isHTMLDoc && strings.EqualFold(filepath.Ext(d.FullPath), ".svg")
		isTableDoc := !d.CloudOnly && d.Kind == wd.KindTable
		isMediaDoc := !d.CloudOnly && d.Kind == wd.KindMedia
		diagramMode := webPreviewMode("")
		if !d.CloudOnly && d.Kind == wd.KindDiagram {
			diagramMode = diagramWebModeForDoc(d)
		}
		is3DDoc := !d.CloudOnly && d.Kind == wd.Kind3D
		isMarkdownDoc := !d.CloudOnly && d.Kind == wd.KindMarkdown
		isMDMermaid := isMarkdownDoc && markdownHasMermaid(d.ExtractedText)
		isJSONDoc := !d.CloudOnly && d.Kind == wd.KindText && (d.Ext == ".json" || d.Ext == ".jsonc")

		officeMode := c.officeViewMode[d.ID]
		if officeMode == "sheet" && !isExcelInteractive {
			officeMode = ""
		}
		if officeMode == "redpdf" && !isExcelInteractive && !isWordOrPPTX {
			officeMode = ""
		}
		if officeMode == "embed" && !isNativeOfficeExt(d.FullPath) {
			officeMode = ""
		}

		docRedacted := c.isDocRedactedView(d.ID)
		docRedactedPlain := c.isDocRedactedPlainText(d.ID)

		useOfficePDF := isOfficeDoc && !docRedacted && c.forceTextPreviewDocID != d.ID && (officeMode == "" || officeMode == "redpdf")
		useOfficeSheet := isOfficeDoc && !docRedacted && c.forceTextPreviewDocID != d.ID && officeMode == "sheet"
		useOfficeEmbed := isOfficeDoc && !docRedacted && c.forceTextPreviewDocID != d.ID && officeMode == "embed"
		usePDFWebView := isPDFDoc && !docRedacted && c.forceTextPreviewDocID != d.ID
		useHTMLWebView := isHTMLDoc && !docRedacted && c.htmlShowSourceDocID != d.ID
		useTableWebView := isTableDoc && !docRedacted && c.forceTextPreviewDocID != d.ID
		useMediaWebView := isMediaDoc && !docRedacted
		useDiagramWebView := diagramMode != "" && !docRedacted && c.forceTextPreviewDocID != d.ID
		use3DWebView := is3DDoc && !docRedacted
		useMDRichWebView := isMDMermaid && !docRedacted && c.richViewMode[d.ID] != "native"
		useJSONTreeWebView := isJSONDoc && !docRedacted && c.richViewMode[d.ID] == "jsontree"

		// High-fidelity redacted layout rendering (original file untouched; defaults to
		// pure-Go instant rich HTML for Word/PPTX with on-demand Office PDF option,
		// interactive sheet & Office PDF for Excel/CSV, plus Draw.io/XMind/Mermaid/
		// Excalidraw diagrams, HTML/SVG, rich Markdown, and JSON tree).
		redVer := ""
		if docRedacted {
			redVer = c.ensureRedactionVersion(rev)
		}
		supportsRichRedacted := !d.CloudOnly && (isRedactedOOXML || isTableDoc || isHTMLDoc || diagramMode != "" || isMDMermaid || (isJSONDoc && c.richViewMode[d.ID] == "jsontree"))
		useRedOfficeRich := docRedacted && !docRedactedPlain && isWordOrPPTX && officeMode != "redpdf"
		useRedOfficePDF := docRedacted && !docRedactedPlain && isRedactedOOXML && !useRedOfficeRich && (!isExcelInteractive || officeMode == "redpdf")
		useRedSheet := docRedacted && !docRedactedPlain && ((isExcelInteractive && officeMode != "redpdf") || isTableDoc)
		useRedHTML := docRedacted && !docRedactedPlain && isHTMLDoc && c.htmlShowSourceDocID != d.ID
		useRedDiagram := docRedacted && !docRedactedPlain && diagramMode != ""
		useRedMDRich := docRedacted && !docRedactedPlain && isMDMermaid
		useRedJSONTree := docRedacted && !docRedactedPlain && isJSONDoc && c.richViewMode[d.ID] == "jsontree"
		usingRichRedacted := useRedOfficeRich || useRedOfficePDF || useRedSheet || useRedHTML || useRedDiagram || useRedMDRich || useRedJSONTree

		occluded := c.isPreviewOccluded()

		needsWebHost := useOfficePDF || useOfficeSheet || usePDFWebView || useHTMLWebView || useTableWebView || useMediaWebView || useDiagramWebView || use3DWebView || useMDRichWebView || useJSONTreeWebView ||
			useRedOfficeRich || useRedOfficePDF || useRedSheet || useRedHTML || useRedDiagram || useRedMDRich || useRedJSONTree
		if !useOfficeEmbed && c.officeHost != nil {
			c.officeHost.Release()
		}
		if !needsWebHost && c.webHost != nil {
			c.webHost.Release()
		}
		if needsWebHost || useOfficeEmbed {
			c.activeNativeSelection = ""
		}

		// 1. Sticky 2-row Editorial Header (Zero truncation, 4 focused actions)
		ui.Column(ctx).
			Padding(12, 20, 10, 20).
			Gap(8).
			Background(pal.canvas).
			BorderWidth(0, 0, 1, 0).
			BorderColor(pal.border).
			Shrink(0).
			Children(func() {
				// Row 1: Full title + render mode badge + contextual quick-mode toggle + mono doc_id badge
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
					ui.Text(ctx, d.Name).FontSize(16).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

					modeBadge := ""
					badgeRedacted := false
					switch {
					case useRedOfficeRich:
						modeBadge = "极速脱敏排版"
						badgeRedacted = true
					case useRedOfficePDF:
						modeBadge = "脱敏原版排版"
						badgeRedacted = true
					case useRedSheet:
						modeBadge = "脱敏交互表格"
						badgeRedacted = true
					case useRedHTML:
						if isSVGDoc {
							modeBadge = "脱敏 SVG 视图"
						} else {
							modeBadge = "脱敏网页视图"
						}
						badgeRedacted = true
					case useRedDiagram:
						switch diagramMode {
						case webModeDrawio:
							modeBadge = "脱敏 Draw.io 矢量图"
						case webModeMermaid:
							modeBadge = "脱敏 Mermaid 图表"
						case webModeExcalidraw:
							modeBadge = "脱敏 Excalidraw 白板"
						case webModeXMind:
							modeBadge = "脱敏思维导图"
						}
						badgeRedacted = true
					case useRedMDRich:
						modeBadge = "脱敏富文本排版"
						badgeRedacted = true
					case useRedJSONTree:
						modeBadge = "脱敏 JSON 结构树"
						badgeRedacted = true
					case useOfficePDF:
						modeBadge = "本机 Office 渲染"
					case useOfficeSheet, useTableWebView:
						modeBadge = "交互表格视图"
					case useOfficeEmbed:
						modeBadge = "Office 嵌入视图"
					case usePDFWebView:
						modeBadge = "内置 PDF 阅读器"
					case useHTMLWebView:
						if isSVGDoc {
							modeBadge = "SVG 矢量视图"
						} else {
							modeBadge = "网页渲染视图"
						}
					case useMediaWebView:
						modeBadge = "内置媒体播放"
					case useDiagramWebView:
						switch diagramMode {
						case webModeDrawio:
							modeBadge = "Draw.io 矢量画布"
						case webModeMermaid:
							modeBadge = "Mermaid 缩放画布"
						case webModeExcalidraw:
							modeBadge = "Excalidraw 白板"
						case webModeXMind:
							modeBadge = "XMind 思维导图"
						}
					case use3DWebView:
						modeBadge = "3D WebGL 视口"
					case useMDRichWebView:
						modeBadge = "Markdown + 图表"
					case useJSONTreeWebView:
						modeBadge = "JSON 结构树"
					}
					if modeBadge != "" {
						bg, br, fg := pal.accentBg, pal.accentBorder, pal.accentText
						if badgeRedacted {
							bg, br, fg = pal.amberBg, pal.amberBorder, pal.amber
						}
						ui.Row(ctx).Height(21).Padding(0, 7).Radius(4).Background(bg).Border(1, br).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(ctx, modeBadge).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
						})
					}

					// Contextual 1-click mode toggle pills (Excel Sheet toggle / HTML Source toggle)
					if isExcelInteractive && !docRedacted && c.forceTextPreviewDocID != d.ID {
						if useOfficeSheet {
							tog := ui.Row(ctx.Key("excel-mode-office")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "切回 Office 原版").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.officeViewMode[d.ID] = ""
								c.invalidate()
							}
						} else {
							tog := ui.Row(ctx.Key("excel-mode-sheet")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "交互表格").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.officeViewMode[d.ID] = "sheet"
								c.invalidate()
							}
						}
					}
					if isHTMLDoc && !docRedacted {
						if useHTMLWebView {
							tog := ui.Row(ctx.Key("html-mode-src")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "查看源码").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.htmlShowSourceDocID = d.ID
								c.invalidate()
							}
						} else {
							tog := ui.Row(ctx.Key("html-mode-render")).Height(21).Padding(0, 7).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							tog.Children(func() {
								ui.Text(ctx, "切回渲染视图").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
							})
							if tog.Clicked() {
								c.htmlShowSourceDocID = ""
								c.invalidate()
							}
						}
					}
					if diagramMode != "" && !docRedacted {
						if useDiagramWebView {
							tog := ui.Row(ctx.Key("diag-mode-text")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "提取节点文本").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.forceTextPreviewDocID = d.ID
								c.invalidate()
							}
						} else {
							tog := ui.Row(ctx.Key("diag-mode-render")).Height(21).Padding(0, 7).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							tog.Children(func() {
								ui.Text(ctx, "切回图形视图").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
							})
							if tog.Clicked() {
								c.forceTextPreviewDocID = ""
								c.invalidate()
							}
						}
					}
					if isMDMermaid && !docRedacted {
						if useMDRichWebView {
							tog := ui.Row(ctx.Key("md-mode-native")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "极速原生阅读").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.richViewMode[d.ID] = "native"
								c.invalidate()
							}
						} else {
							tog := ui.Row(ctx.Key("md-mode-rich")).Height(21).Padding(0, 7).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							tog.Children(func() {
								ui.Text(ctx, "渲染内嵌图表").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
							})
							if tog.Clicked() {
								c.richViewMode[d.ID] = ""
								c.invalidate()
							}
						}
					}
					if isJSONDoc && !docRedacted {
						if useJSONTreeWebView {
							tog := ui.Row(ctx.Key("json-mode-text")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "纯文本视图").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.richViewMode[d.ID] = ""
								c.invalidate()
							}
						} else {
							tog := ui.Row(ctx.Key("json-mode-tree")).Height(21).Padding(0, 7).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if tog.Hovered() {
								tog.Background(pal.subtle)
							}
							tog.Children(func() {
								ui.Text(ctx, "结构树视图").FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
							})
							if tog.Clicked() {
								c.richViewMode[d.ID] = "jsontree"
								c.invalidate()
							}
						}
					}

					ui.Row(ctx).Height(21).Padding(0, 7).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(ctx, d.ID).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					})
				})

				// Row 2: Single-line metadata + 4-item Focused Action Bar
				ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Wrap().Children(func() {
					syncLabel := "本地已同步"
					if d.CloudOnly {
						syncLabel = "仅云端（未下载）"
					}
					metaStr := fmt.Sprintf("%s · %s · %s", docKindDisplayName(d), wd.FormatBytes(d.Size), syncLabel)
					ui.Text(ctx, metaStr).FontSize(12).TextColor(pal.inkMuted).SingleLine()
					if redResult.HitCount > 0 {
						entPill := ui.Row(ctx.Key("preview-ent-pill")).
							Height(20).Padding(0, 7).Gap(4).Radius(4).
							Background(pal.amberBg).Border(1, pal.amberBorder).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if entPill.Hovered() {
							entPill.BorderColor(pal.amber)
						}
						entPill.Children(func() {
							ui.Text(ctx, fmt.Sprintf("命中 %d 处脱敏规则 ▾", redResult.HitCount)).FontSize(11).FontWeight(500).TextColor(pal.amber).SingleLine()
						})
						if entPill.Clicked() {
							c.entitiesPopoverOpen = !c.entitiesPopoverOpen
							c.invalidate()
						}
						c.renderEntitiesPopover(ctx, entPill, d)
					}
					if access == wd.AccessDeny {
						ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.crimsonBg).Border(1, pal.crimsonBorder).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, "隔离目录 · 禁止 Agent 访问").FontSize(11).FontWeight(500).TextColor(pal.crimson).SingleLine()
						})
					}

					ui.Box(ctx).Grow(1).MinWidth(8)

					// Action 1: Primary Open button
					openLabel := "打开文件"
					switch d.Kind {
					case wd.KindWord:
						openLabel = "用 Word 打开"
					case wd.KindExcel, wd.KindTable:
						openLabel = "用 Excel 打开"
					case wd.KindPPT:
						openLabel = "用 PPT 打开"
					case wd.KindPDF:
						openLabel = "打开 PDF"
					case wd.KindHTML:
						openLabel = "用浏览器打开"
					case wd.KindDiagram:
						openLabel = "用默认应用打开"
					case wd.Kind3D:
						openLabel = "用系统 3D 查看"
					case wd.KindMarkdown, wd.KindText:
						openLabel = "记事本编辑"
					case wd.KindImage:
						openLabel = "看图打开"
					case wd.KindMedia:
						openLabel = "用播放器打开"
					}
					if obsidianButton(ctx.Key("open-primary"), openLabel, true).Clicked() {
						c.openDocumentPrimary(d)
					}

					// Action 2: Per-document Segmented Toggle [ 原文预览 | 脱敏视角 ]
					ui.Row(ctx).
						Height(28).Padding(2).Radius(6).
						Background(pal.chrome).Border(1, pal.border).
						AlignItems(ui.Center).Shrink(0).
						Children(func() {
							origBtn := ui.Row(ctx.Key("mode-orig")).
								Height(24).Padding(0, 10).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if !docRedacted {
								origBtn.Background(pal.canvas).Shadow(0, 1, 2, 0, ui.RGBA(15, 23, 42, 0.08))
							}
							origBtn.Children(func() {
								fg := pal.inkSecondary
								fw := 400
								if !docRedacted {
									fg = pal.accentText
									fw = 600
								}
								ui.Text(ctx, "原文预览").FontSize(12).FontWeight(fw).TextColor(fg).SingleLine()
							})
							if origBtn.Clicked() {
								c.setDocRedactedView(d.ID, false)
								c.inspectedToken = ""
								c.invalidate()
							}

							redBtn := ui.Row(ctx.Key("mode-red")).
								Height(24).Padding(0, 10).Gap(4).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if docRedacted {
								redBtn.Background(pal.canvas).Shadow(0, 1, 2, 0, ui.RGBA(15, 23, 42, 0.08))
							}
							redBtn.Children(func() {
								ui.Icon(ctx, lucide.Shield()).Size(12, 12).TextColor(pal.amber)
								fg := pal.inkSecondary
								fw := 400
								if docRedacted {
									fg = pal.amber
									fw = 600
								}
								ui.Text(ctx, "脱敏视角").FontSize(12).FontWeight(fw).TextColor(fg).SingleLine()
							})
							if redBtn.Clicked() {
								c.setDocRedactedView(d.ID, true)
								c.invalidate()
							}
						})

					// Action 3: Redact & Copy File to OS Clipboard (Ctrl+V upload to browser AI)
					if !d.CloudOnly {
						if obsidianButton(ctx.Key("copy-redacted-file"), "脱敏复制文件", false).Clicked() {
							path := d.FullPath
							go func() {
								res, err := c.deps.Service.CopyRedactedFilesToClipboard([]string{path}, "workbench")
								if err != nil {
									c.showToast("脱敏拦截：" + err.Error())
									return
								}
								c.showToast("✓ " + res.FormatReceiptSummary())
							}()
						}
					}

					// Action 4: Copy Redacted Text
					if obsidianButton(ctx.Key("copy-redacted"), "复制脱敏文本", false).Clicked() {
						c.copyText(redResult.RedactedText, fmt.Sprintf("已复制脱敏文本（保护 %d 处）", redResult.HitCount))
					}

					// Action 4: Overflow menu "⋯"
					moreBtn := ui.ButtonBase(ctx.Key("preview-more")).
						Size(28, 28).Radius(5).Background(pal.canvas).Border(1, pal.border).
						AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if moreBtn.Hovered() {
						moreBtn.Background(pal.subtle)
					}
					moreBtn.Children(func() {
						ui.Icon(ctx, lucide.Ellipsis()).Size(14, 14).TextColor(pal.inkPrimary)
					})
					if moreBtn.Clicked() {
						c.overflowOpen = !c.overflowOpen
						c.invalidate()
					}
					ui.PopoverBase(ctx, moreBtn, &c.overflowOpen, func(panel ui.Element) {
						panel.AttachTo(moreBtn, ui.AnchorBottomRight, ui.AnchorTopRight).
							Margin(4, 0, 0, 0).Width(204).Padding(5).Radius(7).
							Background(pal.canvas).Border(1, pal.border).
							Shadow(0, 6, 20, 0, ui.RGBA(15, 23, 42, 0.08))
						panel.Children(func() {
							ui.Column(ctx).Gap(2).AlignSelf(ui.Stretch).Children(func() {
								menuRow := func(key, label string, icon *ui.SVG, danger bool, onClick func()) {
									r := ui.Row(ctx.Key(key)).Height(30).Padding(0, 8).Gap(7).Radius(4).
										AlignItems(ui.Center).AlignSelf(ui.Stretch).Cursor(ui.CursorPointer)
									if r.Hovered() {
										r.Background(pal.subtle)
									}
									fg := pal.inkPrimary
									if danger {
										fg = pal.crimson
									}
									r.Children(func() {
										ui.Icon(ctx, icon).Size(13, 13).TextColor(fg)
										ui.Text(ctx, label).FontSize(12).TextColor(fg).SingleLine()
									})
									if r.Clicked() {
										c.overflowOpen = false
										onClick()
									}
								}

								starLbl := "加入星标收藏"
								if d.Starred {
									starLbl = "取消星标收藏"
								}
								menuRow("ov-star", starLbl, lucide.Star(), false, func() {
									_, _ = c.deps.Service.ToggleStar(d.ID)
								})
								if !d.CloudOnly {
									menuRow("ov-rename", "重命名 (F2)", lucide.Pencil(), false, func() {
										c.beginRenameDoc(d)
									})
									menuRow("ov-dup", "创建副本", lucide.CopyPlus(), false, func() {
										if dup, err := c.deps.Service.DuplicateDocument(d.ID); err != nil {
											c.showToast(err.Error())
										} else {
											c.openDocInTab(dup.ID)
											c.showToast("已创建副本：" + dup.Name)
										}
									})
									menuRow("ov-export-redacted", "导出脱敏副本…", lucide.Download(), false, func() {
										c.exportRedactedDocumentDialog(d)
									})
									menuRow("ov-move", "移动到目录…", lucide.FolderInput(), false, func() {
										c.beginMoveDoc(d)
									})
								}
								if isOfficeDoc {
									if officeMode != "" || c.forceTextPreviewDocID == d.ID {
										menuRow("ov-off-pdf", "切回本机 Office 高保真渲染", lucide.Monitor(), false, func() {
											c.officeViewMode[d.ID] = ""
											c.forceTextPreviewDocID = ""
											c.invalidate()
										})
									}
									if isExcelInteractive && officeMode != "sheet" {
										menuRow("ov-off-sheet", "切到交互表格视图", lucide.Table(), false, func() {
											c.officeViewMode[d.ID] = "sheet"
											c.forceTextPreviewDocID = ""
											c.invalidate()
										})
									}
									if isNativeOfficeExt(d.FullPath) && officeMode != "embed" {
										menuRow("ov-off-embed", "切到经典 Office 嵌入视图", lucide.LayoutGrid(), false, func() {
											c.officeViewMode[d.ID] = "embed"
											c.forceTextPreviewDocID = ""
											c.invalidate()
										})
									}
									if c.forceTextPreviewDocID != d.ID {
										menuRow("ov-text-extract", "查看纯文本提取", lucide.FileText(), false, func() {
											c.forceTextPreviewDocID = d.ID
											c.invalidate()
										})
									}
								} else if isPDFDoc || isTableDoc {
									if c.forceTextPreviewDocID == d.ID {
										menuRow("ov-native-render", "切回内置阅读器", lucide.Monitor(), false, func() {
											c.forceTextPreviewDocID = ""
											c.invalidate()
										})
									} else {
										menuRow("ov-text-extract", "查看纯文本提取", lucide.FileText(), false, func() {
											c.forceTextPreviewDocID = d.ID
											c.invalidate()
										})
									}
								} else if isHTMLDoc {
									if c.htmlShowSourceDocID == d.ID {
										menuRow("ov-html-render", "切回网页渲染视图", lucide.Globe(), false, func() {
											c.htmlShowSourceDocID = ""
											c.invalidate()
										})
									} else {
										menuRow("ov-html-src", "查看网页源码", lucide.Code(), false, func() {
											c.htmlShowSourceDocID = d.ID
											c.invalidate()
										})
									}
								}
								menuRow("ov-dict", "添加敏感词到全局词典", lucide.ShieldPlus(), false, func() {
									c.openQuickDictPrefilled("")
								})
								if !d.CloudOnly {
									menuRow("ov-ai-scan", "AI 本地模型扫描敏感词…", lucide.Sparkles(), false, func() {
										c.openSmartScanForDoc(d)
									})
								}
								if c.deps.ReadClipboard != nil {
									menuRow("ov-dict-clip", "将剪贴板文字添加为敏感词", lucide.ClipboardPlus(), false, func() {
										clip := strings.TrimSpace(c.deps.ReadClipboard())
										if clip == "" {
											c.showToast("剪贴板为空，请先复制需要脱敏的文字")
											return
										}
										c.openAddDictModal(clip, c.addDictCat)
									})
								}
								if d.Kind == wd.KindImage {
									menuRow("ov-ocr", "识别图片文字 (OCR)", lucide.ScanText(), false, func() {
										c.triggerDocOCR(d.ID)
									})
								}
								menuRow("ov-reveal", "在资源管理器中定位", lucide.FolderOpen(), false, func() {
									if c.deps.RevealInExplorer != nil {
										_ = c.deps.RevealInExplorer(d.FullPath)
									}
								})
								if d.DirRel != "" {
									if access == wd.AccessDeny {
										menuRow("ov-unisolate", "解除目录隔离", lucide.Unlock(), false, func() {
											_, _ = c.deps.Service.SetDirPolicy(d.WorkspaceID, d.DirRel, wd.AccessReadWrite)
											c.showToast("已恢复目录读写（脱敏）权限")
										})
									} else {
										menuRow("ov-isolate", "隔离所在目录 (禁 MCP)", lucide.Lock(), true, func() {
											_, _ = c.deps.Service.SetDirPolicy(d.WorkspaceID, d.DirRel, wd.AccessDeny)
											c.showToast("已隔离目录：" + d.DirRel)
										})
									}
								}
								menuRow("ov-delete", "移入回收站…", lucide.Trash2(), true, func() {
									c.beginDeleteDoc(d)
								})
							})
						})
					})
				})
			})

		// 2. Redacted Mode Banner
		if docRedacted {
			ui.Row(ctx).
				Padding(8, 20).Gap(10).AlignItems(ui.Center).Wrap().
				Background(pal.amberBg).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.amberBorder).
				Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.Shield()).Size(14, 14).TextColor(pal.amber)
					bannerText := fmt.Sprintf("当前为 Agent 可见视图 · 已按全局词典自动脱敏 %d 处实体 · 真实明文仅留存本机", redResult.HitCount)
					if usingRichRedacted {
						bannerText = fmt.Sprintf("脱敏高保真视图 · 已按全局词典自动隐藏 %d 处敏感实体 · 原文件完好不动", redResult.HitCount)
					}
					ui.Text(ctx, bannerText).FontSize(12).TextColor(pal.amber).Grow(1).MinWidth(200)

					if supportsRichRedacted {
						ui.Row(ctx).
							Height(24).Padding(2).Radius(5).
							Background(pal.canvas).Border(1, pal.amberBorder).
							AlignItems(ui.Center).Shrink(0).
							Children(func() {
								richBtn := ui.Row(ctx.Key("red-sub-rich")).
									Height(20).Padding(0, 8).Radius(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if !docRedactedPlain {
									richBtn.Background(pal.amberBg)
								}
								richBtn.Children(func() {
									fg := pal.inkSecondary
									fw := 400
									if !docRedactedPlain {
										fg = pal.amber
										fw = 600
									}
									ui.Text(ctx, "高保真排版").FontSize(11).FontWeight(fw).TextColor(fg).SingleLine()
								})
								if richBtn.Clicked() {
									c.setDocRedactedPlainText(d.ID, false)
									c.invalidate()
								}

								txtBtn := ui.Row(ctx.Key("red-sub-text")).
									Height(20).Padding(0, 8).Radius(3).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if docRedactedPlain {
									txtBtn.Background(pal.amberBg)
								}
								txtBtn.Children(func() {
									fg := pal.inkSecondary
									fw := 400
									if docRedactedPlain {
										fg = pal.amber
										fw = 600
									}
									ui.Text(ctx, "Agent 纯文本").FontSize(11).FontWeight(fw).TextColor(fg).SingleLine()
								})
								if txtBtn.Clicked() {
									c.setDocRedactedPlainText(d.ID, true)
									c.invalidate()
								}
							})
					}

					if isWordOrPPTX && !docRedactedPlain {
						if useRedOfficePDF {
							sw := ui.Row(ctx.Key("red-doc-instant")).Height(24).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if sw.Hovered() {
								sw.Background(pal.subtle)
							}
							sw.Children(func() {
								ui.Text(ctx, "切回极速排版").FontSize(11).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
							})
							if sw.Clicked() {
								c.officeViewMode[d.ID] = ""
								c.invalidate()
							}
						} else {
							sw := ui.Row(ctx.Key("red-doc-pdf")).Height(24).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if sw.Hovered() {
								sw.Background(pal.subtle)
							}
							sw.Children(func() {
								ui.Text(ctx, "Office 原版 PDF").FontSize(11).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
							})
							if sw.Clicked() {
								c.officeViewMode[d.ID] = "redpdf"
								c.invalidate()
							}
						}
					}

					if isExcelInteractive && !docRedactedPlain {
						if useRedOfficePDF {
							sw := ui.Row(ctx.Key("red-xlsx-sheet")).Height(24).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if sw.Hovered() {
								sw.Background(pal.subtle)
							}
							sw.Children(func() {
								ui.Text(ctx, "交互脱敏表格").FontSize(11).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
							})
							if sw.Clicked() {
								c.officeViewMode[d.ID] = ""
								c.invalidate()
							}
						} else {
							sw := ui.Row(ctx.Key("red-xlsx-pdf")).Height(24).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if sw.Hovered() {
								sw.Background(pal.subtle)
							}
							sw.Children(func() {
								ui.Text(ctx, "Office 打印排版").FontSize(11).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
							})
							if sw.Clicked() {
								c.officeViewMode[d.ID] = "redpdf"
								c.invalidate()
							}
						}
					}

					if !usingRichRedacted {
						revToggle := ui.Row(ctx.Key("hover-reveal")).Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						revToggle.Children(func() {
							boxBg := pal.canvas
							if c.hoverRevealOrig {
								boxBg = pal.accent
							}
							ui.Row(ctx).Size(14, 14).Radius(3).Background(boxBg).Border(1, pal.accent).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								if c.hoverRevealOrig {
									ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
								}
							})
							ui.Text(ctx, "点击查看原文").FontSize(12).TextColor(pal.inkPrimary).SingleLine()
						})
						if revToggle.Clicked() {
							c.hoverRevealOrig = !c.hoverRevealOrig
							if !c.hoverRevealOrig {
								c.inspectedToken = ""
							}
							c.invalidate()
						}
					}

					if !d.CloudOnly {
						scanBtn := ui.Row(ctx.Key("red-ai-scan")).Height(24).Padding(0, 8).Gap(4).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if scanBtn.Hovered() {
							scanBtn.BorderColor(pal.amber)
						}
						scanBtn.Children(func() {
							ui.Icon(ctx, lucide.Sparkles()).Size(12, 12).TextColor(pal.amber)
							ui.Text(ctx, "AI 扫描敏感词").FontSize(11).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
						})
						if scanBtn.Clicked() {
							c.openSmartScanForDoc(d)
						}

						expBtn := ui.Row(ctx.Key("red-export-copy")).Height(24).Padding(0, 8).Gap(4).Radius(4).Background(pal.canvas).Border(1, pal.amberBorder).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if expBtn.Hovered() {
							expBtn.BorderColor(pal.amber)
						}
						expBtn.Children(func() {
							ui.Icon(ctx, lucide.Download()).Size(12, 12).TextColor(pal.amber)
							ui.Text(ctx, "导出脱敏副本").FontSize(11).FontWeight(600).TextColor(pal.amber).SingleLine()
						})
						if expBtn.Clicked() {
							c.exportRedactedDocumentDialog(d)
						}
					}

					manageLink := ui.Row(ctx.Key("goto-dict-link")).Padding(2, 6).Radius(4).Cursor(ui.CursorPointer).Shrink(0)
					if manageLink.Hovered() {
						manageLink.Background(pal.amberBorder)
					}
					manageLink.Children(func() {
						ui.Text(ctx, "管理全局词典 →").FontSize(12).FontWeight(500).TextColor(pal.amber).SingleLine()
					})
					if manageLink.Clicked() {
						c.openSettings(settingsTabDict)
					}
				})
		}

		// Optional banner when user forced extracted text view on Office/PDF/CSV
		if !docRedacted && c.forceTextPreviewDocID == d.ID && (isOfficeDoc || isPDFDoc || isTableDoc) {
			ui.Row(ctx).Padding(7, 20).Gap(10).AlignItems(ui.Center).Background(pal.chrome).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).Children(func() {
				ui.Text(ctx, "纯文本提取视图").FontSize(12).TextColor(pal.inkSecondary).Grow(1)
				if obsidianButton(ctx.Key("back-to-native-preview"), "切回原位预览", false).Height(24).Clicked() {
					c.forceTextPreviewDocID = ""
					c.invalidate()
				}
			})
		}

		// 3. Main Content Body
		switch {
		case useRedOfficeRich:
			c.renderWebPreviewBody(ctx, d, webModeOfficeRich, true, redVer, occluded, "正在极速渲染脱敏排版…")
		case useRedOfficePDF:
			c.renderRedactedOfficePDFBody(ctx, d, redVer, isExcelInteractive, occluded)
		case useRedSheet:
			c.renderWebPreviewBody(ctx, d, webModeSheet, true, redVer, occluded, "正在构建脱敏交互表格…")
		case useRedHTML:
			c.renderWebPreviewBody(ctx, d, webModeHTML, true, redVer, occluded, "正在渲染脱敏网页视图…")
		case useRedDiagram:
			c.renderWebPreviewBody(ctx, d, diagramMode, true, redVer, occluded, "正在渲染脱敏矢量图表…")
		case useRedMDRich:
			c.renderWebPreviewBody(ctx, d, webModeMarkdown, true, redVer, occluded, "正在渲染脱敏富文本排版…")
		case useRedJSONTree:
			c.renderWebPreviewBody(ctx, d, webModeJSON, true, redVer, occluded, "正在构建脱敏 JSON 结构树…")
		case useOfficePDF:
			c.renderOfficePDFBody(ctx, d, isExcelInteractive, occluded)
		case useOfficeSheet:
			c.renderWebPreviewBody(ctx, d, webModeSheet, false, "", occluded, "正在加载…")
		case useOfficeEmbed:
			c.renderNativeOfficeBody(ctx, d, occluded)
		case usePDFWebView:
			c.renderWebPreviewBody(ctx, d, webModePDF, false, "", occluded, "正在加载…")
		case useHTMLWebView:
			c.renderWebPreviewBody(ctx, d, webModeHTML, false, "", occluded, "正在加载…")
		case useTableWebView:
			c.renderWebPreviewBody(ctx, d, webModeSheet, false, "", occluded, "正在加载…")
		case useMediaWebView:
			c.renderWebPreviewBody(ctx, d, webModeMedia, false, "", occluded, "正在加载…")
		case useDiagramWebView:
			c.renderWebPreviewBody(ctx, d, diagramMode, false, "", occluded, "正在渲染矢量图表…")
		case use3DWebView:
			c.renderWebPreviewBody(ctx, d, webMode3D, false, "", occluded, "正在加载 3D 视口…")
		case useMDRichWebView:
			c.renderWebPreviewBody(ctx, d, webModeMarkdown, false, "", occluded, "正在渲染 Markdown 图表…")
		case useJSONTreeWebView:
			c.renderWebPreviewBody(ctx, d, webModeJSON, false, "", occluded, "正在构建 JSON 结构树…")
		case isHTMLDoc && !docRedacted && c.htmlShowSourceDocID == d.ID:
			c.renderHTMLSourceBody(ctx, d)
		default:
			c.renderTextOrImageBody(ctx, d, redResult, docRedacted)
		}

		// 4. Bottom Metadata & Privacy Footer Strip (36px)
		c.renderPreviewFooter(ctx, d, redResult.HitCount, stats.DictionaryCount)
	})
}

func (c *controller) renderOfficePDFBody(ctx *ui.Context, d wd.Document, isExcelInteractive bool, occluded bool) {
	// If installed Office COM + built-in reader are both available, render high-fidelity
	// cached PDF via Microsoft Office (full text selection + Excel cell selection + right-click redaction).
	if c.officeConv != nil && c.officeConv.Supported() && c.webHost != nil && c.webHost.Supported() && isOfficeCOMExt(d.FullPath) {
		cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)
		res := c.officeConv.EnsurePDF(d.FullPath, cacheKey, c.invalidate)

		if res.PDFPath != "" {
			ui.Box(ctx).Fill().Grow(1).MinHeight(0).Background(pal.canvas).Children(func() {
				st := c.webHost.Render(ctx, webModePDF, d.ID, res.PDFPath, cacheKey+"::offpdf", false, occluded)
				if st.Error != "" {
					c.renderWebErrorOverlay(ctx, d, "渲染结果加载失败："+st.Error, isExcelInteractive)
				} else if !st.Ready {
					ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
						ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.inkMuted)
						ui.Text(ctx, "正在加载…").FontSize(13).TextColor(pal.inkSecondary)
					})
				}
			})
			return
		}

		if res.Error != "" {
			ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
				ui.Icon(ctx, lucide.AlertCircle()).Size(28, 28).TextColor(pal.amber)
				ui.Text(ctx, res.Error).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).MaxWidth(520)
				ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Wrap().Justify(ui.Center).Children(func() {
					if isExcelInteractive {
						if obsidianButton(ctx.Key("offpdf-err-sheet"), "切到交互表格视图", true).Clicked() {
							c.officeViewMode[d.ID] = "sheet"
							c.invalidate()
						}
					}
					if obsidianButton(ctx.Key("offpdf-err-retry"), "重试渲染", false).Clicked() {
						c.officeConv.Retry(d.FullPath, cacheKey)
						c.invalidate()
					}
					if isNativeOfficeExt(d.FullPath) {
						if obsidianButton(ctx.Key("offpdf-err-embed"), "经典嵌入视图", false).Clicked() {
							c.officeViewMode[d.ID] = "embed"
							c.invalidate()
						}
					}
					if obsidianButton(ctx.Key("offpdf-err-open"), "用桌面 Office 打开", !isExcelInteractive).Clicked() {
						c.openDocumentPrimary(d)
					}
					if obsidianButton(ctx.Key("offpdf-err-text"), "查看纯文本提取", false).Clicked() {
						c.forceTextPreviewDocID = d.ID
						c.invalidate()
					}
				})
			})
			return
		}

		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.accent)
			ui.Text(ctx, "正在加载预览…").FontSize(13).TextColor(pal.inkSecondary)
			if isExcelInteractive {
				ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
					if obsidianButton(ctx.Key("offpdf-wait-sheet"), "交互表格", false).Clicked() {
						c.officeViewMode[d.ID] = "sheet"
						c.invalidate()
					}
				})
			}
		})
		return
	}

	// Fallback when Office COM is unavailable: Excel interactive sheet (if supported) or legacy previewer.
	if isExcelInteractive && c.webHost != nil && c.webHost.Supported() {
		c.renderWebPreviewBody(ctx, d, webModeSheet, false, "", occluded, "正在加载…")
		return
	}
	c.renderNativeOfficeBody(ctx, d, occluded)
}

func (c *controller) renderRedactedOfficePDFBody(ctx *ui.Context, d wd.Document, redVer string, isExcelInteractive bool, occluded bool) {
	redKey := fmt.Sprintf("red|%s|%d|%d|%s", d.FullPath, d.ModTime, d.Size, redVer)
	redPath, prepLoading, prepErr := c.ensureRedactedOfficeCopyAsync(d.ID, redKey)

	if prepErr != "" {
		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.AlertCircle()).Size(28, 28).TextColor(pal.amber)
			ui.Text(ctx, "生成脱敏排版副本失败："+prepErr).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).MaxWidth(520)
			ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Wrap().Justify(ui.Center).Children(func() {
				if obsidianButton(ctx.Key("redoff-retry-prep"), "重试生成", true).Clicked() {
					c.retryRedactedOfficeCopy(redKey)
					c.invalidate()
				}
				if isExcelInteractive {
					if obsidianButton(ctx.Key("redoff-err-sheet"), "切到交互脱敏表格", false).Clicked() {
						c.officeViewMode[d.ID] = ""
						c.invalidate()
					}
				}
				if obsidianButton(ctx.Key("redoff-err-text"), "切到 Agent 纯文本", false).Clicked() {
					c.setDocRedactedPlainText(d.ID, true)
					c.invalidate()
				}
			})
		})
		return
	}

	if prepLoading || redPath == "" {
		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.amber)
			ui.Text(ctx, "正在按全局脱敏词典无损生成脱敏副本…").FontSize(13).TextColor(pal.inkSecondary)
			ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
				if obsidianButton(ctx.Key("redoff-wait-txt"), "先看 Agent 纯文本", false).Clicked() {
					c.setDocRedactedPlainText(d.ID, true)
					c.invalidate()
				}
			})
		})
		return
	}

	if c.officeConv != nil && c.officeConv.Supported() && c.webHost != nil && c.webHost.Supported() && isOfficeCOMExt(redPath) {
		comKey := redKey + "::com"
		res := c.officeConv.EnsurePDF(redPath, comKey, c.invalidate)

		if res.PDFPath != "" {
			ui.Box(ctx).Fill().Grow(1).MinHeight(0).Background(pal.canvas).Children(func() {
				st := c.webHost.Render(ctx, webModePDF, d.ID, res.PDFPath, redKey+"::pdf", false, occluded)
				if st.Error != "" {
					c.renderWebErrorOverlay(ctx, d, "脱敏排版加载失败："+st.Error, isExcelInteractive)
				} else if !st.Ready {
					ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
						ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.amber)
						ui.Text(ctx, "正在加载脱敏排版…").FontSize(13).TextColor(pal.inkSecondary)
					})
				}
			})
			return
		}

		if res.Error != "" {
			ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
				ui.Icon(ctx, lucide.AlertCircle()).Size(28, 28).TextColor(pal.amber)
				ui.Text(ctx, "本机 Office 脱敏排版渲染失败："+res.Error).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).MaxWidth(520)
				ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Wrap().Justify(ui.Center).Children(func() {
					if obsidianButton(ctx.Key("redoff-retry-com"), "重试渲染", false).Clicked() {
						c.officeConv.Retry(redPath, comKey)
						c.invalidate()
					}
					if obsidianButton(ctx.Key("redoff-err-export"), "导出脱敏副本", true).Clicked() {
						c.exportRedactedDocumentDialog(d)
					}
					if isExcelInteractive {
						if obsidianButton(ctx.Key("redoff-com-sheet"), "切到交互脱敏表格", false).Clicked() {
							c.officeViewMode[d.ID] = ""
							c.invalidate()
						}
					}
					if obsidianButton(ctx.Key("redoff-com-txt"), "切到 Agent 纯文本", false).Clicked() {
						c.setDocRedactedPlainText(d.ID, true)
						c.invalidate()
					}
				})
			})
			return
		}

		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.amber)
			ui.Text(ctx, "正在调用本机 Office 渲染脱敏原版排版…").FontSize(13).TextColor(pal.inkSecondary)
			ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
				if isWordOrPPTXExt(d.FullPath) {
					if obsidianButton(ctx.Key("redoff-wait-instant"), "切回极速脱敏排版", false).Clicked() {
						c.officeViewMode[d.ID] = ""
						c.invalidate()
					}
				}
				if isExcelInteractive {
					if obsidianButton(ctx.Key("redoff-wait-sheet"), "切到交互脱敏表格", false).Clicked() {
						c.officeViewMode[d.ID] = ""
						c.invalidate()
					}
				}
				if obsidianButton(ctx.Key("redoff-wait-plain"), "先看 Agent 纯文本", false).Clicked() {
					c.setDocRedactedPlainText(d.ID, true)
					c.invalidate()
				}
			})
		})
		return
	}

	if isExcelInteractive && c.webHost != nil && c.webHost.Supported() {
		c.renderWebPreviewBody(ctx, d, webModeSheet, true, redVer, occluded, "正在构建脱敏交互表格…")
		return
	}
	ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
		ui.Icon(ctx, lucide.Shield()).Size(28, 28).TextColor(pal.amber)
		ui.Text(ctx, "脱敏副本已就绪，但当前环境未检测到本机 Office 渲染组件").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
		ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
			if obsidianButton(ctx.Key("redoff-nocom-export"), "导出脱敏副本", true).Clicked() {
				c.exportRedactedDocumentDialog(d)
			}
			if obsidianButton(ctx.Key("redoff-nocom-txt"), "查看 Agent 纯文本", false).Clicked() {
				c.setDocRedactedPlainText(d.ID, true)
				c.invalidate()
			}
		})
	})
}

func (c *controller) renderNativeOfficeBody(ctx *ui.Context, d wd.Document, occluded bool) {
	if c.officeHost == nil || !c.officeHost.Supported() {
		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(12).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.FileSpreadsheet()).Size(34, 34).TextColor(pal.inkMuted)
			ui.Text(ctx, "使用本机已安装的 Office 程序直接渲染预览").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
			ui.Text(ctx, d.Name).FontSize(13).TextColor(pal.inkSecondary)
			ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
				if obsidianButton(ctx.Key("off-open-ext"), "用桌面 Office 打开", true).Clicked() {
					c.openDocumentPrimary(d)
				}
				if obsidianButton(ctx.Key("off-view-text"), "查看纯文本提取", false).Clicked() {
					c.forceTextPreviewDocID = d.ID
					c.invalidate()
				}
			})
		})
		return
	}

	c.officeHost.SetOverlayOccluded(occluded)
	cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)

	ui.Box(ctx).Fill().Grow(1).MinHeight(0).Background(pal.canvas).Children(func() {
		st := c.officeHost.Render(ctx, officePreviewRequest{
			FilePath: d.FullPath,
			CacheKey: cacheKey,
		})
		if st.Error != "" {
			ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(32, 24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
				ui.Icon(ctx, lucide.AlertCircle()).Size(28, 28).TextColor(pal.amber)
				ui.Text(ctx, st.Error).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
				ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
					if obsidianButton(ctx.Key("off-retry"), "重试本机预览", false).Clicked() {
						c.officeHost.Reload()
					}
					if obsidianButton(ctx.Key("off-err-open"), "用桌面 Office 打开", true).Clicked() {
						c.openDocumentPrimary(d)
					}
					if obsidianButton(ctx.Key("off-err-text"), "查看纯文本提取", false).Clicked() {
						c.forceTextPreviewDocID = d.ID
						c.invalidate()
					}
				})
			})
		} else if st.Loading || !st.Ready {
			ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
				ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.inkMuted)
				ui.Text(ctx, "正在加载预览…").FontSize(13).TextColor(pal.inkSecondary)
			})
		}
	})
}

func (c *controller) renderWebPreviewBody(ctx *ui.Context, d wd.Document, mode webPreviewMode, redacted bool, redVer string, occluded bool, loadingMsg string) {
	if c.webHost == nil || !c.webHost.Supported() {
		title := "内置阅读器可直接浏览当前文档"
		openLbl := "用默认程序打开"
		switch mode {
		case webModePDF:
			title = "内置 PDF 阅读器可直接浏览当前 PDF 文档"
			openLbl = "用默认程序打开 PDF"
		case webModeHTML:
			title = "内置网页渲染视图可直接浏览当前网页 / SVG 文档"
			openLbl = "用浏览器打开"
		case webModeSheet:
			title = "交互表格视图支持筛选、划词与右键脱敏"
			openLbl = "用 Excel 打开"
		case webModeMedia:
			title = "内置媒体播放器可直接播放当前音视频文件"
			openLbl = "用播放器打开"
		case webModeDrawio:
			title = "Draw.io 矢量架构图交互预览与编辑器"
			openLbl = "用默认程序打开"
		case webModeMermaid:
			title = "Mermaid 离线矢量图表缩放预览器"
			openLbl = "用记事本打开"
		case webModeExcalidraw:
			title = "Excalidraw 手绘白板矢量预览器"
			openLbl = "用默认程序打开"
		case webModeXMind:
			title = "XMind 思维导图交互画布"
			openLbl = "用 XMind 打开"
		case webMode3D:
			title = "3D WebGL 实时交互模型预览（STL / OBJ / GLTF / GLB）"
			openLbl = "用默认 3D 程序打开"
		case webModeMarkdown:
			title = "Markdown 图表渲染视图"
			openLbl = "用记事本打开"
		case webModeJSON:
			title = "JSON 交互式结构树视图"
			openLbl = "用记事本打开"
		case webModeOfficeRich:
			title = "极速脱敏排版预览（离线还原标题、表格与插图）"
			openLbl = "用 Office 打开"
		}
		ui.Column(ctx).Fill().Grow(1).MinHeight(0).Padding(36, 28).Gap(12).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
			ui.Icon(ctx, lucide.FileText()).Size(34, 34).TextColor(pal.inkMuted)
			ui.Text(ctx, title).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
			ui.Text(ctx, d.Name).FontSize(13).TextColor(pal.inkSecondary)
			ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
				if obsidianButton(ctx.Key("web-open-ext"), openLbl, true).Clicked() {
					c.openDocumentPrimary(d)
				}
				if mode == webModeHTML {
					if obsidianButton(ctx.Key("web-view-src"), "查看源码", false).Clicked() {
						c.htmlShowSourceDocID = d.ID
						c.invalidate()
					}
				} else if mode != webModeMedia {
					if obsidianButton(ctx.Key("web-view-text"), "查看纯文本提取", false).Clicked() {
						c.forceTextPreviewDocID = d.ID
						c.invalidate()
					}
				}
			})
		})
		return
	}

	cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)
	if redacted {
		cacheKey += "|red=" + redVer
	}
	ui.Box(ctx).Fill().Grow(1).MinHeight(0).Background(pal.canvas).Children(func() {
		st := c.webHost.Render(ctx, mode, d.ID, d.FullPath, cacheKey, redacted, occluded)
		if st.Error != "" {
			c.renderWebErrorOverlay(ctx, d, "内置渲染视图加载失败："+st.Error, false)
		} else if !st.Ready {
			ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
				ui.Icon(ctx, lucide.Loader()).Size(22, 22).TextColor(pal.inkMuted)
				ui.Text(ctx, loadingMsg).FontSize(13).TextColor(pal.inkSecondary)
			})
		}
	})
}

func (c *controller) renderWebErrorOverlay(ctx *ui.Context, d wd.Document, errText string, offerSheet bool) {
	ui.Column(ctx).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(32, 24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Background(pal.canvas).Children(func() {
		ui.Icon(ctx, lucide.AlertCircle()).Size(28, 28).TextColor(pal.amber)
		ui.Text(ctx, errText).FontSize(13).TextColor(pal.inkPrimary).MaxWidth(520)
		ui.Row(ctx).Gap(8).Children(func() {
			if offerSheet {
				if obsidianButton(ctx.Key("web-err-sheet"), "切到交互表格视图", true).Clicked() {
					c.officeViewMode[d.ID] = "sheet"
					c.invalidate()
				}
			}
			if obsidianButton(ctx.Key("web-err-open"), "用默认程序打开", !offerSheet).Clicked() {
				c.openDocumentPrimary(d)
			}
			if obsidianButton(ctx.Key("web-err-text"), "查看纯文本提取", false).Clicked() {
				c.forceTextPreviewDocID = d.ID
				c.invalidate()
			}
		})
	})
}

func (c *controller) renderHTMLSourceBody(ctx *ui.Context, d wd.Document) {
	if c.htmlSourceCachePath != d.FullPath {
		c.htmlSourceCachePath = d.FullPath
		c.htmlSourceCacheText = ""
		if f, err := os.Open(d.FullPath); err == nil {
			raw, _ := io.ReadAll(io.LimitReader(f, 512<<10))
			_ = f.Close()
			c.htmlSourceCacheText = string(raw)
		}
	}
	src := c.htmlSourceCacheText
	if strings.TrimSpace(src) == "" {
		src = d.ExtractedText
	}
	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
		srcCol := ui.Column(ctx.Key("html-src-selectable-"+d.ID)).
			Padding(18, 24).Gap(6).AlignSelf(ui.Stretch).Selectable()
		srcCol.Children(func() {
			ui.Column(ctx).
				Padding(14, 16).Radius(6).Background(pal.chrome).Border(1, pal.border).
				AlignSelf(ui.Stretch).
				Children(func() {
					lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
					limit := min(len(lines), 800)
					ui.Text(ctx, strings.Join(lines[:limit], "\n")).
						Font(mygoui.MonoFont).FontSize(12).LineHeight(1.55).TextColor(pal.inkPrimary)
					if len(lines) > limit {
						ui.Text(ctx, fmt.Sprintf("… 源码较长，已展示前 %d 行，可点击右上角用外部程序查看完整文件", limit)).
							FontSize(12).TextColor(pal.inkMuted).Padding(8, 0, 0, 0)
					}
				})
		})
		c.activeNativeSelection = joinSelectedText(srcCol.SelectedTexts())
		c.attachSelectableSensitiveMenu(srcCol)
	})
}

func (c *controller) renderTextOrImageBody(ctx *ui.Context, d wd.Document, redResult wd.RedactResult, redacted bool) {
	ui.Row(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
		ui.Scroll(ctx).Fill().Grow(1).MinWidth(0).Children(func() {
			if d.CloudOnly {
				ui.Column(ctx).Padding(22, 28).Gap(12).AlignSelf(ui.Stretch).Children(func() {
					c.renderCloudOnlyPlaceholder(ctx, d)
				})
				return
			}
			if d.Kind == wd.KindImage {
				ui.Column(ctx).Padding(22, 28).Gap(12).AlignSelf(ui.Stretch).Children(func() {
					c.renderImagePreview(ctx, d, redResult, redacted)
				})
				return
			}
			body := d.ExtractedText
			if redacted {
				body = redResult.RedactedText
			}
			contentCol := ui.Column(ctx.Key("preview-selectable-"+d.ID)).
				Padding(22, 28).Gap(12).AlignSelf(ui.Stretch).Selectable()
			contentCol.Children(func() {
				if strings.TrimSpace(body) == "" {
					ui.Text(ctx, firstNonEmptyStr(d.Excerpt, "该文档暂无可提取文本，点击右上角按钮用系统程序打开。")).
						FontSize(13).TextColor(pal.inkMuted)
					return
				}
				c.renderEditorialBlocks(ctx, body, redacted)
			})
			c.activeNativeSelection = joinSelectedText(contentCol.SelectedTexts())
			c.attachSelectableSensitiveMenu(contentCol)
		})

		// Right Mini Outline (when document has headings)
		if c.showOutline && len(d.Outline) > 0 && !d.CloudOnly {
			ui.Column(ctx).
				Width(180).FillHeight().Padding(16, 12).Gap(6).
				Background(pal.listBg).
				BorderWidth(0, 0, 0, 1).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Text(ctx, "目录大纲").FontSize(11).FontWeight(600).TextColor(pal.inkMuted).Padding(0, 6, 2, 6)
					ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
						ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
							for i, item := range d.Outline {
								indent := float32(6 + min(max(item.Level-1, 0), 3)*10)
								row := ui.Row(ctx.Key(fmt.Sprintf("out-%d", i))).
									Padding(3, 6, 3, indent).Radius(4).AlignSelf(ui.Stretch)
								if i == 0 {
									row.Background(pal.selected).BorderWidth(0, 0, 0, 2).BorderColor(pal.accent)
								}
								row.Children(func() {
									fg := pal.inkSecondary
									fw := 400
									if i == 0 {
										fg = pal.accentText
										fw = 600
									}
									ui.Text(ctx, item.Title).FontSize(12).FontWeight(fw).TextColor(fg).SingleLine().Ellipsis("…")
								})
							}
						})
					})
				})
		}
	})
}

func (c *controller) renderCloudOnlyPlaceholder(ctx *ui.Context, d wd.Document) {
	syncing := c.hydratingDocID == d.ID
	ui.Column(ctx).Padding(36, 24).Gap(10).Radius(8).Background(pal.chrome).Border(1, pal.border).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		ui.Icon(ctx, lucide.Cloud()).Size(32, 32).TextColor(pal.accent)
		ui.Text(ctx, "该文件目前仅保存在 OneDrive 云端").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
		ui.Text(ctx, "Fancun 已跳过自动读取内容，避免误触发大文件下载占用本地空间。").FontSize(13).TextColor(pal.inkSecondary)
		ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
			lbl := "同步到本地"
			if syncing {
				lbl = "正在同步到本地…"
			}
			if obsidianButton(ctx.Key("hydrate-cloud-doc"), lbl, true).Clicked() && !syncing {
				c.triggerHydrateCloud(d.ID)
			}
			if obsidianButton(ctx.Key("open-cloud-doc-ext"), "用系统应用打开", false).Clicked() {
				c.openDocumentPrimary(d)
			}
		})
	})
}

func (c *controller) triggerHydrateCloud(docID string) {
	if c.deps.Service == nil || c.hydratingDocID != "" {
		return
	}
	c.hydratingDocID = docID
	c.invalidate()
	go func() {
		doc, err := c.deps.Service.HydrateCloudDocument(docID)
		c.hydratingDocID = ""
		if err != nil {
			c.showToast("同步失败：" + err.Error())
		} else {
			c.selectedDocID = doc.ID
			c.showToast("已同步到本地：" + doc.Name)
		}
		c.invalidate()
	}()
}

func (c *controller) renderImagePreview(ctx *ui.Context, d wd.Document, redResult wd.RedactResult, redacted bool) {
	if c.imageCachePath != d.FullPath {
		c.imageCachePath = d.FullPath
		c.imageCacheBmp = nil
		if raw, err := os.ReadFile(d.FullPath); err == nil && len(raw) > 0 {
			c.imageCacheBmp = mygoui.DecodeImageBytes(raw)
		}
	}
	if c.imageCacheBmp != nil {
		ui.Row(ctx).Padding(12).Radius(8).Background(pal.chrome).Border(1, pal.border).Justify(ui.Center).AlignSelf(ui.Stretch).Children(func() {
			ui.Image(ctx, c.imageCacheBmp).MaxWidth(640).MaxHeight(340).Fit(ui.Contain).Radius(4)
		})
	}
	ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(ctx, "图片文字索引（供全文检索与脱敏 MCP 读取）").FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
		lbl := "执行 OCR 识别"
		if c.ocrBusyDocID == d.ID {
			lbl = "OCR 识别中…"
		} else if d.OCRIndexed {
			lbl = "重新 OCR 识别"
		}
		if obsidianButton(ctx.Key("img-run-ocr"), lbl, !d.OCRIndexed).Clicked() && c.ocrBusyDocID == "" {
			c.triggerDocOCR(d.ID)
		}
	})
	txt := d.ExtractedText
	if redacted {
		txt = redResult.RedactedText
	}
	if strings.TrimSpace(txt) != "" {
		ocrCol := ui.Column(ctx.Key("ocr-selectable-"+d.ID)).
			Padding(12, 14).Radius(6).Background(pal.chrome).Border(1, pal.border).
			AlignSelf(ui.Stretch).Gap(6).Selectable()
		ocrCol.Children(func() {
			c.renderEditorialBlocks(ctx, txt, redacted)
		})
		c.activeNativeSelection = joinSelectedText(ocrCol.SelectedTexts())
		c.attachSelectableSensitiveMenu(ocrCol)
	} else {
		ui.Text(ctx, "尚未建立 OCR 文字索引；出于隐私脱敏原则，MCP 默认仅返回脱敏后的 OCR 文本而不下发原图。").
			FontSize(12).TextColor(pal.inkMuted)
	}
}

func (c *controller) triggerDocOCR(docID string) {
	if c.deps.Service == nil {
		return
	}
	c.ocrBusyDocID = docID
	c.invalidate()
	go func() {
		_, err := c.deps.Service.RunDocumentOCR(docID)
		c.ocrBusyDocID = ""
		if err != nil {
			c.showToast("OCR 失败：" + err.Error())
		} else {
			c.showToast("图片 OCR 索引已完成")
		}
	}()
}

// renderEditorialBlocks renders headings, fenced code blocks, blockquotes,
// bullet items, Markdown pipe tables, and paragraphs, with interactive clickable
// token chips & inspection card in Redacted View.
func (c *controller) renderEditorialBlocks(ctx *ui.Context, body string, redacted bool) {
	lines := strings.Split(body, "\n")
	maxLines := min(len(lines), 400)
	i := 0
	for i < maxLines {
		rawLine := lines[i]
		line := strings.TrimSpace(rawLine)
		if line == "" {
			i++
			continue
		}

		// Fenced code block (``` ... ```)
		if strings.HasPrefix(line, "```") {
			i++
			var codeLines []string
			for i < maxLines {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			if len(codeLines) > 0 {
				ui.Column(ctx).
					Padding(10, 14).Radius(6).
					Background(pal.chrome).Border(1, pal.border).
					AlignSelf(ui.Stretch).Margin(2, 0).
					Children(func() {
						ui.Text(ctx, strings.Join(codeLines, "\n")).
							Font(mygoui.MonoFont).FontSize(12).LineHeight(1.55).TextColor(pal.inkPrimary)
					})
			}
			continue
		}

		// Blockquote (> ...)
		if strings.HasPrefix(line, "> ") {
			quote := strings.TrimSpace(strings.TrimPrefix(line, "> "))
			ui.Row(ctx).
				Padding(6, 12).Margin(2, 0).
				BorderWidth(0, 0, 0, 3).BorderColor(pal.accent).
				Background(pal.listBg).Radius(4).AlignSelf(ui.Stretch).
				Children(func() {
					if redacted && strings.Contains(quote, "⟪") {
						c.renderRedactedLineWithTokens(ctx, fmt.Sprintf("q-%d", i), quote)
					} else {
						ui.Text(ctx, quote).FontSize(13).LineHeight(1.6).TextColor(pal.inkSecondary)
					}
				})
			i++
			continue
		}

		// Heading
		if strings.HasPrefix(line, "#") {
			lvl := 0
			for lvl < len(line) && lvl < 3 && line[lvl] == '#' {
				lvl++
			}
			if lvl > 0 && lvl < len(line) && line[lvl] == ' ' {
				heading := strings.TrimSpace(line[lvl+1:])
				fs := float32(16)
				if lvl == 1 {
					fs = 19
				} else if lvl == 3 {
					fs = 15
				}
				ui.Text(ctx, heading).FontSize(fs).FontWeight(600).TextColor(pal.inkPrimary).Padding(6, 0, 2, 0)
				i++
				continue
			}
		}

		// Bullet list item (- ... or * ...)
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			indentSpaces := len(rawLine) - len(strings.TrimLeft(rawLine, " \t"))
			padLeft := float32(4 + min(indentSpaces/2, 4)*14)
			itemText := strings.TrimSpace(line[2:])
			ui.Row(ctx).Gap(7).Padding(1, 0, 1, padLeft).AlignItems(ui.Start).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "•").FontSize(14).LineHeight(1.6).TextColor(pal.accent).Shrink(0)
				ui.Column(ctx).Grow(1).MinWidth(0).Children(func() {
					if redacted && strings.Contains(itemText, "⟪") {
						c.renderRedactedLineWithTokens(ctx, fmt.Sprintf("li-%d", i), itemText)
					} else {
						ui.Text(ctx, itemText).FontSize(14).LineHeight(1.65).TextColor(pal.inkPrimary)
					}
				})
			})
			i++
			continue
		}

		// Markdown pipe table
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			var tableRows [][]string
			for i < maxLines {
				tl := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(tl, "|") {
					break
				}
				i++
				cells := splitPipeRow(tl)
				if isSeparatorRow(cells) {
					continue
				}
				tableRows = append(tableRows, cells)
			}
			if len(tableRows) > 0 {
				c.renderEditorialTable(ctx, tableRows, redacted)
			}
			continue
		}

		// Regular paragraph (render inline token chips when redacted)
		if redacted && strings.Contains(line, "⟪") {
			c.renderRedactedLineWithTokens(ctx, fmt.Sprintf("p-%d", i), line)
		} else {
			ui.Text(ctx, line).FontSize(14).LineHeight(1.65).TextColor(pal.inkPrimary)
		}
		i++
	}
	if len(lines) > maxLines {
		ui.Text(ctx, fmt.Sprintf("… 已展示前 %d 行，点击右上角按钮查看完整文档", maxLines)).FontSize(12).TextColor(pal.inkMuted)
	}
}

func (c *controller) renderEditorialTable(ctx *ui.Context, rows [][]string, redacted bool) {
	ui.Column(ctx).
		Radius(6).Border(1, pal.border).AlignSelf(ui.Stretch).Margin(4, 0).
		Children(func() {
			for rIdx, row := range rows {
				if rIdx >= 40 {
					break
				}
				bg := pal.canvas
				if rIdx == 0 {
					bg = pal.chrome
				}
				ui.Row(ctx).
					Padding(8, 12).Gap(12).AlignItems(ui.Center).
					Background(bg).
					BorderWidth(0, 0, 1, 0).BorderColor(pal.border).
					AlignSelf(ui.Stretch).
					Children(func() {
						for cIdx, cell := range row {
							if redacted && strings.Contains(cell, "⟪") {
								ui.Column(ctx).Grow(1).MinWidth(0).Children(func() {
									c.renderRedactedLineWithTokens(ctx, fmt.Sprintf("t-%d-%d", rIdx, cIdx), cell)
								})
							} else {
								fw := 400
								fg := pal.inkPrimary
								if rIdx == 0 {
									fw = 600
									fg = pal.inkSecondary
								}
								ui.Text(ctx, cell).FontSize(13).FontWeight(fw).TextColor(fg).Grow(1).MinWidth(0)
							}
						}
					})
			}
		})
}

func (c *controller) renderRedactedLineWithTokens(ctx *ui.Context, keyPrefix string, line string) {
	segs := splitTokenSegments(line)
	matchedInspected := ""
	ui.Row(ctx).Gap(4).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		for idx, seg := range segs {
			if !seg.isToken {
				if seg.text != "" {
					ui.Text(ctx, seg.text).FontSize(14).LineHeight(1.65).TextColor(pal.inkPrimary)
				}
				continue
			}
			entry, ok := c.deps.Service.LookupToken(seg.text)
			isSecret := (ok && (!entry.Rehydratable || entry.Category == wd.CatSecret)) || strings.HasPrefix(seg.text, "⟪SECRET_")
			_, _, dotColor := categoryBadgeStyle(entry.Category)

			pill := ui.Row(ctx.Key(fmt.Sprintf("%s-tok-%d", keyPrefix, idx))).
				Height(22).Padding(0, 7).Gap(5).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if isSecret {
				pill.Background(pal.crimsonBg).Border(1, pal.crimsonBorder)
			} else if c.inspectedToken == seg.text {
				pill.Background(pal.accentBg).Border(1, pal.accent)
			} else {
				pill.Background(pal.subtle).Border(1, pal.borderStrong)
			}
			pill.Children(func() {
				if isSecret {
					ui.Icon(ctx, lucide.Lock()).Size(10, 10).TextColor(pal.crimson)
					ui.Text(ctx, seg.text).Font(mygoui.MonoFont).FontSize(12).FontWeight(500).TextColor(pal.crimson).SingleLine()
					ui.Text(ctx, "不可还原").FontSize(10).TextColor(pal.crimson).SingleLine()
				} else {
					ui.Box(ctx).Size(5, 5).Radius(3).Background(dotColor)
					ui.Text(ctx, seg.text).Font(mygoui.MonoFont).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
				}
			})
			if pill.Clicked() && c.hoverRevealOrig {
				if c.inspectedToken == seg.text {
					c.inspectedToken = ""
				} else {
					c.inspectedToken = seg.text
				}
				c.invalidate()
			}
			if c.inspectedToken == seg.text && c.hoverRevealOrig {
				matchedInspected = seg.text
			}
		}
	})

	// Inline floating token inspection card
	if matchedInspected != "" {
		if entry, ok := c.deps.Service.LookupToken(matchedInspected); ok {
			ui.Column(ctx).
				Margin(4, 0, 6, 0).
				Padding(10, 14).
				Gap(5).
				MaxWidth(360).
				Radius(7).
				Background(pal.canvas).
				Border(1, pal.borderStrong).
				Shadow(0, 4, 14, 0, ui.RGBA(15, 23, 42, 0.08)).
				Children(func() {
					ui.Row(ctx).Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Padding(0, 0, 6, 0).Children(func() {
						ui.Text(ctx, entry.Token).Font(mygoui.MonoFont).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
						ui.Text(ctx, "· 全局词典 · "+wd.CategoryDisplayName(entry.Category)).FontSize(12).TextColor(pal.inkMuted).SingleLine()
					})
					ui.Text(ctx, "真实明文："+entry.Plaintext).FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
					strat := "整文件覆盖自动还原"
					if !entry.Rehydratable || entry.Category == wd.CatSecret {
						strat = "高危密钥 · 仅脱敏禁止还原"
					}
					ui.Text(ctx, "覆盖策略："+strat).FontSize(12).TextColor(pal.inkSecondary)
					ui.Row(ctx).Justify(ui.End).Margin(2, 0, 0, 0).Children(func() {
						editLink := ui.Row(ctx.Key("tok-edit-"+entry.ID)).Padding(2, 6).Radius(4).Cursor(ui.CursorPointer)
						if editLink.Hovered() {
							editLink.Background(pal.accentBg)
						}
						editLink.Children(func() {
							ui.Text(ctx, "编辑词条 →").FontSize(12).FontWeight(500).TextColor(pal.accentText).SingleLine()
						})
						if editLink.Clicked() {
							c.dictSearch = entry.Plaintext
							c.openSettings(settingsTabDict)
						}
					})
				})
		}
	}
}

func (c *controller) renderPreviewFooter(ctx *ui.Context, d wd.Document, hitCount int, dictCount int) {
	ui.Row(ctx).
		Height(36).
		Padding(0, 16).
		Gap(8).
		AlignItems(ui.Center).
		Background(pal.chrome).
		BorderWidth(1, 0, 0, 0).
		BorderColor(pal.border).
		Shrink(0).
		Children(func() {
			for _, tag := range d.Tags {
				tag := tag
				el := ui.Row(ctx.Key("ftag-"+tag)).Height(22).Padding(0, 7).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				el.Children(func() {
					ui.Text(ctx, "#"+tag).FontSize(11).TextColor(pal.inkSecondary).SingleLine()
				})
				if el.Clicked() {
					c.activeTag = tag
					c.invalidate()
				}
			}

			if c.tagInputOpen {
				inp := field.Input(ctx.Key("tag-draft-inp"), &c.tagDraft, field.InputProps{
					Size:        theme.Small,
					Placeholder: "输入标签后回车",
				}).Width(116)
				if inp.Submitted() && strings.TrimSpace(c.tagDraft) != "" {
					next := append(append([]string(nil), d.Tags...), strings.TrimSpace(c.tagDraft))
					_, _ = c.deps.Service.UpdateMetadata(d.ID, next, nil)
					c.tagDraft = ""
					c.tagInputOpen = false
					c.invalidate()
				}
			} else {
				addTag := ui.Row(ctx.Key("add-tag-btn")).Height(22).Padding(0, 7).Radius(4).Border(1, pal.border).Background(pal.canvas).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if addTag.Hovered() {
					addTag.Background(pal.subtle)
				}
				addTag.Children(func() {
					ui.Text(ctx, "+ 添加标签").FontSize(11).TextColor(pal.inkSecondary).SingleLine()
				})
				if addTag.Clicked() {
					c.tagInputOpen = true
					c.invalidate()
				}
			}

			ui.Box(ctx).Width(1).Height(14).Background(pal.border)

			if c.noteEditOpen {
				inp := field.Input(ctx.Key("note-draft-inp"), &c.noteDraft, field.InputProps{
					Size:        theme.Small,
					Placeholder: "输入文档备注后回车保存",
				}).Width(200)
				if inp.Submitted() {
					v := c.noteDraft
					_, _ = c.deps.Service.UpdateMetadata(d.ID, nil, &v)
					c.noteEditOpen = false
					c.showToast("已保存备注")
				}
			} else {
				noteLbl := "备注：点击添加"
				if d.Note != "" {
					noteLbl = "备注：" + d.Note
				}
				noteBtn := ui.Row(ctx.Key("note-edit-btn")).Padding(2, 6).Radius(4).Cursor(ui.CursorPointer).Grow(1).MinWidth(0)
				if noteBtn.Hovered() {
					noteBtn.Background(pal.hover)
				}
				noteBtn.Children(func() {
					ui.Text(ctx, noteLbl).FontSize(12).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
				})
				if noteBtn.Clicked() {
					c.noteDraft = d.Note
					c.noteEditOpen = true
					c.invalidate()
				}
			}

			statusText := fmt.Sprintf("全局词典 %d 条 · 命中 %d 处 · MCP 读取 %d 次", dictCount, hitCount, d.MCPReadCount)
			ui.Text(ctx, statusText).FontSize(11).TextColor(pal.inkMuted).SingleLine().Shrink(0)
		})
}

type tokenSegment struct {
	text    string
	isToken bool
}

func splitTokenSegments(s string) []tokenSegment {
	var out []tokenSegment
	for len(s) > 0 {
		start := strings.Index(s, "⟪")
		if start < 0 {
			out = append(out, tokenSegment{text: s})
			break
		}
		if start > 0 {
			out = append(out, tokenSegment{text: s[:start]})
		}
		end := strings.Index(s[start:], "⟫")
		if end < 0 {
			out = append(out, tokenSegment{text: s[start:]})
			break
		}
		tokEnd := start + end + len("⟫")
		out = append(out, tokenSegment{text: s[start:tokEnd], isToken: true})
		s = s[tokEnd:]
	}
	return out
}

func splitPipeRow(line string) []string {
	trimmed := strings.Trim(strings.TrimSpace(line), "|")
	parts := strings.Split(trimmed, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func isSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		cleaned := strings.Trim(strings.TrimSpace(c), ":-")
		if cleaned != "" {
			return false
		}
	}
	return true
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
