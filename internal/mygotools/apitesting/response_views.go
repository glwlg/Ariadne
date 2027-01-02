package apitestingui

import (
	"fmt"
	"strings"

	"fancun/internal/apitesting"
	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func (w *workbench) renderResponsePane() {
	elapsedMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res != nil {
			return fmt.Sprintf("%d ms", res.DurationMs)
		}
		return "0 ms"
	})
	sizeMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res != nil {
			return mygoui.FormatBytes(int64(res.BodySize))
		}
		return "0 B"
	})
	hasRespMemo := ui.NewMemo(func() bool {
		return w.activeRespSig.Get() != nil
	})
	noRespMemo := ui.NewMemo(func() bool {
		return w.activeRespSig.Get() == nil
	})
	canFormatRespMemo := ui.NewMemo(func() bool {
		res := w.activeRespSig.Get()
		return res != nil && !res.Streaming && mygoui.LooksLikeJSON(res.Body)
	})

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.Background(s.Palette.Background),
		s.Overflow(s.Clip),
	).Children(func() {
		// Response Status Strip
		ui.Row().Style(
			s.Padding(8, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				res := w.activeRespSig.Get()
				running := w.runningReqSig.Get()
				label, color := responseStatusSummary(res, running)
				mygoui.Tag(label, color)
			})
			ui.Text(elapsedMemo).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.NoWrap(true))
			ui.Text(sizeMemo).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.NoWrap(true))
			ui.Box().Style(s.Grow(1), s.MinWidth(0))

			ui.Show(canFormatRespMemo, func() {
				mygoui.Button("格式化", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: w.formatResponseJSONUI,
				})
				mygoui.Button("压缩", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					OnClick: w.minifyResponseJSONUI,
				})
			})
			ui.Show(hasRespMemo, func() {
				mygoui.Button("查找", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Search(),
					OnClick: func() {
						w.respBodyState.Run(editor.Find)
					},
				})
				mygoui.Button("保存响应", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Download(),
					OnClick: w.saveResponseToFile,
				})
				mygoui.Button("复制", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: w.copyResponseBody,
				})
			})
			smallReactiveButton(ui.NewMemo(func() string { return "清空" }), noRespMemo, w.clearResponseUI)
		})

		mygoui.DividerH()

		// Response Tabs
		ui.Row().Style(
			s.Padding(6, 10),
			s.Background(s.Palette.Surface),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
			s.Overflow(s.ScrollX),
		).Children(func() {
			ui.Tabs(w.respTabSig, "响应体", "响应头", "耗时分析", "已发送", "断言", "SSE 流", "批量结果")
		})

		mygoui.DividerH()

		// Active Response Tab Content
		ui.Column().Style(
			s.Padding(12),
			s.Gap(10),
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.DynamicOn(w.respTabSig.Get, func(tab int) {
				switch tab {
				case respTabBody:
					w.renderResponseBodyTab()
				case respTabHeaders:
					w.renderResponseHeadersTab()
				case respTabTiming:
					w.renderResponseTimingTab()
				case respTabSent:
					w.renderResponseSentTab()
				case respTabAssertions:
					w.renderResponseAssertionsTab()
				case respTabSSE:
					w.renderSSEStreamTab()
				case respTabRunner:
					w.renderResponseRunnerTab()
				}
			})
		})
	})
}

func (w *workbench) renderResponseBodyTab() {
	noticeKindMemo := ui.NewMemo(func() int {
		res := w.activeRespSig.Get()
		if res == nil {
			return 0
		}
		if strings.TrimSpace(res.Error) != "" || res.Failed > 0 {
			return 2 // error
		}
		if len(res.MissingVariables) > 0 || len(res.AssertionResults) > 0 {
			return 1 // warning/info
		}
		return 0
	})
	noticeTextMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return ""
		}
		var notices []string
		if strings.TrimSpace(res.Error) != "" {
			notices = append(notices, "错误："+strings.TrimSpace(res.Error))
		}
		if len(res.MissingVariables) > 0 {
			notices = append(notices, "未定义变量："+strings.Join(res.MissingVariables, ", "))
		}
		if len(res.AssertionResults) > 0 {
			notices = append(notices, fmt.Sprintf("断言：%d/%d 通过", res.Passed, len(res.AssertionResults)))
		}
		return strings.Join(notices, " · ")
	})

	bodyModeKindMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return "editor"
		}
		if res.Streaming {
			return "sse"
		}
		if isSVGResponse(res) {
			return "svg"
		}
		if isImageResponse(res) && w.respImageSig.Get() != nil {
			return "image"
		}
		if isOpaqueBinaryResponse(res) {
			return "binary"
		}
		return "editor"
	})

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		// Notice banner
		ui.DynamicOn(noticeKindMemo.Get, func(kind int) {
			if kind == 0 {
				return
			}
			alertKind := mygoui.AlertWarning
			if kind == 2 {
				alertKind = mygoui.AlertError
			}
			bg := s.LightDark(s.RGB(0xFF, 0xFB, 0xEB), s.RGB(0x2D, 0x23, 0x0E))
			bdr := s.LightDark(s.RGB(0xFD, 0xE6, 0x8A), s.RGB(0x85, 0x4D, 0x0E))
			fg := s.Palette.Warning
			if alertKind == mygoui.AlertError {
				bg = s.LightDark(s.RGB(0xFE, 0xF2, 0xF2), s.RGB(0x2E, 0x16, 0x16))
				bdr = s.LightDark(s.RGB(0xFE, 0xCA, 0xCA), s.RGB(0x99, 0x1B, 0x1B))
				fg = s.Palette.Danger
			}
			ui.Row().Style(
				s.Padding(8, 10),
				s.Radius(8),
				s.Background(bg),
				s.BorderWidth(1),
				s.BorderColor(bdr),
				s.AlignSelf(s.Stretch),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(noticeTextMemo).Style(s.FontSize(12), s.TextColor(fg), s.Grow(1), s.MinWidth(0))
			})
		})

		ui.DynamicOn(bodyModeKindMemo.Get, func(kind string) {
			switch kind {
			case "sse":
				w.renderSSEStreamTab()
			case "image":
				w.renderResponseImagePreview()
			case "svg":
				w.renderResponseSVGPreview()
			case "binary":
				w.renderResponseBinaryCard()
			default:
				ui.Box().Style(
					s.Width(s.Fill),
					s.Grow(1),
					s.MinHeight(0),
					s.Radius(8),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Background(s.Palette.Surface),
					s.Overflow(s.Clip),
				).Children(func() {
					editor.View(w.respBodyState).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			}
		})
	})
}

func (w *workbench) renderResponseImagePreview() {
	metaMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return ""
		}
		return fmt.Sprintf("图片预览 · %s · %s", parsedMediaType(res.ContentType), mygoui.FormatBytes(int64(res.BodySize)))
	})
	ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Gap(10),
		s.Padding(12),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Icon(lucide.FileImage()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Accent))
			ui.Text(metaMemo).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
			mygoui.Button("保存图片", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Download(),
				OnClick: w.saveResponseToFile,
			})
		})
		ui.Box().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(120),
			s.Padding(12),
			s.Radius(6),
			s.Background(s.Palette.Background),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Overflow(s.Clip),
		).Children(func() {
			ui.Image(w.respImageSig).Fit(ui.Contain).Label("响应图片预览").Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

func (w *workbench) renderResponseSVGPreview() {
	toggleLabelMemo := ui.NewMemo(func() string {
		if w.respSVGPreviewSig.Get() {
			return "查看源码 (XML)"
		}
		return "预览 SVG 图像"
	})
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			mygoui.Tag("image/svg+xml", mygoui.TagCyan, lucide.FileImage())
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			smallReactiveButton(toggleLabelMemo, nil, func() {
				w.respSVGPreviewSig.Set(!w.respSVGPreviewSig.Peek())
			})
			mygoui.Button("保存 SVG", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				Icon:    lucide.Download(),
				OnClick: w.saveResponseToFile,
			})
		})
		ui.Show(w.respSVGPreviewSig, func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(120),
				s.Padding(16),
				s.Radius(8),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				ui.Show(func() bool { return w.respImageSig.Get() != nil }, func() {
					ui.Image(w.respImageSig).Fit(ui.Contain).Label("SVG 预览").Style(s.Width(s.Fill), s.Height(s.Fill))
				}, func() {
					ui.Text("无法解析 SVG 预览，可切换至源码视图查看").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				})
			})
		}, func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
				s.Radius(8),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.Background(s.Palette.Surface),
				s.Overflow(s.Clip),
			).Children(func() {
				editor.View(w.respBodyState).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
	})
}

func (w *workbench) renderResponseBinaryCard() {
	infoMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return ""
		}
		return fmt.Sprintf("类型：%s · 大小：%s", firstNonEmpty(parsedMediaType(res.ContentType), "application/octet-stream"), mygoui.FormatBytes(int64(res.BodySize)))
	})
	mygoui.EmptyState(lucide.Binary(), "二进制响应内容", "", func() {
		ui.Column().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(infoMemo).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			mygoui.Button("保存响应文件", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeMiddle,
				Icon:    lucide.Download(),
				OnClick: w.saveResponseToFile,
			})
		})
	})
}

func (w *workbench) renderResponseHeadersTab() {
	headersMemo := ui.NewMemoFunc(func() []apitesting.Header {
		res := w.activeRespSig.Get()
		if res == nil {
			return nil
		}
		return res.Headers
	}, nil)
	hasHeadersMemo := ui.NewMemo(func() bool { return len(headersMemo.Get()) > 0 })
	countTextMemo := ui.NewMemo(func() string { return fmt.Sprintf("共 %d 项响应头", len(headersMemo.Get())) })

	ui.Show(hasHeadersMemo, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Text(countTextMemo).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
				mygoui.Button("复制全部", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: func() {
						res := w.activeRespSig.Peek()
						if res != nil && w.deps.CopyText != nil && w.deps.CopyText(FormatResponseHeaders(res.Headers)) {
							w.notifySuccess("已复制全部响应头")
						}
					},
				})
			})
			cols := []ui.TableColumn{
				{ID: "name", Title: "Header", Width: 180, MinWidth: 100},
				{ID: "val", Title: "Value", MinWidth: 160},
				{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
			}
			ui.Table(headersMemo, func(h apitesting.Header) string { return firstNonEmpty(h.ID, h.Name) }, cols, func(h apitesting.Header, col int) {
				switch col {
				case 0:
					ui.Text(h.Name).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
				case 1:
					ui.Text(h.Value).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
				case 2:
					mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
						Size:  mygoui.SizeSmall,
						Title: "复制值",
						OnClick: func() {
							if w.deps.CopyText != nil && w.deps.CopyText(h.Value) {
								w.notifySuccess("已复制 " + h.Name)
							}
						},
					})
				}
			}).RowHeight(32).Label("响应头表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		})
	}, func() {
		mygoui.EmptyState(lucide.FileJson(), "暂无响应头", "发送请求后将展示服务端返回的 HTTP 响应头", nil)
	})
}

type timingStage struct {
	Name   string
	Start  int64
	Length int64
	Color  s.Color
}

func computeTimingStages(tm *apitesting.ResponseTiming) ([]timingStage, int64) {
	if tm == nil {
		return nil, 0
	}
	total := tm.TotalMs
	if total <= 0 {
		total = tm.DNSMs + tm.ConnectMs + tm.TLSMs + tm.DownloadMs
		if tm.TTFBMs > total {
			total = tm.TTFBMs
		}
	}
	dns := max(int64(0), tm.DNSMs)
	conn := max(int64(0), tm.ConnectMs)
	tlsMs := max(int64(0), tm.TLSMs)
	ttfb := max(int64(0), tm.TTFBMs)
	download := max(int64(0), tm.DownloadMs)

	netPrep := dns + conn + tlsMs
	waitStart := netPrep
	waitLen := ttfb - netPrep
	if waitLen < 0 {
		waitStart = 0
		waitLen = ttfb
	}
	dlStart := ttfb
	if dlStart+download > total {
		total = dlStart + download
	}

	stages := []timingStage{
		{Name: "DNS 解析", Start: 0, Length: dns, Color: s.RGB(0x08, 0x91, 0xB2)},
		{Name: "TCP 连接", Start: dns, Length: conn, Color: s.RGB(0x25, 0x63, 0xEB)},
		{Name: "TLS 握手", Start: dns + conn, Length: tlsMs, Color: s.RGB(0x7C, 0x3A, 0xED)},
		{Name: "等待首字节 (TTFB)", Start: waitStart, Length: waitLen, Color: s.RGB(0x0F, 0x76, 0x6E)},
		{Name: "内容下载 (Download)", Start: dlStart, Length: download, Color: s.RGB(0xD9, 0x77, 0x06)},
	}
	return stages, total
}

func (w *workbench) renderResponseTimingTab() {
	hasTimingMemo := ui.NewMemo(func() bool {
		res := w.activeRespSig.Get()
		return res != nil && res.Timing != nil
	})

	ui.Show(hasTimingMemo, func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Dynamic(func() {
					res := w.activeRespSig.Get()
					if res == nil || res.Timing == nil {
						return
					}
					tm := res.Timing
					stages, total := computeTimingStages(tm)

					// KPI Cards
					ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch)).Children(func() {
						mygoui.StatCard("总耗时 (Total)", fmt.Sprintf("%d ms", tm.TotalMs))
						mygoui.StatCard("首字节 (TTFB)", fmt.Sprintf("%d ms", tm.TTFBMs))
						mygoui.StatCard("内容下载", fmt.Sprintf("%d ms", tm.DownloadMs))
					})

					// Waterfall Card
					mygoui.SectionCard("请求耗时瀑布图 (Timing Waterfall)", "各阶段毫秒数与时间线占比", func() {
						denom := float32(total)
						if denom <= 0 {
							denom = 1
						}
						for _, st := range stages {
							startFrac := float32(st.Start) / denom
							lenFrac := float32(st.Length) / denom
							if startFrac > 1 {
								startFrac = 1
							}
							if startFrac+lenFrac > 1 {
								lenFrac = 1 - startFrac
							}
							pct := float64(st.Length) * 100 / float64(denom)
							barColor := st.Color
							barStart := startFrac
							barLen := lenFrac

							ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.Padding(4, 0)).Children(func() {
								ui.Text(st.Name).Style(
									s.Width(136),
									s.NoShrink(true),
									s.FontSize(12),
									s.TextColor(s.Palette.TextMuted),
									s.NoWrap(true),
								)
								// Proportional waterfall bar track
								ui.Box().Style(
									s.Grow(1),
									s.MinWidth(80),
									s.Height(16),
									s.Radius(4),
									s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.07))),
									s.Overflow(s.Clip),
								).Draw(func(p *ui.Painter, r ui.Rect) {
									if r.W <= 0 || r.H <= 0 {
										return
									}
									x := r.X + r.W*barStart
									bw := r.W * barLen
									if bw < 3 {
										bw = 3
									}
									if x+bw > r.X+r.W {
										x = r.X + r.W - bw
									}
									p.Fill(ui.Rect{X: x, Y: r.Y + 2, W: bw, H: r.H - 4}, barColor, 3)
								})
								ui.Text(fmt.Sprintf("%d ms (%.0f%%)", st.Length, pct)).Style(
									s.Width(86),
									s.NoShrink(true),
									s.Font(mygoui.MonoFont),
									s.FontSize(11.5),
									s.TextColor(s.Palette.Text),
									s.NoWrap(true),
								)
							})
						}
					})
				})
			})
		})
	}, func() {
		mygoui.EmptyState(lucide.Timer(), "暂无耗时数据", "发送 HTTP 请求后将展示 DNS、TCP、TLS、TTFB 与下载瀑布图", nil)
	})
}

func (w *workbench) renderResponseSentTab() {
	hasRespMemo := ui.NewMemo(func() bool { return w.activeRespSig.Get() != nil })
	sentHeadersMemo := ui.NewMemoFunc(func() []apitesting.Header {
		res := w.activeRespSig.Get()
		if res == nil {
			return nil
		}
		return res.SentHeaders
	}, nil)
	sentURLMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return ""
		}
		return res.RequestURL
	})
	sentBodyMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil || res.SentBody == "" {
			return "(无请求体)"
		}
		return res.SentBody
	})

	ui.Show(hasRespMemo, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(10)).Children(func() {
			// Resolved Method + URL bar
			ui.Row().Style(
				s.Padding(8, 10),
				s.Gap(8),
				s.Align(s.Center),
				s.Radius(8),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
				s.AlignSelf(s.Stretch),
				s.NoShrink(true),
			).Children(func() {
				ui.Dynamic(func() {
					res := w.activeRespSig.Get()
					if res == nil {
						return
					}
					mygoui.Tag(normalizeMethod(res.Method), methodTagColor(res.Method))
				})
				ui.Text(sentURLMemo).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(12),
					s.TextColor(s.Palette.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.NoWrap(true),
					s.Ellipsis("…"),
				)
				mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
					Size:  mygoui.SizeSmall,
					Title: "复制实际请求地址",
					OnClick: func() {
						if u := sentURLMemo.Peek(); u != "" && w.deps.CopyText != nil && w.deps.CopyText(u) {
							w.notifySuccess("已复制实际请求 URL")
						}
					},
				})
			})

			// Sent Headers Table
			ui.Text("实际发送请求头 (Sent Headers)").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			cols := []ui.TableColumn{
				{ID: "name", Title: "Header", Width: 170, MinWidth: 100},
				{ID: "val", Title: "Value", MinWidth: 160},
				{ID: "act", Title: "", Width: 36, Fixed: true, Align: s.Center},
			}
			ui.Table(sentHeadersMemo, func(h apitesting.Header) string { return firstNonEmpty(h.ID, h.Name) }, cols, func(h apitesting.Header, col int) {
				switch col {
				case 0:
					ui.Text(h.Name).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
				case 1:
					ui.Text(h.Value).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
				case 2:
					mygoui.ActionIcon(lucide.Copy(), mygoui.ActionIconProps{
						Size:  mygoui.SizeSmall,
						Title: "复制请求头值",
						OnClick: func() {
							if w.deps.CopyText != nil && w.deps.CopyText(h.Value) {
								w.notifySuccess("已复制 " + h.Name)
							}
						},
					})
				}
			}).RowHeight(30).Label("已发送请求头表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(110))

			// Sent Body
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
				ui.Text("实际发送请求体 (Sent Body)").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0))
				mygoui.Button("复制 Body", mygoui.ButtonProps{
					Variant: mygoui.BtnText,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.Copy(),
					OnClick: func() {
						res := w.activeRespSig.Peek()
						if res != nil && res.SentBody != "" && w.deps.CopyText != nil && w.deps.CopyText(res.SentBody) {
							w.notifySuccess("已复制已发送请求体")
						}
					},
				})
			})
			ui.ScrollView().Style(
				s.Width(s.Fill),
				s.Height(140),
				s.NoShrink(true),
				s.Padding(10, 12),
				s.Radius(8),
				s.Background(s.Palette.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Text(sentBodyMemo).Style(
					s.Font(mygoui.MonoFont),
					s.FontSize(12),
					s.TextColor(s.Palette.Text),
					s.AlignSelf(s.Stretch),
				)
			})
		})
	}, func() {
		mygoui.EmptyState(lucide.Send(), "暂无已发送请求详情", "发送请求后可在此核对变量替换后的完整 URL、实际请求头与请求体", nil)
	})
}

func (w *workbench) renderResponseAssertionsTab() {
	assertsMemo := ui.NewMemoFunc(func() []apitesting.AssertionResult {
		res := w.activeRespSig.Get()
		if res == nil {
			return nil
		}
		return res.AssertionResults
	}, nil)
	extractsMemo := ui.NewMemoFunc(func() []apitesting.ExtractedVariable {
		res := w.activeRespSig.Get()
		if res == nil {
			return nil
		}
		return res.ExtractedVariables
	}, nil)
	hasAnyMemo := ui.NewMemo(func() bool {
		return len(assertsMemo.Get()) > 0 || len(extractsMemo.Get()) > 0
	})
	summaryMemo := ui.NewMemo(func() string {
		res := w.activeRespSig.Get()
		if res == nil {
			return ""
		}
		return fmt.Sprintf("断言结果 (%d/%d 通过)", res.Passed, len(res.AssertionResults))
	})

	ui.Show(hasAnyMemo, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(10)).Children(func() {
			ui.Show(func() bool { return len(assertsMemo.Get()) > 0 }, func() {
				ui.Text(summaryMemo).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoShrink(true))
				cols := []ui.TableColumn{
					{ID: "st", Title: "结果", Width: 66, Fixed: true, Align: s.Center},
					{ID: "rule", Title: "规则", MinWidth: 140},
					{ID: "actual", Title: "实际值", MinWidth: 100},
					{ID: "msg", Title: "说明", Width: 110, MinWidth: 80},
				}
				ui.Table(assertsMemo, func(a apitesting.AssertionResult) string {
					return firstNonEmpty(a.ID, a.Kind+":"+a.Target+":"+a.Operator)
				}, cols, func(ar apitesting.AssertionResult, col int) {
					switch col {
					case 0:
						if ar.Passed {
							mygoui.Tag("通过", mygoui.TagSuccess)
						} else {
							mygoui.Tag("失败", mygoui.TagError)
						}
					case 1:
						desc := mygoui.SingleLineText(strings.TrimSpace(strings.Join([]string{ar.Kind, ar.Target, ar.Operator, ar.Expected}, " ")))
						ui.Text(desc).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.Text), s.NoWrap(true), s.Ellipsis("…"))
					case 2:
						ui.Text(mygoui.SingleLineText(ar.Actual)).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
					case 3:
						ui.Text(mygoui.SingleLineText(ar.Message)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
					}
				}).RowHeight(32).Label("断言结果表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120))
			})

			ui.Show(func() bool { return len(extractsMemo.Get()) > 0 }, func() {
				ui.Text("已提取变量").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoShrink(true))
				cols := []ui.TableColumn{
					{ID: "sc", Title: "作用域", Width: 76, Fixed: true},
					{ID: "name", Title: "变量名", Width: 120, MinWidth: 80},
					{ID: "val", Title: "提取值 / 结果", MinWidth: 140},
				}
				ui.Table(extractsMemo, func(ev apitesting.ExtractedVariable) string { return ev.Scope + ":" + ev.Name }, cols, func(ev apitesting.ExtractedVariable, col int) {
					switch col {
					case 0:
						tc := mygoui.TagSuccess
						if !ev.OK {
							tc = mygoui.TagError
						}
						mygoui.Tag(firstNonEmpty(ev.Scope, "env"), tc)
					case 1:
						ui.Text(ev.Name).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
					case 2:
						ui.Text(firstNonEmpty(ev.Value, ev.Message)).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
					}
				}).RowHeight(32).Label("提取变量表").Style(s.Width(s.Fill), s.Height(140), s.NoShrink(true))
			})
		})
	}, func() {
		mygoui.EmptyState(lucide.CheckCircle2(), "暂无断言结果", "在中间「断言」标签页添加断言规则并发送请求即可验证响应", nil)
	})
}

func (w *workbench) renderResponseRunnerTab() {
	summaryMemo := ui.NewMemo(func() string {
		return FormatRunnerSummary(w.runnerResultSig.Get(), w.runningCollectionSig.Get())
	})
	itemsMemo := ui.NewMemoFunc(func() []apitesting.CollectionRunItem {
		res := w.runnerResultSig.Get()
		if res == nil {
			return nil
		}
		return res.Items
	}, nil)
	hasItemsMemo := ui.NewMemo(func() bool { return len(itemsMemo.Get()) > 0 })

	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(10)).Children(func() {
		// Summary + Spinner + Cancel Button Bar
		ui.Row().Style(
			s.Padding(10, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Radius(8),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.AlignSelf(s.Stretch),
			s.NoShrink(true),
		).Children(func() {
			ui.Show(w.runningCollectionSig, func() {
				mygoui.Spinner(16, s.Palette.Accent)
			})
			ui.Text(summaryMemo).Style(
				s.FontSize(12.5),
				s.FontWeight(s.Semibold),
				s.TextColor(s.Palette.Text),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
				s.Ellipsis("…"),
			)
			ui.Show(w.runningCollectionSig, func() {
				mygoui.Button("取消批量运行", mygoui.ButtonProps{
					Variant: mygoui.BtnDanger,
					Size:    mygoui.SizeSmall,
					Icon:    lucide.StopCircle(),
					OnClick: w.cancelCollectionBatch,
				})
			})
		})

		ui.Show(hasItemsMemo, func() {
			cols := []ui.TableColumn{
				{ID: "st", Title: "结果", Width: 66, Fixed: true, Align: s.Center},
				{ID: "method", Title: "方法", Width: 72, Fixed: true},
				{ID: "name", Title: "请求名称", MinWidth: 130},
				{ID: "code", Title: "状态 / 断言", Width: 120, MinWidth: 90},
				{ID: "ms", Title: "耗时", Width: 72, Fixed: true, Align: s.End},
			}
			ui.Table(itemsMemo, func(it apitesting.CollectionRunItem) string { return it.RequestID }, cols, func(it apitesting.CollectionRunItem, col int) {
				switch col {
				case 0:
					if it.OK {
						mygoui.Tag("通过", mygoui.TagSuccess)
					} else {
						mygoui.Tag("失败", mygoui.TagError)
					}
				case 1:
					m := normalizeMethod(it.Method)
					mygoui.Tag(m, methodTagColor(m))
				case 2:
					ui.Text(mygoui.SingleLineText(firstNonEmpty(it.Name, it.RequestURL, "未命名请求"))).Style(
						s.FontSize(12.5),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
						s.Ellipsis("…"),
					)
				case 3:
					detail := fmt.Sprintf("%d", it.StatusCode)
					if it.Error != "" {
						detail = it.Error
					} else if it.Passed+it.Failed > 0 {
						detail = fmt.Sprintf("%d · 断言 %d/%d", it.StatusCode, it.Passed, it.Passed+it.Failed)
					}
					ui.Text(mygoui.SingleLineText(detail)).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true), s.Ellipsis("…"))
				case 4:
					ui.Text(fmt.Sprintf("%d ms", it.DurationMs)).Style(s.Font(mygoui.MonoFont), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))
				}
			}).
				RowHeight(34).
				Select(w.selectedRunnerReqIDSig).
				OnChange(func() {
					if id := w.selectedRunnerReqIDSig.Peek(); id != "" {
						w.selectRequestUI(id)
					}
				}).
				Label("批量运行结果表").
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
		}, func() {
			mygoui.EmptyState(lucide.Play(), "暂无批量运行结果", "点击左侧「批量运行」按顺序执行当前集合中的所有请求", nil)
		})
	})
}
