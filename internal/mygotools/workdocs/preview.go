package workdocsui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/syntax"
	"github.com/egoist/mygo/ui/video"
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

func isRedactedOfficeExt(filePath string) bool {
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
	return docID != "" && c.redactedViewDocs.PeekHas(docID)
}

func (c *controller) setDocRedactedView(docID string, on bool) {
	if docID == "" {
		return
	}
	c.redactedViewDocs.Set(docID, on)
}

func (c *controller) isDocRedactedPlainText(docID string) bool {
	return docID != "" && c.redactedPlainTextDocs.PeekHas(docID)
}

func (c *controller) setDocRedactedPlainText(docID string, on bool) {
	if docID == "" {
		return
	}
	c.redactedPlainTextDocs.Set(docID, on)
}

func (c *controller) getOfficeViewMode(docID string) string {
	_ = c.officeViewModeRev.Get()
	return c.officeViewMode[docID]
}

func (c *controller) setOfficeViewMode(docID, mode string) {
	if c.officeViewMode == nil {
		c.officeViewMode = make(map[string]string)
	}
	if mode == "" {
		delete(c.officeViewMode, docID)
	} else {
		c.officeViewMode[docID] = mode
	}
	c.officeViewModeRev.Set(c.officeViewModeRev.Peek() + 1)
}

func (c *controller) getRichViewMode(docID string) string {
	_ = c.richViewModeRev.Get()
	return c.richViewMode[docID]
}

func (c *controller) setRichViewMode(docID, mode string) {
	if c.richViewMode == nil {
		c.richViewMode = make(map[string]string)
	}
	if mode == "" {
		delete(c.richViewMode, docID)
	} else {
		c.richViewMode[docID] = mode
	}
	c.richViewModeRev.Set(c.richViewModeRev.Peek() + 1)
}

type previewRenderKind string

const (
	prEmpty             previewRenderKind = "empty"
	prCloudOnly         previewRenderKind = "cloud"
	prImage             previewRenderKind = "image"
	prNativeMarkdown    previewRenderKind = "native_md"
	prNativeCodeEditor  previewRenderKind = "native_code"
	prNativeMedia       previewRenderKind = "native_media"
	prRedactedEditorial previewRenderKind = "redacted_text"
	prOfficePDF         previewRenderKind = "office_pdf"
	prRedOfficePDF      previewRenderKind = "red_office_pdf"
	prOfficeEmbed       previewRenderKind = "office_embed"
	prWeb               previewRenderKind = "web"
)

type previewPlan struct {
	kind                 previewRenderKind
	doc                  wd.Document
	webMode              webPreviewMode
	webRedacted          bool
	webLoadingMsg        string
	redVer               string
	modeBadge            string
	badgeRedacted        bool
	docRedacted          bool
	docRedactedPlain     bool
	isOfficeDoc          bool
	isExcelInteractive   bool
	isWordOrPPTX         bool
	isRedactedOffice     bool
	isPDFDoc             bool
	isHTMLDoc            bool
	isSVGDoc             bool
	isTableDoc           bool
	isMediaDoc           bool
	diagramMode          webPreviewMode
	is3DDoc              bool
	isMarkdownDoc        bool
	isMDMermaid          bool
	isJSONDoc            bool
	officeMode           string
	richMode             string
	forceText            bool
	htmlShowSource       bool
	supportsRichRedacted bool
	usingRichRedacted    bool
	useRedOfficePDF      bool
	useOfficeSheet       bool
	useHTMLWebView       bool
	useDiagramWebView    bool
	useMDRichWebView     bool
	useJSONTreeWebView   bool
}

func (c *controller) computePreviewPlan(sel docSelectionState) previewPlan {
	if !sel.ok {
		return previewPlan{kind: prEmpty}
	}
	d := sel.doc
	p := previewPlan{doc: d}
	p.isOfficeDoc = !d.CloudOnly && (d.Kind == wd.KindWord || d.Kind == wd.KindExcel || d.Kind == wd.KindPPT) && (isOfficeCOMExt(d.FullPath) || isNativeOfficeExt(d.FullPath))
	p.isExcelInteractive = !d.CloudOnly && d.Kind == wd.KindExcel && isInteractiveSheetExt(d.FullPath)
	p.isWordOrPPTX = !d.CloudOnly && isWordOrPPTXExt(d.FullPath)
	p.isRedactedOffice = !d.CloudOnly && isRedactedOfficeExt(d.FullPath)
	p.isPDFDoc = !d.CloudOnly && d.Kind == wd.KindPDF
	p.isHTMLDoc = !d.CloudOnly && d.Kind == wd.KindHTML
	p.isSVGDoc = p.isHTMLDoc && strings.EqualFold(filepath.Ext(d.FullPath), ".svg")
	p.isTableDoc = !d.CloudOnly && d.Kind == wd.KindTable
	p.isMediaDoc = !d.CloudOnly && d.Kind == wd.KindMedia
	if !d.CloudOnly && d.Kind == wd.KindDiagram {
		p.diagramMode = diagramWebModeForDoc(d)
	}
	p.is3DDoc = !d.CloudOnly && d.Kind == wd.Kind3D
	p.isMarkdownDoc = !d.CloudOnly && d.Kind == wd.KindMarkdown
	p.isMDMermaid = p.isMarkdownDoc && markdownHasMermaid(d.ExtractedText)
	p.isJSONDoc = !d.CloudOnly && d.Kind == wd.KindText && (d.Ext == ".json" || d.Ext == ".jsonc")

	officeMode := c.getOfficeViewMode(d.ID)
	if officeMode == "sheet" && !p.isExcelInteractive {
		officeMode = ""
	}
	if officeMode == "redpdf" && !p.isExcelInteractive && !p.isWordOrPPTX {
		officeMode = ""
	}
	if officeMode == "embed" && !isNativeOfficeExt(d.FullPath) {
		officeMode = ""
	}
	p.officeMode = officeMode
	p.richMode = c.getRichViewMode(d.ID)

	p.docRedacted = c.redactedViewDocs.Has(d.ID)
	p.docRedactedPlain = c.redactedPlainTextDocs.Has(d.ID)
	p.forceText = c.forceTextPreviewDocID.Get() == d.ID
	p.htmlShowSource = c.htmlShowSourceDocID.Get() == d.ID

	if p.docRedacted && c.deps.Service != nil {
		_ = c.svcRev.Get()
		p.redVer = c.deps.Service.RedactionVersion()
	}

	useOfficePDF := p.isOfficeDoc && !p.docRedacted && !p.forceText && (officeMode == "" || officeMode == "redpdf")
	p.useOfficeSheet = p.isOfficeDoc && !p.docRedacted && !p.forceText && officeMode == "sheet"
	useOfficeEmbed := p.isOfficeDoc && !p.docRedacted && !p.forceText && officeMode == "embed"
	usePDFWebView := p.isPDFDoc && !p.docRedacted && !p.forceText
	p.useHTMLWebView = p.isHTMLDoc && !p.docRedacted && !p.htmlShowSource
	useTableWebView := p.isTableDoc && !p.docRedacted && !p.forceText
	useMediaPreview := p.isMediaDoc && !p.docRedacted
	p.useDiagramWebView = p.diagramMode != "" && !p.docRedacted && !p.forceText
	use3DWebView := p.is3DDoc && !p.docRedacted
	p.useMDRichWebView = p.isMDMermaid && !p.docRedacted && p.richMode != "native"
	p.useJSONTreeWebView = p.isJSONDoc && !p.docRedacted && p.richMode == "jsontree"

	p.supportsRichRedacted = !d.CloudOnly && (p.isRedactedOffice || p.isTableDoc || p.isHTMLDoc || p.diagramMode != "" || p.isMDMermaid || (p.isJSONDoc && p.richMode == "jsontree"))
	useRedOfficeRich := p.docRedacted && !p.docRedactedPlain && p.isWordOrPPTX && officeMode != "redpdf"
	p.useRedOfficePDF = p.docRedacted && !p.docRedactedPlain && p.isRedactedOffice && !useRedOfficeRich && (!p.isExcelInteractive || officeMode == "redpdf")
	useRedSheet := p.docRedacted && !p.docRedactedPlain && ((p.isExcelInteractive && officeMode != "redpdf") || p.isTableDoc)
	useRedHTML := p.docRedacted && !p.docRedactedPlain && p.isHTMLDoc && !p.htmlShowSource
	useRedDiagram := p.docRedacted && !p.docRedactedPlain && p.diagramMode != ""
	useRedMDRich := p.docRedacted && !p.docRedactedPlain && p.isMDMermaid
	useRedJSONTree := p.docRedacted && !p.docRedactedPlain && p.isJSONDoc && p.richMode == "jsontree"
	p.usingRichRedacted = useRedOfficeRich || p.useRedOfficePDF || useRedSheet || useRedHTML || useRedDiagram || useRedMDRich || useRedJSONTree

	switch {
	case useRedOfficeRich:
		p.kind = prWeb
		p.webMode = webModeOfficeRich
		p.webRedacted = true
		p.webLoadingMsg = "正在极速渲染脱敏排版…"
		p.modeBadge = "极速脱敏排版"
		p.badgeRedacted = true
	case p.useRedOfficePDF:
		p.kind = prRedOfficePDF
		p.modeBadge = "脱敏原版排版"
		p.badgeRedacted = true
	case useRedSheet:
		p.kind = prWeb
		p.webMode = webModeSheet
		p.webRedacted = true
		p.webLoadingMsg = "正在构建脱敏交互表格…"
		p.modeBadge = "脱敏交互表格"
		p.badgeRedacted = true
	case useRedHTML:
		p.kind = prWeb
		p.webMode = webModeHTML
		p.webRedacted = true
		p.webLoadingMsg = "正在渲染脱敏网页视图…"
		if p.isSVGDoc {
			p.modeBadge = "脱敏 SVG 视图"
		} else {
			p.modeBadge = "脱敏网页视图"
		}
		p.badgeRedacted = true
	case useRedDiagram:
		p.kind = prWeb
		p.webMode = p.diagramMode
		p.webRedacted = true
		p.webLoadingMsg = "正在渲染脱敏矢量图表…"
		switch p.diagramMode {
		case webModeDrawio:
			p.modeBadge = "脱敏 Draw.io 矢量图"
		case webModeMermaid:
			p.modeBadge = "脱敏 Mermaid 图表"
		case webModeExcalidraw:
			p.modeBadge = "脱敏 Excalidraw 白板"
		case webModeXMind:
			p.modeBadge = "脱敏思维导图"
		}
		p.badgeRedacted = true
	case useRedMDRich:
		p.kind = prWeb
		p.webMode = webModeMarkdown
		p.webRedacted = true
		p.webLoadingMsg = "正在渲染脱敏富文本排版…"
		p.modeBadge = "脱敏富文本排版"
		p.badgeRedacted = true
	case useRedJSONTree:
		p.kind = prWeb
		p.webMode = webModeJSON
		p.webRedacted = true
		p.webLoadingMsg = "正在构建脱敏 JSON 结构树…"
		p.modeBadge = "脱敏 JSON 结构树"
		p.badgeRedacted = true
	case useOfficePDF:
		p.kind = prOfficePDF
		p.modeBadge = "本机 Office 渲染"
	case p.useOfficeSheet:
		p.kind = prWeb
		p.webMode = webModeSheet
		p.webLoadingMsg = "正在加载…"
		p.modeBadge = "交互表格视图"
	case useOfficeEmbed:
		p.kind = prOfficeEmbed
		p.modeBadge = "Office 嵌入视图"
	case usePDFWebView:
		p.kind = prWeb
		p.webMode = webModePDF
		p.webLoadingMsg = "正在加载…"
		p.modeBadge = "内置 PDF 阅读器"
	case p.useHTMLWebView:
		p.kind = prWeb
		p.webMode = webModeHTML
		p.webLoadingMsg = "正在加载…"
		if p.isSVGDoc {
			p.modeBadge = "SVG 矢量视图"
		} else {
			p.modeBadge = "网页渲染视图"
		}
	case useTableWebView:
		p.kind = prWeb
		p.webMode = webModeSheet
		p.webLoadingMsg = "正在加载…"
		p.modeBadge = "交互表格视图"
	case useMediaPreview:
		p.modeBadge = "内置媒体播放"
		if c.mediaFallbackWebDocIDs.Has(d.ID) {
			p.kind = prWeb
			p.webMode = webModeMedia
			p.webLoadingMsg = "正在加载…"
		} else {
			p.kind = prNativeMedia
		}
	case p.useDiagramWebView:
		p.kind = prWeb
		p.webMode = p.diagramMode
		p.webLoadingMsg = "正在渲染矢量图表…"
		switch p.diagramMode {
		case webModeDrawio:
			p.modeBadge = "Draw.io 矢量画布"
		case webModeMermaid:
			p.modeBadge = "Mermaid 缩放画布"
		case webModeExcalidraw:
			p.modeBadge = "Excalidraw 白板"
		case webModeXMind:
			p.modeBadge = "XMind 思维导图"
		}
	case use3DWebView:
		p.kind = prWeb
		p.webMode = webMode3D
		p.webLoadingMsg = "正在加载 3D 视口…"
		p.modeBadge = "3D WebGL 视口"
	case p.useMDRichWebView:
		p.kind = prWeb
		p.webMode = webModeMarkdown
		p.webLoadingMsg = "正在渲染 Markdown 图表…"
		p.modeBadge = "Markdown + 图表"
	case p.useJSONTreeWebView:
		p.kind = prWeb
		p.webMode = webModeJSON
		p.webLoadingMsg = "正在构建 JSON 结构树…"
		p.modeBadge = "JSON 结构树"
	case d.CloudOnly:
		p.kind = prCloudOnly
	case d.Kind == wd.KindImage:
		p.kind = prImage
	case p.docRedacted:
		p.kind = prRedactedEditorial
	case p.isMarkdownDoc:
		p.kind = prNativeMarkdown
		p.modeBadge = "原生 Markdown 排版"
	case (p.isHTMLDoc && p.htmlShowSource) || d.Kind == wd.KindText || p.forceText:
		p.kind = prNativeCodeEditor
		if p.isHTMLDoc && p.htmlShowSource {
			p.modeBadge = "源码视图"
		} else if d.Kind == wd.KindText && syntax.LanguageFor(d.Name) != nil {
			p.modeBadge = "代码语法视图"
		}
	default:
		p.kind = prRedactedEditorial
	}
	return p
}

func (c *controller) renderRightPreview(selectedDocMemo *ui.Memo[docSelectionState], statsMemo *ui.Memo[wd.ServiceStats]) {
	planMemo := ui.NewMemoFunc(func() previewPlan {
		return c.computePreviewPlan(selectedDocMemo.Get())
	}, nil)

	redMetaMemo := ui.NewMemoFunc(func() struct {
		red    wd.RedactResult
		access wd.DirAccess
	} {
		_ = c.svcRev.Get()
		sel := selectedDocMemo.Get()
		if !sel.ok || c.deps.Service == nil {
			return struct {
				red    wd.RedactResult
				access wd.DirAccess
			}{}
		}
		return struct {
			red    wd.RedactResult
			access wd.DirAccess
		}{
			red:    c.deps.Service.RedactText(sel.doc.ExtractedText),
			access: c.deps.Service.ResolveDirAccess(sel.doc.WorkspaceID, sel.doc.RelPath),
		}
	}, nil)

	// Release native hosts cleanly whenever the active preview plan stops needing them.
	ui.Watch(func() string {
		p := planMemo.Get()
		return fmt.Sprintf("%s|%s|%s|%t|%s", p.kind, p.doc.ID, p.webMode, p.webRedacted, p.redVer)
	}, func(_, _ string) {
		p := planMemo.Peek()
		needsOfficeEmbed := p.kind == prOfficeEmbed
		needsWebHost := p.kind == prWeb || p.kind == prOfficePDF || p.kind == prRedOfficePDF
		if !needsOfficeEmbed && c.officeHost != nil {
			c.officeHost.Release()
		}
		if !needsWebHost && c.webHost != nil {
			c.webHost.Release()
		}
		if needsWebHost || needsOfficeEmbed {
			c.activeNativeSelection = ""
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Background(pal.canvas)).Children(func() {
		// 0. Browser-style Document Tab Strip (ui.TabsBase)
		c.renderDocTabBar()

		hasDoc := ui.NewMemo(func() bool { return selectedDocMemo.Get().ok })
		ui.Show(hasDoc, func() {
			// 1. Sticky 2-row Editorial Header
			c.renderPreviewHeader(planMemo, redMetaMemo)

			// 2. Redacted Mode Banner
			isDocRedacted := ui.NewMemo(func() bool { return planMemo.Get().docRedacted })
			ui.Show(isDocRedacted, func() {
				c.renderRedactedBanner(planMemo, redMetaMemo)
			})

			// Optional banner when user forced extracted text view on Office/PDF/CSV
			showForceTextBanner := ui.NewMemo(func() bool {
				p := planMemo.Get()
				return !p.docRedacted && p.forceText && (p.isOfficeDoc || p.isPDFDoc || p.isTableDoc)
			})
			ui.Show(showForceTextBanner, func() {
				ui.Row().Style(
					s.Padding(7, 20), s.Gap(10), s.Align(s.Center),
					s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
				).Children(func() {
					ui.Text("纯文本提取视图").Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.Grow(1))
					wdButton("切回原位预览", false, func() {
						c.forceTextPreviewDocID.Set("")
					}, s.Height(24))
				})
			})

			// 3. Main Content Body (rebuilt only when preview mode/doc identity changes!)
			bodyKey := func() string {
				p := planMemo.Get()
				return fmt.Sprintf("%s|%s|%d|%d|%s|%t|%s", p.kind, p.doc.ID, p.doc.ModTime, p.doc.Size, p.webMode, p.webRedacted, p.redVer)
			}
			ui.DynamicOn(bodyKey, func(_ string) {
				p := planMemo.Peek()
				switch p.kind {
				case prWeb:
					c.renderWebPreviewBody(p.doc, p.webMode, p.webRedacted, p.redVer, p.webLoadingMsg)
				case prOfficePDF:
					c.renderOfficePDFBody(p.doc, p.isExcelInteractive)
				case prRedOfficePDF:
					c.renderRedactedOfficePDFBody(p.doc, p.redVer, p.isExcelInteractive)
				case prOfficeEmbed:
					c.renderNativeOfficeBody(p.doc)
				case prNativeMarkdown:
					c.renderNativeMarkdownBody(p.doc)
				case prNativeCodeEditor:
					c.renderNativeCodeBody(p.doc, p.isHTMLDoc && p.htmlShowSource)
				case prNativeMedia:
					c.renderNativeMediaBody(p.doc)
				case prCloudOnly:
					c.renderCloudOnlyBody(p.doc)
				case prImage:
					c.renderImageBody(p.doc, redMetaMemo, p.docRedacted)
				default:
					c.renderRedactedTextBody(p.doc, redMetaMemo, p.docRedacted)
				}
			})

			// 4. Bottom Metadata & Privacy Footer Strip (36px)
			c.renderPreviewFooter(selectedDocMemo, redMetaMemo, statsMemo)
		}, func() {
			ui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1),
				s.Align(s.Center), s.Justify(s.Center), s.Gap(8),
			).Children(func() {
				ui.Icon(lucide.FileText()).Style(s.Width(32), s.Height(32), s.TextColor(pal.borderStrong))
				ui.Text(func() string {
					if c.closedAllTabs.Get() {
						return "已关闭全部标签 · 从左侧点击任意文档即可在新标签中打开"
					}
					return "从左侧选择文档开始阅读或脱敏预览"
				}).Style(s.FontSize(13), s.TextColor(pal.inkMuted))
			})
		})
	})
}

func (c *controller) renderPreviewHeader(
	planMemo *ui.Memo[previewPlan],
	redMetaMemo *ui.Memo[struct {
		red    wd.RedactResult
		access wd.DirAccess
	}],
) {
	ui.Column().Style(
		s.Padding(12, 20, 10, 20), s.Gap(8),
		s.Background(pal.canvas), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
	).Children(func() {
		// Row 1: Full title + render mode badge + quick-mode toggle + mono doc_id badge
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Text(func() string { return planMemo.Get().doc.Name }).Style(
				s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary),
				s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"),
			)

			// Mode badge + contextual quick-mode toggle pills
			ui.Dynamic(func() {
				p := planMemo.Get()
				d := p.doc
				if p.modeBadge != "" {
					bg, br, fg := pal.accentBg, pal.accentBorder, pal.accentText
					if p.badgeRedacted {
						bg, br, fg = pal.amberBg, pal.amberBorder, pal.amber
					}
					ui.Row().Style(
						s.Height(21), s.Padding(0, 7), s.Radius(4),
						s.Background(bg), s.BorderWidth(1), s.BorderColor(br),
						s.Align(s.Center), s.NoShrink(true),
					).Children(func() {
						ui.Text(p.modeBadge).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
					})
				}

				if p.isExcelInteractive && !p.docRedacted && !p.forceText {
					if p.useOfficeSheet {
						modePill("切回 Office 原版", false, func() { c.setOfficeViewMode(d.ID, "") })
					} else {
						modePill("交互表格", false, func() { c.setOfficeViewMode(d.ID, "sheet") })
					}
				}
				if p.isHTMLDoc && !p.docRedacted {
					if p.useHTMLWebView {
						modePill("查看源码", false, func() { c.htmlShowSourceDocID.Set(d.ID) })
					} else {
						modePill("切回渲染视图", true, func() { c.htmlShowSourceDocID.Set("") })
					}
				}
				if p.diagramMode != "" && !p.docRedacted {
					if p.useDiagramWebView {
						modePill("提取节点文本", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
					} else {
						modePill("切回图形视图", true, func() { c.forceTextPreviewDocID.Set("") })
					}
				}
				if p.isMDMermaid && !p.docRedacted {
					if p.useMDRichWebView {
						modePill("极速原生阅读", false, func() { c.setRichViewMode(d.ID, "native") })
					} else {
						modePill("渲染内嵌图表", true, func() { c.setRichViewMode(d.ID, "") })
					}
				}
				if p.isJSONDoc && !p.docRedacted {
					if p.useJSONTreeWebView {
						modePill("纯文本视图", false, func() { c.setRichViewMode(d.ID, "") })
					} else {
						modePill("结构树视图", false, func() { c.setRichViewMode(d.ID, "jsontree") })
					}
				}
			})

			ui.Row().Style(s.Height(21), s.Padding(0, 7), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { return planMemo.Get().doc.ID }).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
			})
		})

		// Row 2: Single-line metadata + 4-item Focused Action Bar
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.Wrap(true)).Children(func() {
			ui.Text(func() string {
				d := planMemo.Get().doc
				syncLabel := "本地已同步"
				if d.CloudOnly {
					syncLabel = "仅云端（未下载）"
				}
				return fmt.Sprintf("%s · %s · %s", docKindDisplayName(d), wd.FormatBytes(d.Size), syncLabel)
			}).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true))

			hasHits := ui.NewMemo(func() bool { return redMetaMemo.Get().red.HitCount > 0 })
			ui.Show(hasHits, func() {
				entPill := ui.Row().Style(
					s.Height(20), s.Padding(0, 7), s.Gap(4), s.Radius(4),
					s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
					s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Hover(s.BorderColor(pal.amber)),
				).OnClick(func() {
					c.entitiesPopoverOpen.Set(!c.entitiesPopoverOpen.Peek())
				})
				entPill.Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf("命中 %d 处脱敏规则 ▾", redMetaMemo.Get().red.HitCount)
					}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.amber), s.NoWrap(true))
				})
				ui.DynamicOn(func() string { return planMemo.Get().doc.ID }, func(docID string) {
					c.renderEntitiesPopover(entPill, docID)
				})
			})

			isDenied := ui.NewMemo(func() bool { return redMetaMemo.Get().access == wd.AccessDeny })
			ui.Show(isDenied, func() {
				ui.Row().Style(
					s.Height(20), s.Padding(0, 7), s.Radius(4),
					s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder), s.Align(s.Center),
				).Children(func() {
					ui.Text("隔离目录 · 禁止 Agent 访问").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
				})
			})

			ui.Box().Style(s.Grow(1), s.MinWidth(8))

			// Action 1: Primary Open button
			wdButtonDyn(func() string {
				return primaryOpenLabel(planMemo.Get().doc.Kind)
			}, func() bool { return true }, nil, func() {
				c.openDocumentPrimary(planMemo.Peek().doc)
			})

			// Action 2: Per-document Segmented Toggle [ 原文预览 | 脱敏视角 ]
			ui.Row().Style(
				s.Height(28), s.Padding(2), s.Radius(6),
				s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Align(s.Center), s.NoShrink(true),
			).Children(func() {
				isRed := func() bool { return planMemo.Get().docRedacted }
				ui.Row().Style(
					s.Height(24), s.Padding(0, 10), s.Radius(4), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if !isRed() {
							return s.Of(s.Background(pal.canvas), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, 0.08)}))
						}
						return s.Of()
					}),
				).OnClick(func() {
					c.setDocRedactedView(planMemo.Peek().doc.ID, false)
					c.inspectedToken.Set("")
				}).Children(func() {
					ui.Text("原文预览").Style(
						s.FontSize(12), s.NoWrap(true),
						s.Dynamic(func() s.Attr {
							if !isRed() {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
							}
							return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
						}),
					)
				})

				ui.Row().Style(
					s.Height(24), s.Padding(0, 10), s.Gap(4), s.Radius(4), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if isRed() {
							return s.Of(s.Background(pal.canvas), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(15, 23, 42, 0.08)}))
						}
						return s.Of()
					}),
				).OnClick(func() {
					c.setDocRedactedView(planMemo.Peek().doc.ID, true)
				}).Children(func() {
					ui.Icon(lucide.Shield()).Style(s.Width(12), s.Height(12), s.TextColor(pal.amber))
					ui.Text("脱敏视角").Style(
						s.FontSize(12), s.NoWrap(true),
						s.Dynamic(func() s.Attr {
							if isRed() {
								return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.amber))
							}
							return s.Of(s.FontWeight(s.Regular), s.TextColor(pal.inkSecondary))
						}),
					)
				})
			})

			// Action 3: Redact & Copy File to OS Clipboard
			isLocalDoc := ui.NewMemo(func() bool { return !planMemo.Get().doc.CloudOnly })
			ui.Show(isLocalDoc, func() {
				wdButton("脱敏复制文件", false, func() {
					path := planMemo.Peek().doc.FullPath
					go func() {
						res, err := c.deps.Service.CopyRedactedFilesToClipboard([]string{path}, "workbench")
						if err != nil {
							c.showToast("脱敏拦截：" + err.Error())
							return
						}
						c.showToast("✓ " + res.FormatReceiptSummary())
					}()
				})
			})

			// Action 4: Copy Redacted Text
			wdButton("复制脱敏文本", false, func() {
				rm := redMetaMemo.Peek().red
				c.copyText(rm.RedactedText, fmt.Sprintf("已复制脱敏文本（保护 %d 处）", rm.HitCount))
			})

			// Action 5: Overflow menu "⋯"
			moreBtn := ui.ButtonBase().Tooltip("更多文档操作").Style(
				s.Width(28), s.Height(28), s.Radius(5),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.subtle)),
			).OnClick(func() {
				c.overflowOpen.Set(!c.overflowOpen.Peek())
			})
			moreBtn.Children(func() {
				ui.Icon(lucide.Ellipsis()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkPrimary))
			})

			ui.PopoverBase(moreBtn, c.overflowOpen, func(panel ui.Element) {
				panel.Style(
					s.Width(212), s.Padding(5), s.Radius(7),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(15, 23, 42, 0.14)}),
					mygoui.PopupMotion(true),
				)
				panel.Children(func() {
					ui.Dynamic(func() {
						p := planMemo.Get()
						d := p.doc
						access := redMetaMemo.Get().access
						ui.Column().Style(s.Gap(2), s.AlignSelf(s.Stretch)).Children(func() {
							menuRow := func(label string, icon *ui.SVG, danger bool, onClick func()) {
								fg := pal.inkPrimary
								if danger {
									fg = pal.crimson
								}
								ui.Row().Style(
									s.Height(30), s.Padding(0, 8), s.Gap(7), s.Radius(4),
									s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer),
									s.Hover(s.Background(pal.subtle)),
								).OnClick(func() {
									c.overflowOpen.Set(false)
									onClick()
								}).Children(func() {
									ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(fg))
									ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.NoWrap(true))
								})
							}

							starLbl := "加入星标收藏"
							if d.Starred {
								starLbl = "取消星标收藏"
							}
							menuRow(starLbl, lucide.Star(), false, func() {
								_, _ = c.deps.Service.ToggleStar(d.ID)
							})
							if !d.CloudOnly {
								menuRow("重命名 (F2)", lucide.Pencil(), false, func() {
									c.beginRenameDoc(d)
								})
								menuRow("创建副本", lucide.CopyPlus(), false, func() {
									if dup, err := c.deps.Service.DuplicateDocument(d.ID); err != nil {
										c.showToast(err.Error())
									} else {
										c.openDocInTab(dup.ID)
										c.showToast("已创建副本：" + dup.Name)
									}
								})
								menuRow("导出脱敏副本…", lucide.Download(), false, func() {
									c.exportRedactedDocumentDialog(d)
								})
								menuRow("移动到目录…", lucide.FolderInput(), false, func() {
									c.beginMoveDoc(d)
								})
							}
							if p.isOfficeDoc {
								if p.officeMode != "" || p.forceText {
									menuRow("切回本机 Office 高保真渲染", lucide.Monitor(), false, func() {
										c.setOfficeViewMode(d.ID, "")
										c.forceTextPreviewDocID.Set("")
									})
								}
								if p.isExcelInteractive && p.officeMode != "sheet" {
									menuRow("切到交互表格视图", lucide.Table(), false, func() {
										c.setOfficeViewMode(d.ID, "sheet")
										c.forceTextPreviewDocID.Set("")
									})
								}
								if isNativeOfficeExt(d.FullPath) && p.officeMode != "embed" {
									menuRow("切到经典 Office 嵌入视图", lucide.LayoutGrid(), false, func() {
										c.setOfficeViewMode(d.ID, "embed")
										c.forceTextPreviewDocID.Set("")
									})
								}
								if !p.forceText {
									menuRow("查看纯文本提取", lucide.FileText(), false, func() {
										c.forceTextPreviewDocID.Set(d.ID)
									})
								}
							} else if p.isPDFDoc || p.isTableDoc {
								if p.forceText {
									menuRow("切回内置阅读器", lucide.Monitor(), false, func() {
										c.forceTextPreviewDocID.Set("")
									})
								} else {
									menuRow("查看纯文本提取", lucide.FileText(), false, func() {
										c.forceTextPreviewDocID.Set(d.ID)
									})
								}
							} else if p.isHTMLDoc {
								if p.htmlShowSource {
									menuRow("切回网页渲染视图", lucide.Globe(), false, func() {
										c.htmlShowSourceDocID.Set("")
									})
								} else {
									menuRow("查看网页源码", lucide.Code(), false, func() {
										c.htmlShowSourceDocID.Set(d.ID)
									})
								}
							}
							menuRow("添加敏感词到全局词典", lucide.ShieldPlus(), false, func() {
								c.openQuickDictPrefilled("")
							})
							if !d.CloudOnly {
								menuRow("AI 本地模型扫描敏感词…", lucide.Sparkles(), false, func() {
									c.openSmartScanForDoc(d)
								})
							}
							if c.deps.ReadClipboard != nil {
								menuRow("将剪贴板文字添加为敏感词", lucide.ClipboardPlus(), false, func() {
									clip := strings.TrimSpace(c.deps.ReadClipboard())
									if clip == "" {
										c.showToast("剪贴板为空，请先复制需要脱敏的文字")
										return
									}
									c.openAddDictModal(clip, c.addDictCat.Peek())
								})
							}
							if d.Kind == wd.KindImage {
								menuRow("识别图片文字 (OCR)", lucide.ScanText(), false, func() {
									c.triggerDocOCR(d.ID)
								})
							} else if d.Kind == wd.KindPDF && !d.CloudOnly {
								menuRow("PDF 扫描页识别 (OCR)", lucide.ScanText(), false, func() {
									c.triggerDocOCR(d.ID)
								})
							}
							menuRow("在资源管理器中定位", lucide.FolderOpen(), false, func() {
								if c.deps.RevealInExplorer != nil {
									_ = c.deps.RevealInExplorer(d.FullPath)
								}
							})
							if d.DirRel != "" {
								if access == wd.AccessDeny {
									menuRow("解除目录隔离", lucide.Unlock(), false, func() {
										_, _ = c.deps.Service.SetDirPolicy(d.WorkspaceID, d.DirRel, wd.AccessReadWrite)
										c.showToast("已恢复目录读写（脱敏）权限")
									})
								} else {
									menuRow("隔离所在目录 (禁 MCP)", lucide.Lock(), true, func() {
										_, _ = c.deps.Service.SetDirPolicy(d.WorkspaceID, d.DirRel, wd.AccessDeny)
										c.showToast("已隔离目录：" + d.DirRel)
									})
								}
							}
							menuRow("移入回收站…", lucide.Trash2(), true, func() {
								c.beginDeleteDoc(d)
							})
						})
					})
				})
			}, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4, SwallowOutside: true})
		})
	})
}

func modePill(label string, accent bool, onClick func()) {
	bg, br, fg := pal.canvas, pal.border, pal.inkSecondary
	if accent {
		bg, br, fg = pal.accentBg, pal.accentBorder, pal.accentText
	}
	ui.Row().Style(
		s.Height(21), s.Padding(0, 7), s.Radius(4),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(br),
		s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(pal.subtle)),
	).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.NoWrap(true))
	})
}

func primaryOpenLabel(kind wd.DocKind) string {
	switch kind {
	case wd.KindWord:
		return "用 Word 打开"
	case wd.KindExcel, wd.KindTable:
		return "用 Excel 打开"
	case wd.KindPPT:
		return "用 PPT 打开"
	case wd.KindPDF:
		return "打开 PDF"
	case wd.KindHTML:
		return "用浏览器打开"
	case wd.KindDiagram:
		return "用默认应用打开"
	case wd.Kind3D:
		return "用系统 3D 查看"
	case wd.KindMarkdown, wd.KindText:
		return "记事本编辑"
	case wd.KindImage:
		return "看图打开"
	case wd.KindMedia:
		return "用播放器打开"
	default:
		return "打开文件"
	}
}

func (c *controller) renderRedactedBanner(
	planMemo *ui.Memo[previewPlan],
	redMetaMemo *ui.Memo[struct {
		red    wd.RedactResult
		access wd.DirAccess
	}],
) {
	ui.Row().Style(
		s.Padding(8, 20), s.Gap(10), s.Align(s.Center), s.Wrap(true),
		s.Background(pal.amberBg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.amberBorder), s.NoShrink(true),
	).Children(func() {
		ui.Icon(lucide.Shield()).Style(s.Width(14), s.Height(14), s.TextColor(pal.amber))
		ui.Text(func() string {
			p := planMemo.Get()
			hits := redMetaMemo.Get().red.HitCount
			if p.usingRichRedacted {
				return fmt.Sprintf("脱敏高保真视图 · 已按全局词典自动隐藏 %d 处敏感实体 · 原文件完好不动", hits)
			}
			return fmt.Sprintf("当前为 Agent 可见视图 · 已按全局词典自动脱敏 %d 处实体 · 真实明文仅留存本机", hits)
		}).Style(s.FontSize(12), s.TextColor(pal.amber), s.Grow(1), s.MinWidth(200))

		ui.Dynamic(func() {
			p := planMemo.Get()
			d := p.doc
			if p.supportsRichRedacted {
				ui.Row().Style(
					s.Height(24), s.Padding(2), s.Radius(5),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
					s.Align(s.Center), s.NoShrink(true),
				).Children(func() {
					richAttrs := []s.Attr{s.Height(20), s.Padding(0, 8), s.Radius(3), s.Align(s.Center), s.Cursor(s.CursorPointer)}
					txtAttrs := []s.Attr{s.Height(20), s.Padding(0, 8), s.Radius(3), s.Align(s.Center), s.Cursor(s.CursorPointer)}
					if !p.docRedactedPlain {
						richAttrs = append(richAttrs, s.Background(pal.amberBg))
					} else {
						txtAttrs = append(txtAttrs, s.Background(pal.amberBg))
					}
					ui.Row().Style(richAttrs...).OnClick(func() {
						c.setDocRedactedPlainText(d.ID, false)
					}).Children(func() {
						fg, fw := pal.inkSecondary, s.Regular
						if !p.docRedactedPlain {
							fg, fw = pal.amber, s.Semibold
						}
						ui.Text("高保真排版").Style(s.FontSize(11), s.FontWeight(fw), s.TextColor(fg), s.NoWrap(true))
					})
					ui.Row().Style(txtAttrs...).OnClick(func() {
						c.setDocRedactedPlainText(d.ID, true)
					}).Children(func() {
						fg, fw := pal.inkSecondary, s.Regular
						if p.docRedactedPlain {
							fg, fw = pal.amber, s.Semibold
						}
						ui.Text("Agent 纯文本").Style(s.FontSize(11), s.FontWeight(fw), s.TextColor(fg), s.NoWrap(true))
					})
				})
			}

			if p.isWordOrPPTX && !p.docRedactedPlain {
				if p.useRedOfficePDF {
					bannerBtn("切回极速排版", func() { c.setOfficeViewMode(d.ID, "") })
				} else {
					bannerBtn("Office 原版 PDF", func() { c.setOfficeViewMode(d.ID, "redpdf") })
				}
			}
			if p.isExcelInteractive && !p.docRedactedPlain {
				if p.useRedOfficePDF {
					bannerBtn("交互脱敏表格", func() { c.setOfficeViewMode(d.ID, "") })
				} else {
					bannerBtn("Office 打印排版", func() { c.setOfficeViewMode(d.ID, "redpdf") })
				}
			}
			if !p.usingRichRedacted {
				ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true)).OnClick(func() {
					next := !c.hoverRevealOrig.Peek()
					c.hoverRevealOrig.Set(next)
					if !next {
						c.inspectedToken.Set("")
					}
				}).Children(func() {
					ui.Row().Style(
						s.Width(14), s.Height(14), s.Radius(3),
						s.BorderWidth(1), s.BorderColor(pal.accent),
						s.Align(s.Center), s.Justify(s.Center),
						s.Dynamic(func() s.Attr {
							if c.hoverRevealOrig.Get() {
								return s.Background(pal.accent)
							}
							return s.Background(pal.canvas)
						}),
					).Children(func() {
						ui.Show(c.hoverRevealOrig, func() {
							ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
						})
					})
					ui.Text("点击查看原文").Style(s.FontSize(12), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				})
			}
			if !d.CloudOnly {
				ui.Row().Style(
					s.Height(24), s.Padding(0, 8), s.Gap(4), s.Radius(4),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
					s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.Hover(s.BorderColor(pal.amber)),
				).OnClick(func() {
					c.openSmartScanForDoc(d)
				}).Children(func() {
					ui.Icon(lucide.Sparkles()).Style(s.Width(12), s.Height(12), s.TextColor(pal.amber))
					ui.Text("AI 扫描敏感词").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				})
				ui.Row().Style(
					s.Height(24), s.Padding(0, 8), s.Gap(4), s.Radius(4),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
					s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
					s.Hover(s.BorderColor(pal.amber)),
				).OnClick(func() {
					c.exportRedactedDocumentDialog(d)
				}).Children(func() {
					ui.Icon(lucide.Download()).Style(s.Width(12), s.Height(12), s.TextColor(pal.amber))
					ui.Text("导出脱敏副本").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.amber), s.NoWrap(true))
				})
			}
			ui.Row().Style(
				s.Padding(2, 6), s.Radius(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.amberBorder)),
			).OnClick(func() {
				c.openSettings(settingsTabDict)
			}).Children(func() {
				ui.Text("管理全局词典 →").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.amber), s.NoWrap(true))
			})
		})
	})
}

func bannerBtn(label string, onClick func()) {
	ui.Row().Style(
		s.Height(24), s.Padding(0, 8), s.Radius(4),
		s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
		s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Hover(s.Background(pal.subtle)),
	).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
	})
}

// -----------------------------------------------------------------------------
// Native GPU Markdown View (for pure Markdown without Mermaid)
// -----------------------------------------------------------------------------

func (c *controller) renderNativeMarkdownBody(d wd.Document) {
	src := d.ExtractedText
	if strings.TrimSpace(src) == "" && d.FullPath != "" {
		if raw, err := os.ReadFile(d.FullPath); err == nil {
			src = string(raw)
		}
	}
	if strings.TrimSpace(src) == "" {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.Padding(28)).Children(func() {
			ui.Text(firstNonEmptyStr(d.Excerpt, "该 Markdown 文档为空，点击右上角按钮用外部编辑器打开。")).
				Style(s.FontSize(13), s.TextColor(pal.inkMuted))
		})
		return
	}

	opts := &markdown.Options{
		WrapCode: true,
		Menu: func(m *ui.Menu, sel string) {
			c.activeNativeSelection = sel
			m.Separator()
			c.appendSensitiveWordMenuItems(m, sel)
		},
	}
	if d.FullPath != "" {
		opts.LoadImage = markdown.FileImages(filepath.Dir(d.FullPath))
	}

	var mdEl *markdown.ViewElement
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Column().Style(s.Padding(22, 32), s.AlignSelf(s.Stretch)).Children(func() {
				mdEl = markdown.View(src, opts)
				mdEl.Style(s.Width(s.Fill), s.AlignSelf(s.Stretch))
			})
		})

		if len(d.Outline) > 0 {
			ui.Show(c.showOutline, func() {
				c.renderOutlineRail(d.Outline, func(title string) {
					if mdEl != nil {
						mdEl.ScrollToAnchor(markdown.Slug(title))
					}
				})
			})
		}
	})
}

// -----------------------------------------------------------------------------
// Native GPU Code / Text Editor View (with ui/syntax highlighting & Ctrl+F Find)
// -----------------------------------------------------------------------------

func (c *controller) renderNativeCodeBody(d wd.Document, isHTMLSource bool) {
	var src string
	if isHTMLSource || d.Kind == wd.KindText {
		if d.FullPath != "" {
			if f, err := os.Open(d.FullPath); err == nil {
				raw, _ := io.ReadAll(io.LimitReader(f, 2<<20))
				_ = f.Close()
				src = string(raw)
			}
		}
	}
	if strings.TrimSpace(src) == "" {
		src = d.ExtractedText
	}
	if strings.TrimSpace(src) == "" {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.Padding(28)).Children(func() {
			ui.Text(firstNonEmptyStr(d.Excerpt, "该文档暂无可展示文本，点击右上角按钮用系统程序打开。")).
				Style(s.FontSize(13), s.TextColor(pal.inkMuted))
		})
		return
	}

	buf := editor.NewBuffer(src)
	if lang := syntax.LanguageFor(d.Name); lang != nil {
		buf.SetLanguage(lang)
	}
	edState := &editor.State{
		Buffer:      buf,
		ReadOnly:    true,
		SoftWrap:    true,
		LineNumbers: editor.LineNumbersOn,
		LineHeight:  1.55,
		Font:        editor.Font{Family: mygoui.MonoFont, Size: 12.5},
		Label:       d.Name,
	}
	edState.ContextMenu = func(m *ui.Menu) {
		sel := strings.TrimSpace(edState.SelectedText())
		c.activeNativeSelection = sel
		m.Separator()
		c.appendSensitiveWordMenuItems(m, sel)
	}

	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		editor.View(edState).Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0))
		if len(d.Outline) > 0 {
			ui.Show(c.showOutline, func() {
				c.renderOutlineRail(d.Outline, nil)
			})
		}
	})
}

// -----------------------------------------------------------------------------
// Native GPU Video / Audio Player (ui/video with graceful WebView fallback)
// -----------------------------------------------------------------------------

func (c *controller) renderNativeMediaBody(d wd.Document) {
	player, err := video.Open(d.FullPath)
	if err != nil || player == nil {
		// Headless/unsupported codec or platform fallback -> render via WebView media player or clean fallback card
		c.renderWebPreviewBody(d, webModeMedia, false, "", "正在加载媒体播放器…")
		return
	}
	ui.OnCleanup(func() {
		player.Close()
	})

	// If async decoding reports an error after open, allow 1-click fallback to web media player.
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.canvas)).Children(func() {
		ui.Box().Style(
			s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
			s.Background(s.RGB(0x0F, 0x11, 0x15)),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Video(player).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))

			// Overlay error banner if media decode fails
			hasErr := ui.NewMemo(func() bool { return player.Err() != nil })
			ui.Show(hasErr, func() {
				ui.Column().Style(
					s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
					s.Background(pal.canvas), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24),
				).Children(func() {
					ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
					ui.Text(func() string {
						if e := player.Err(); e != nil {
							return "原生媒体解码受限：" + e.Error()
						}
						return "媒体加载失败"
					}).Style(s.FontSize(13), s.TextColor(pal.inkPrimary), s.MaxWidth(480))
					ui.Row().Style(s.Gap(8)).Children(func() {
						if c.webHost != nil && c.webHost.Supported() {
							wdButton("切换兼容播放器", true, func() {
								c.mediaFallbackWebDocIDs.Add(d.ID)
							})
						}
						wdButton("用系统播放器打开", false, func() {
							c.openDocumentPrimary(d)
						})
					})
				})
			})
		})

		// Native Transport Bar
		seekVal := ui.NewSignal(0.0)
		ui.Watch(func() float64 {
			dur := player.Duration().Seconds()
			if dur <= 0 {
				return 0
			}
			pos := player.Position().Seconds()
			if pos < 0 {
				pos = 0
			}
			if pos > dur {
				pos = dur
			}
			return pos / dur * 100.0
		}, func(v, _ float64) {
			seekVal.Set(v)
		})

		ui.Row().Style(
			s.Height(46), s.Padding(0, 16), s.Gap(10), s.Align(s.Center),
			s.Background(pal.toolbar), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
		).Children(func() {
			wdButtonDyn(func() string {
				if player.IsPlaying() {
					return "暂停"
				}
				return "播放"
			}, func() bool { return true }, nil, func() {
				if player.IsPlaying() {
					player.Pause()
				} else {
					player.Play()
				}
			}, s.Height(28))

			ui.Text(func() string {
				return formatMediaDur(player.Position())
			}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true), s.NoShrink(true))

			ui.StepSlider(seekVal, 0, 100, 0.5).OnChange(func() {
				dur := player.Duration()
				if dur > 0 {
					target := time.Duration(float64(dur) * (seekVal.Peek() / 100.0))
					player.Seek(target)
				}
			}).Style(s.Grow(1), s.MinWidth(80))

			ui.Text(func() string {
				return formatMediaDur(player.Duration())
			}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))

			wdButtonDyn(func() string {
				if player.Muted() {
					return "取消静音"
				}
				return "静音"
			}, func() bool { return false }, nil, func() {
				player.SetMuted(!player.Muted())
			}, s.Height(26))

			wdButtonDyn(func() string {
				if player.Loop() {
					return "循环：开"
				}
				return "循环：关"
			}, func() bool { return player.Loop() }, nil, func() {
				player.SetLoop(!player.Loop())
			}, s.Height(26))
		})
	})
}

func formatMediaDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	m := sec / 60
	s := sec % 60
	if m >= 60 {
		h := m / 60
		m = m % 60
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// -----------------------------------------------------------------------------
// Office / Redacted Office PDF / Native Office / Hole-Punched WebView Bodies
// -----------------------------------------------------------------------------

func (c *controller) renderOfficePDFBody(d wd.Document, isExcelInteractive bool) {
	if c.officeConv != nil && c.officeConv.Supported() && c.webHost != nil && c.webHost.Supported() && isOfficeCOMExt(d.FullPath) {
		cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)
		onReady := func() {
			c.post(func() {
				c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1)
			})
		}

		resMemo := ui.NewMemoFunc(func() officePDFResult {
			_ = c.redOfficeRev.Get()
			return c.officeConv.EnsurePDF(d.FullPath, cacheKey, onReady)
		}, nil)

		ui.DynamicOn(func() string {
			r := resMemo.Get()
			return fmt.Sprintf("%s|%s|%t", r.PDFPath, r.Error, r.Loading)
		}, func(_ string) {
			res := resMemo.Peek()
			if res.PDFPath != "" {
				c.mountWebHostTarget(d, webModePDF, res.PDFPath, cacheKey+"::offpdf", false, isExcelInteractive, "正在加载…")
				return
			}
			if res.Error != "" {
				ui.Column().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
					s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
				).Children(func() {
					ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
					ui.Text(res.Error).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.MaxWidth(520))
					ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0), s.Wrap(true), s.Justify(s.Center)).Children(func() {
						if isExcelInteractive {
							wdButton("切到交互表格视图", true, func() { c.setOfficeViewMode(d.ID, "sheet") })
						}
						wdButton("重试渲染", false, func() {
							c.officeConv.Retry(d.FullPath, cacheKey)
							c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1)
						})
						if isNativeOfficeExt(d.FullPath) {
							wdButton("经典嵌入视图", false, func() { c.setOfficeViewMode(d.ID, "embed") })
						}
						wdButton("用桌面 Office 打开", !isExcelInteractive, func() { c.openDocumentPrimary(d) })
						wdButton("查看纯文本提取", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
					})
				})
				return
			}

			ui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
			).Children(func() {
				mygoui.Spinner(22, pal.accent)
				ui.Text("正在加载预览…").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				if isExcelInteractive {
					ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
						wdButton("交互表格", false, func() { c.setOfficeViewMode(d.ID, "sheet") })
					})
				}
			})
		})
		return
	}

	if isExcelInteractive && c.webHost != nil && c.webHost.Supported() {
		c.renderWebPreviewBody(d, webModeSheet, false, "", "正在加载…")
		return
	}
	c.renderNativeOfficeBody(d)
}

func (c *controller) renderRedactedOfficePDFBody(d wd.Document, redVer string, isExcelInteractive bool) {
	redKey := fmt.Sprintf("red|%s|%d|%d|%s", d.FullPath, d.ModTime, d.Size, redVer)
	prepMemo := ui.NewMemo(func() struct {
		path    string
		loading bool
		errMsg  string
	} {
		_ = c.redOfficeRev.Get()
		p, l, e := c.ensureRedactedOfficeCopyAsync(d.ID, redKey)
		return struct {
			path    string
			loading bool
			errMsg  string
		}{path: p, loading: l, errMsg: e}
	})

	ui.DynamicOn(func() string {
		st := prepMemo.Get()
		return fmt.Sprintf("%s|%t|%s", st.path, st.loading, st.errMsg)
	}, func(_ string) {
		st := prepMemo.Peek()
		if st.errMsg != "" {
			ui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
			).Children(func() {
				ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
				ui.Text("生成脱敏排版副本失败："+st.errMsg).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.MaxWidth(520))
				ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0), s.Wrap(true), s.Justify(s.Center)).Children(func() {
					wdButton("重试生成", true, func() { c.retryRedactedOfficeCopy(redKey) })
					if isExcelInteractive {
						wdButton("切到交互脱敏表格", false, func() { c.setOfficeViewMode(d.ID, "") })
					}
					wdButton("切到 Agent 纯文本", false, func() { c.setDocRedactedPlainText(d.ID, true) })
				})
			})
			return
		}
		if st.loading || st.path == "" {
			ui.Column().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
				s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
			).Children(func() {
				mygoui.Spinner(22, pal.amber)
				ui.Text("正在按全局脱敏词典无损生成脱敏副本…").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				wdButton("先看 Agent 纯文本", false, func() { c.setDocRedactedPlainText(d.ID, true) })
			})
			return
		}

		redPath := st.path
		if c.officeConv != nil && c.officeConv.Supported() && c.webHost != nil && c.webHost.Supported() && isOfficeCOMExt(redPath) {
			comKey := redKey + "::com"
			onReady := func() {
				c.post(func() { c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1) })
			}
			comMemo := ui.NewMemoFunc(func() officePDFResult {
				_ = c.redOfficeRev.Get()
				return c.officeConv.EnsurePDF(redPath, comKey, onReady)
			}, nil)
			ui.DynamicOn(func() string {
				r := comMemo.Get()
				return fmt.Sprintf("%s|%s|%t", r.PDFPath, r.Error, r.Loading)
			}, func(_ string) {
				res := comMemo.Peek()
				if res.PDFPath != "" {
					c.mountWebHostTarget(d, webModePDF, res.PDFPath, redKey+"::pdf", false, isExcelInteractive, "正在加载脱敏排版…")
					return
				}
				if res.Error != "" {
					ui.Column().Style(
						s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
						s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
					).Children(func() {
						ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
						ui.Text("本机 Office 脱敏排版渲染失败："+res.Error).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.MaxWidth(520))
						ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0), s.Wrap(true), s.Justify(s.Center)).Children(func() {
							wdButton("重试渲染", false, func() {
								c.officeConv.Retry(redPath, comKey)
								c.redOfficeRev.Set(c.redOfficeRev.Peek() + 1)
							})
							wdButton("导出脱敏副本", true, func() { c.exportRedactedDocumentDialog(d) })
							if isExcelInteractive {
								wdButton("切到交互脱敏表格", false, func() { c.setOfficeViewMode(d.ID, "") })
							}
							wdButton("切到 Agent 纯文本", false, func() { c.setDocRedactedPlainText(d.ID, true) })
						})
					})
					return
				}
				ui.Column().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
					s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
				).Children(func() {
					mygoui.Spinner(22, pal.amber)
					ui.Text("正在调用本机 Office 渲染脱敏原版排版…").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
					ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
						if isWordOrPPTXExt(d.FullPath) {
							wdButton("切回极速脱敏排版", false, func() { c.setOfficeViewMode(d.ID, "") })
						}
						if isExcelInteractive {
							wdButton("切到交互脱敏表格", false, func() { c.setOfficeViewMode(d.ID, "") })
						}
						wdButton("先看 Agent 纯文本", false, func() { c.setDocRedactedPlainText(d.ID, true) })
					})
				})
			})
			return
		}

		if isExcelInteractive && c.webHost != nil && c.webHost.Supported() {
			c.renderWebPreviewBody(d, webModeSheet, true, redVer, "正在构建脱敏交互表格…")
			return
		}
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
			s.Padding(36, 28), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
		).Children(func() {
			ui.Icon(lucide.Shield()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
			ui.Text("脱敏副本已就绪，但当前环境未检测到本机 Office 渲染组件").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
			ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
				wdButton("导出脱敏副本", true, func() { c.exportRedactedDocumentDialog(d) })
				wdButton("查看 Agent 纯文本", false, func() { c.setDocRedactedPlainText(d.ID, true) })
			})
		})
	})
}

func (c *controller) renderNativeOfficeBody(d wd.Document) {
	if c.officeHost == nil || !c.officeHost.Supported() {
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
			s.Padding(36, 28), s.Gap(12), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
		).Children(func() {
			ui.Icon(lucide.FileSpreadsheet()).Style(s.Width(34), s.Height(34), s.TextColor(pal.inkMuted))
			ui.Text("使用本机已安装的 Office 程序直接渲染预览").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			ui.Text(d.Name).Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
			ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
				wdButton("用桌面 Office 打开", true, func() { c.openDocumentPrimary(d) })
				wdButton("查看纯文本提取", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
			})
		})
		return
	}

	cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)
	req := officePreviewRequest{FilePath: d.FullPath, CacheKey: cacheKey}
	// Trigger native Office preview load via Watch apply (never OwnedWrites).
	ui.Watch(func() string {
		_ = c.svcRev.Get()
		return cacheKey
	}, func(_, _ string) {
		c.officeHost.EnsureTarget(req)
	})

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.canvas)).Children(func() {
		c.officeHost.MountStage()
		hasErr := ui.NewMemo(func() bool { return c.officeHost.ErrorSignal().Get() != "" })
		ui.Show(hasErr, func() {
			ui.Column().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Padding(32, 24), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
			).Children(func() {
				ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
				ui.Text(c.officeHost.ErrorSignal()).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
				ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
					wdButton("重试本机预览", false, func() { c.officeHost.Reload() })
					wdButton("用桌面 Office 打开", true, func() { c.openDocumentPrimary(d) })
					wdButton("查看纯文本提取", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
				})
			})
		}, func() {
			isWaiting := ui.NewMemo(func() bool { return c.officeHost.LoadingSignal().Get() || !c.officeHost.ReadySignal().Get() })
			ui.Show(isWaiting, func() {
				ui.Column().Style(
					s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
					s.Gap(8), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
				).Children(func() {
					mygoui.Spinner(22, pal.inkMuted)
					ui.Text("正在加载预览…").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				})
			})
		})
	})
}

func (c *controller) mountWebHostTarget(d wd.Document, mode webPreviewMode, filePath, cacheKey string, redacted, offerSheet bool, loadingMsg string) {
	ui.Watch(func() string {
		_ = c.svcRev.Get()
		return cacheKey
	}, func(_, _ string) {
		c.webHost.EnsureTarget(mode, d.ID, filePath, cacheKey, redacted)
	})

	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.canvas)).Children(func() {
		c.webHost.MountWebView(func() {
			ui.Column().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Gap(8), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
			).Children(func() {
				mygoui.Spinner(22, pal.accent)
				ui.Text(loadingMsg).Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
			})
		}, func(errText string) {
			c.renderWebErrorOverlay(d, "内置渲染视图加载失败："+errText, offerSheet)
		})
	})
}

func (c *controller) renderWebPreviewBody(d wd.Document, mode webPreviewMode, redacted bool, redVer string, loadingMsg string) {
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
			title = "Draw.io 矢量架构图交互预览"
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
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
			s.Padding(36, 28), s.Gap(12), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
		).Children(func() {
			ui.Icon(lucide.FileText()).Style(s.Width(34), s.Height(34), s.TextColor(pal.inkMuted))
			ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			ui.Text(d.Name).Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
			ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
				wdButton(openLbl, true, func() { c.openDocumentPrimary(d) })
				if mode == webModeHTML {
					wdButton("查看源码", false, func() { c.htmlShowSourceDocID.Set(d.ID) })
				} else if mode != webModeMedia {
					wdButton("查看纯文本提取", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
				}
			})
		})
		return
	}

	cacheKey := fmt.Sprintf("%s|%d|%d", d.FullPath, d.ModTime, d.Size)
	if redacted {
		cacheKey += "|red=" + redVer
	}
	c.mountWebHostTarget(d, mode, d.FullPath, cacheKey, redacted, false, loadingMsg)
}

func (c *controller) renderWebErrorOverlay(d wd.Document, errText string, offerSheet bool) {
	ui.Column().Style(
		s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
		s.Padding(32, 24), s.Gap(10), s.Align(s.Center), s.Justify(s.Center), s.Background(pal.canvas),
	).Children(func() {
		ui.Icon(lucide.AlertCircle()).Style(s.Width(28), s.Height(28), s.TextColor(pal.amber))
		ui.Text(errText).Style(s.FontSize(13), s.TextColor(pal.inkPrimary), s.MaxWidth(520))
		ui.Row().Style(s.Gap(8)).Children(func() {
			if offerSheet {
				wdButton("切到交互表格视图", true, func() { c.setOfficeViewMode(d.ID, "sheet") })
			}
			wdButton("用默认程序打开", !offerSheet, func() { c.openDocumentPrimary(d) })
			wdButton("查看纯文本提取", false, func() { c.forceTextPreviewDocID.Set(d.ID) })
		})
	})
}

// -----------------------------------------------------------------------------
// Cloud-Only, Image, Redacted Text & Outline Rail
// -----------------------------------------------------------------------------

func (c *controller) renderCloudOnlyBody(d wd.Document) {
	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Padding(22, 28), s.Gap(12), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(
				s.Padding(36, 24), s.Gap(10), s.Radius(8),
				s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Align(s.Center), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Icon(lucide.Cloud()).Style(s.Width(32), s.Height(32), s.TextColor(pal.accent))
				ui.Text("该文件目前仅保存在云端").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
				ui.Text("Fancun 已跳过自动读取内容，避免误触发大文件下载占用本地空间。").Style(s.FontSize(13), s.TextColor(pal.inkSecondary))
				ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
					wdButtonDyn(func() string {
						if c.hydratingDocID.Get() == d.ID {
							return "正在同步到本地…"
						}
						return "同步到本地"
					}, func() bool { return true }, func() bool { return c.hydratingDocID.Get() == d.ID }, func() {
						c.triggerHydrateCloud(d.ID)
					})
					wdButton("用系统应用打开", false, func() { c.openDocumentPrimary(d) })
				})
			})
		})
	})
}

func (c *controller) triggerHydrateCloud(docID string) {
	if c.deps.Service == nil || c.hydratingDocID.Peek() != "" {
		return
	}
	c.hydratingDocID.Set(docID)
	go func() {
		doc, err := c.deps.Service.HydrateCloudDocument(docID)
		c.post(func() {
			c.hydratingDocID.Set("")
			if err != nil {
				c.showToast("同步失败：" + err.Error())
			} else {
				c.selectedDocID.Set(doc.ID)
				c.showToast("已同步到本地：" + doc.Name)
			}
		})
	}()
}

func (c *controller) renderImageBody(
	d wd.Document,
	redMetaMemo *ui.Memo[struct {
		red    wd.RedactResult
		access wd.DirAccess
	}],
	redacted bool,
) {
	if c.imageCachePath != d.FullPath {
		c.imageCachePath = d.FullPath
		c.imageCacheBmp = nil
		if raw, err := os.ReadFile(d.FullPath); err == nil && len(raw) > 0 {
			c.imageCacheBmp = mygoui.DecodeImageBytes(raw)
		}
	}
	bmp := c.imageCacheBmp

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Padding(22, 28), s.Gap(12), s.AlignSelf(s.Stretch)).Children(func() {
			if bmp != nil {
				ui.Row().Style(
					s.Padding(12), s.Radius(8), s.Background(pal.chrome),
					s.BorderWidth(1), s.BorderColor(pal.border),
					s.Justify(s.Center), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Image(bmp).Fit(ui.Contain).Style(s.MaxWidth(640), s.MaxHeight(340), s.Radius(4))
				})
			}

			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text("图片文字索引（供全文检索与脱敏 MCP 读取）").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1))
				wdButtonDyn(func() string {
					if c.ocrBusyDocID.Get() == d.ID {
						return "OCR 识别中…"
					}
					if d.OCRIndexed {
						return "重新 OCR 识别"
					}
					return "执行 OCR 识别"
				}, func() bool { return !d.OCRIndexed }, func() bool { return c.ocrBusyDocID.Get() != "" }, func() {
					c.triggerDocOCR(d.ID)
				})
			})

			ui.Dynamic(func() {
				rm := redMetaMemo.Get().red
				txt := d.ExtractedText
				if redacted {
					txt = rm.RedactedText
				}
				if strings.TrimSpace(txt) != "" {
					ocrCol := ui.Column().Selectable().Style(
						s.Padding(12, 14), s.Radius(6),
						s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border),
						s.AlignSelf(s.Stretch), s.Gap(6),
					)
					ocrCol.Children(func() {
						c.renderEditorialBlocks(txt, redacted)
					})
					c.attachSelectableSensitiveMenu(ocrCol)
				} else {
					ui.Text("尚未建立 OCR 文字索引；出于隐私脱敏原则，MCP 默认仅返回脱敏后的 OCR 文本而不下发原图。").
						Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				}
			})
		})
	})
}

func (c *controller) triggerDocOCR(docID string) {
	if c.deps.Service == nil || c.ocrBusyDocID.Peek() != "" {
		return
	}
	c.ocrBusyDocID.Set(docID)
	go func() {
		_, err := c.deps.Service.RunDocumentOCR(docID)
		c.post(func() {
			c.ocrBusyDocID.Set("")
			if err != nil {
				c.showToast("OCR 失败：" + err.Error())
			} else {
				c.showToast("文档 OCR 索引已完成")
			}
		})
	}()
}

func (c *controller) renderRedactedTextBody(
	d wd.Document,
	redMetaMemo *ui.Memo[struct {
		red    wd.RedactResult
		access wd.DirAccess
	}],
	redacted bool,
) {
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0)).Children(func() {
			contentCol := ui.Column().Selectable().Style(s.Padding(22, 28), s.Gap(12), s.AlignSelf(s.Stretch))
			contentCol.Children(func() {
				ui.Dynamic(func() {
					body := d.ExtractedText
					if redacted {
						body = redMetaMemo.Get().red.RedactedText
					}
					if strings.TrimSpace(body) == "" {
						ui.Text(firstNonEmptyStr(d.Excerpt, "该文档暂无可提取文本，点击右上角按钮用系统程序打开。")).
							Style(s.FontSize(13), s.TextColor(pal.inkMuted))
						return
					}
					c.renderEditorialBlocks(body, redacted)
				})
			})
			c.attachSelectableSensitiveMenu(contentCol)
		})

		if len(d.Outline) > 0 {
			ui.Show(c.showOutline, func() {
				c.renderOutlineRail(d.Outline, nil)
			})
		}
	})
}

func (c *controller) renderOutlineRail(outline []wd.OutlineItem, onJump func(title string)) {
	ui.Column().Style(
		s.Width(180), s.Height(s.Fill), s.Padding(16, 12), s.Gap(6),
		s.Background(pal.listBg), s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.border), s.NoShrink(true),
	).Children(func() {
		ui.Text("目录大纲").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Padding(0, 6, 2, 6))
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
				for i, item := range outline {
					item := item
					indent := float32(6 + min(max(item.Level-1, 0), 3)*10)
					attrs := []s.Attr{s.Padding(3, 6, 3, indent), s.Radius(4), s.AlignSelf(s.Stretch)}
					fg := pal.inkSecondary
					fw := s.Regular
					if i == 0 {
						attrs = append(attrs, s.Background(pal.selected), s.BorderWidth(0, 0, 0, 2), s.BorderColor(pal.accent))
						fg = pal.accentText
						fw = s.Semibold
					} else if onJump != nil {
						attrs = append(attrs, s.Hover(s.Background(pal.hover)))
					}
					if onJump != nil {
						attrs = append(attrs, s.Cursor(s.CursorPointer))
					}
					row := ui.Row().Style(attrs...)
					if onJump != nil {
						row.OnClick(func() { onJump(item.Title) })
					}
					row.Children(func() {
						ui.Text(item.Title).Style(s.FontSize(12), s.FontWeight(fw), s.TextColor(fg), s.NoWrap(true), s.Ellipsis("…"))
					})
				}
			})
		})
	})
}

// renderEditorialBlocks renders headings, fenced code blocks, blockquotes,
// bullet items, Markdown pipe tables, and paragraphs, with interactive clickable
// token chips & inspection card in Redacted View.
func (c *controller) renderEditorialBlocks(body string, redacted bool) {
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
				codeText := strings.Join(codeLines, "\n")
				ui.Column().Style(
					s.Padding(10, 14), s.Radius(6),
					s.Background(pal.chrome), s.BorderWidth(1), s.BorderColor(pal.border),
					s.AlignSelf(s.Stretch), s.Margin(2, 0),
				).Children(func() {
					ui.Text(codeText).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.LineHeight(1.55), s.TextColor(pal.inkPrimary))
				})
			}
			continue
		}

		if strings.HasPrefix(line, "> ") {
			quote := strings.TrimSpace(strings.TrimPrefix(line, "> "))
			ui.Row().Style(
				s.Padding(6, 12), s.Margin(2, 0),
				s.BorderWidth(0, 0, 0, 3), s.BorderColor(pal.accent),
				s.Background(pal.listBg), s.Radius(4), s.AlignSelf(s.Stretch),
			).Children(func() {
				if redacted && strings.Contains(quote, "⟪") {
					c.renderRedactedLineWithTokens(quote)
				} else {
					ui.Text(quote).Style(s.FontSize(13), s.LineHeight(1.6), s.TextColor(pal.inkSecondary))
				}
			})
			i++
			continue
		}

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
				ui.Text(heading).Style(s.FontSize(fs), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Padding(6, 0, 2, 0))
				i++
				continue
			}
		}

		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			indentSpaces := len(rawLine) - len(strings.TrimLeft(rawLine, " \t"))
			padLeft := float32(4 + min(indentSpaces/2, 4)*14)
			itemText := strings.TrimSpace(line[2:])
			ui.Row().Style(s.Gap(7), s.Padding(1, 0, 1, padLeft), s.Align(s.Start), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("•").Style(s.FontSize(14), s.LineHeight(1.6), s.TextColor(pal.accent), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					if redacted && strings.Contains(itemText, "⟪") {
						c.renderRedactedLineWithTokens(itemText)
					} else {
						ui.Text(itemText).Style(s.FontSize(14), s.LineHeight(1.65), s.TextColor(pal.inkPrimary))
					}
				})
			})
			i++
			continue
		}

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
				c.renderEditorialTable(tableRows, redacted)
			}
			continue
		}

		if redacted && strings.Contains(line, "⟪") {
			c.renderRedactedLineWithTokens(line)
		} else {
			ui.Text(line).Style(s.FontSize(14), s.LineHeight(1.65), s.TextColor(pal.inkPrimary))
		}
		i++
	}
	if len(lines) > maxLines {
		ui.Text(fmt.Sprintf("… 已展示前 %d 行，点击右上角按钮查看完整文档", maxLines)).Style(s.FontSize(12), s.TextColor(pal.inkMuted))
	}
}

func (c *controller) renderEditorialTable(rows [][]string, redacted bool) {
	ui.Column().Style(
		s.Radius(6), s.BorderWidth(1), s.BorderColor(pal.border), s.AlignSelf(s.Stretch), s.Margin(4, 0),
	).Children(func() {
		for rIdx, row := range rows {
			if rIdx >= 40 {
				break
			}
			bg := pal.canvas
			if rIdx == 0 {
				bg = pal.chrome
			}
			ui.Row().Style(
				s.Padding(8, 12), s.Gap(12), s.Align(s.Center),
				s.Background(bg), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
			).Children(func() {
				for _, cell := range row {
					if redacted && strings.Contains(cell, "⟪") {
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							c.renderRedactedLineWithTokens(cell)
						})
					} else {
						fw := s.Regular
						fg := pal.inkPrimary
						if rIdx == 0 {
							fw = s.Semibold
							fg = pal.inkSecondary
						}
						ui.Text(cell).Style(s.FontSize(13), s.FontWeight(fw), s.TextColor(fg), s.Grow(1), s.MinWidth(0))
					}
				}
			})
		}
	})
}

func (c *controller) renderRedactedLineWithTokens(line string) {
	segs := splitTokenSegments(line)
	lineTokens := make(map[string]bool)
	for _, seg := range segs {
		if seg.isToken {
			lineTokens[seg.text] = true
		}
	}

	ui.Column().Style(s.AlignSelf(s.Stretch)).Children(func() {
		ui.Row().Style(s.Gap(4), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
			for _, seg := range segs {
				seg := seg
				if !seg.isToken {
					if seg.text != "" {
						ui.Text(seg.text).Style(s.FontSize(14), s.LineHeight(1.65), s.TextColor(pal.inkPrimary))
					}
					continue
				}
				entry, ok := c.deps.Service.LookupToken(seg.text)
				isSecret := (ok && (!entry.Rehydratable || entry.Category == wd.CatSecret)) || strings.HasPrefix(seg.text, "⟪SECRET_")
				_, _, dotColor := categoryBadgeStyle(entry.Category)

				ui.Row().Style(
					s.Height(22), s.Padding(0, 7), s.Gap(5), s.Radius(4),
					s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr {
						if isSecret {
							return s.Of(s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder))
						}
						if c.inspectedToken.Get() == seg.text {
							return s.Of(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accent))
						}
						return s.Of(s.Background(pal.subtle), s.BorderWidth(1), s.BorderColor(pal.borderStrong))
					}),
				).OnClick(func() {
					if !c.hoverRevealOrig.Peek() {
						return
					}
					if c.inspectedToken.Peek() == seg.text {
						c.inspectedToken.Set("")
					} else {
						c.inspectedToken.Set(seg.text)
					}
				}).Children(func() {
					if isSecret {
						ui.Icon(lucide.Lock()).Style(s.Width(10), s.Height(10), s.TextColor(pal.crimson))
						ui.Text(seg.text).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
						ui.Text("不可还原").Style(s.FontSize(10), s.TextColor(pal.crimson), s.NoWrap(true))
					} else {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(dotColor))
						ui.Text(seg.text).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
					}
				})
			}
		})

		// Inline floating token inspection card
		matchedTok := ui.NewMemo(func() string {
			if !c.hoverRevealOrig.Get() {
				return ""
			}
			tok := c.inspectedToken.Get()
			if tok != "" && lineTokens[tok] {
				return tok
			}
			return ""
		})
		ui.DynamicOn(matchedTok.Get, func(tok string) {
			if tok == "" || c.deps.Service == nil {
				return
			}
			entry, ok := c.deps.Service.LookupToken(tok)
			if !ok {
				return
			}
			ui.Column().Style(
				s.Margin(4, 0, 6, 0), s.Padding(10, 14), s.Gap(5), s.MaxWidth(360),
				s.Radius(7), s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
				s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(15, 23, 42, 0.10)}),
			).Children(func() {
				ui.Row().Style(
					s.Gap(6), s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.Padding(0, 0, 6, 0),
				).Children(func() {
					ui.Text(entry.Token).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
					ui.Text("· 全局词典 · "+wd.CategoryDisplayName(entry.Category)).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true))
				})
				ui.Text("真实明文："+entry.Plaintext).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
				strat := "整文件覆盖自动还原"
				if !entry.Rehydratable || entry.Category == wd.CatSecret {
					strat = "高危密钥 · 仅脱敏禁止还原"
				}
				ui.Text("覆盖策略："+strat).Style(s.FontSize(12), s.TextColor(pal.inkSecondary))
				ui.Row().Style(s.Justify(s.End), s.Margin(2, 0, 0, 0)).Children(func() {
					ui.Row().Style(
						s.Padding(2, 6), s.Radius(4), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.accentBg)),
					).OnClick(func() {
						c.dictSearch.Set(entry.Plaintext)
						c.openSettings(settingsTabDict)
					}).Children(func() {
						ui.Text("编辑词条 →").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})
			})
		})
	})
}

func (c *controller) renderPreviewFooter(
	selectedDocMemo *ui.Memo[docSelectionState],
	redMetaMemo *ui.Memo[struct {
		red    wd.RedactResult
		access wd.DirAccess
	}],
	statsMemo *ui.Memo[wd.ServiceStats],
) {
	ui.Row().Style(
		s.Height(36), s.Padding(0, 16), s.Gap(8),
		s.Align(s.Center), s.Background(pal.chrome),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true),
	).Children(func() {
		// Tags list
		tagsMemo := ui.NewMemoFunc(func() []string {
			return selectedDocMemo.Get().doc.Tags
		}, nil)
		ui.For(tagsMemo, func(t string) string { return t }, func(tag string) {
			ui.Row().Style(
				s.Height(22), s.Padding(0, 7), s.Radius(4),
				s.Background(pal.subtle), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).OnClick(func() {
				c.activeTag.Set(tag)
			}).Children(func() {
				ui.Text("#"+tag).Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
			})
		})

		ui.Show(c.tagInputOpen, func() {
			ui.TextInput(c.tagDraft).
				Placeholder("输入标签后回车").
				OnSubmit(func() {
					t := strings.TrimSpace(c.tagDraft.Peek())
					if t != "" {
						d := selectedDocMemo.Peek().doc
						next := append(append([]string(nil), d.Tags...), t)
						_, _ = c.deps.Service.UpdateMetadata(d.ID, next, nil)
					}
					c.tagDraft.Set("")
					c.tagInputOpen.Set(false)
				}).
				AutoFocus().
				Style(s.Width(116), s.Height(24))
		}, func() {
			ui.Row().Style(
				s.Height(22), s.Padding(0, 7), s.Radius(4),
				s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
				s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.subtle)),
			).OnClick(func() {
				c.tagInputOpen.Set(true)
			}).Children(func() {
				ui.Text("+ 添加标签").Style(s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
			})
		})

		ui.Box().Style(s.Width(1), s.Height(14), s.Background(pal.border))

		ui.Show(c.noteEditOpen, func() {
			ui.TextInput(c.noteDraft).
				Placeholder("输入文档备注后回车保存").
				OnSubmit(func() {
					d := selectedDocMemo.Peek().doc
					v := c.noteDraft.Peek()
					_, _ = c.deps.Service.UpdateMetadata(d.ID, nil, &v)
					c.noteEditOpen.Set(false)
					c.showToast("已保存备注")
				}).
				AutoFocus().
				Style(s.Width(200), s.Height(24))
		}, func() {
			ui.Row().Style(
				s.Padding(2, 6), s.Radius(4), s.Cursor(s.CursorPointer), s.Grow(1), s.MinWidth(0),
				s.Hover(s.Background(pal.hover)),
			).OnClick(func() {
				c.noteDraft.Set(selectedDocMemo.Peek().doc.Note)
				c.noteEditOpen.Set(true)
			}).Children(func() {
				ui.Text(func() string {
					note := selectedDocMemo.Get().doc.Note
					if note == "" {
						return "备注：点击添加"
					}
					return "备注：" + note
				}).Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
		})

		ui.Text(func() string {
			d := selectedDocMemo.Get().doc
			hitCount := redMetaMemo.Get().red.HitCount
			dictCount := statsMemo.Get().DictionaryCount
			return fmt.Sprintf("全局词典 %d 条 · 命中 %d 处 · MCP 读取 %d 次", dictCount, hitCount, d.MCPReadCount)
		}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.NoShrink(true))
	})
}

type tokenSegment struct {
	text    string
	isToken bool
}

func splitTokenSegments(str string) []tokenSegment {
	var out []tokenSegment
	for len(str) > 0 {
		start := strings.Index(str, "⟪")
		if start < 0 {
			out = append(out, tokenSegment{text: str})
			break
		}
		if start > 0 {
			out = append(out, tokenSegment{text: str[:start]})
		}
		end := strings.Index(str[start:], "⟫")
		if end < 0 {
			out = append(out, tokenSegment{text: str[start:]})
			break
		}
		tokEnd := start + end + len("⟫")
		out = append(out, tokenSegment{text: str[start:tokEnd], isToken: true})
		str = str[tokEnd:]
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
	for _, cell := range cells {
		cleaned := strings.Trim(strings.TrimSpace(cell), ":-")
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
