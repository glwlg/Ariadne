package workdocsui

import (
	"fmt"
	"math"
	"strings"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *controller) openSmartScanForDoc(d wd.Document) {
	if c.deps.Service == nil {
		return
	}
	if d.CloudOnly {
		c.showToast("纯云端文件请先同步到本地后再扫描")
		return
	}
	c.mu.Lock()
	c.modelScanDocID = d.ID
	c.modelScanRawText = ""
	c.mu.Unlock()

	c.modelScanTitle.Set(d.Name)
	c.modelScanErr.Set("")
	c.modelScanFindings.Set(nil)
	c.modelScanSelected.Clear()
	c.modelScanCats.Set(map[int]wd.RedactionCategory{})
	c.modelScanAutoRun.Set(false)
	c.modelScanModalOpen.Set(true)

	if c.deps.Service.LocalModelStatus().Ready {
		c.runSmartScanAsync()
	}
}

func (c *controller) openSmartScanForText(title, text string) {
	if c.deps.Service == nil {
		return
	}
	c.mu.Lock()
	c.modelScanDocID = ""
	c.modelScanRawText = text
	c.mu.Unlock()

	c.modelScanTitle.Set(title)
	c.modelScanErr.Set("")
	c.modelScanFindings.Set(nil)
	c.modelScanSelected.Clear()
	c.modelScanCats.Set(map[int]wd.RedactionCategory{})
	c.modelScanAutoRun.Set(false)
	c.modelScanModalOpen.Set(true)

	if c.deps.Service.LocalModelStatus().Ready {
		c.runSmartScanAsync()
	}
}

func (c *controller) closeModelScanModal() {
	c.modelScanModalOpen.Set(false)
	c.modelScanAutoRun.Set(false)
}

func (c *controller) runSmartScanAsync() {
	if c.deps.Service == nil || c.modelScanLoading.Peek() {
		return
	}
	c.mu.Lock()
	docID := c.modelScanDocID
	rawText := c.modelScanRawText
	c.modelScanGen++
	gen := c.modelScanGen
	c.mu.Unlock()

	c.modelScanLoading.Set(true)
	c.modelScanErr.Set("")
	c.modelScanAutoRun.Set(false)

	threshold := c.deps.Service.LocalModelConfig().Threshold
	go func() {
		var findings []wd.LocalModelFinding
		var err error
		if docID != "" {
			findings, err = c.deps.Service.ScanDocumentWithLocalModel(docID, threshold)
		} else {
			findings, err = c.deps.Service.ScanTextWithLocalModel(rawText, threshold)
		}

		c.post(func() {
			c.mu.Lock()
			stale := c.modelScanGen != gen
			c.mu.Unlock()
			if stale {
				return
			}
			c.modelScanLoading.Set(false)
			if err != nil {
				c.modelScanErr.Set(err.Error())
				c.modelScanFindings.Set(nil)
				c.modelScanSelected.Clear()
				c.modelScanCats.Set(map[int]wd.RedactionCategory{})
				return
			}
			c.modelScanErr.Set("")
			c.modelScanFindings.Set(findings)
			sel := make([]int, 0, len(findings))
			cats := make(map[int]wd.RedactionCategory, len(findings))
			for i, f := range findings {
				cats[i] = f.Category
				if !f.AlreadyInDict {
					sel = append(sel, i)
				}
			}
			c.modelScanSelected.Replace(sel...)
			c.modelScanCats.Set(cats)
		})
	}()
}

func (c *controller) pickAndImportLocalModelDir() {
	if c.deps.Service == nil {
		return
	}
	win := c.currentWindow()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else {
			paths, dErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    win,
				Title:     "选择本地 AstrLink Guard 模型目录（包含 model_int8.onnx）",
				Directory: true,
			})
			err = dErr
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		if impErr := c.deps.Service.ImportLocalModelDir(chosen); impErr != nil {
			c.showToast("导入模型失败：" + impErr.Error())
			return
		}
		c.showToast("已导入本地 AstrLink Guard 模型")
		c.post(func() {
			if c.modelScanModalOpen.Peek() && c.deps.Service.LocalModelStatus().Ready {
				c.runSmartScanAsync()
			}
		})
	}()
}

func cycleModelFindingCategory(cur wd.RedactionCategory) wd.RedactionCategory {
	order := []wd.RedactionCategory{wd.CatPerson, wd.CatOrg, wd.CatTerm, wd.CatHost, wd.CatSecret}
	for i, v := range order {
		if v == cur {
			return order[(i+1)%len(order)]
		}
	}
	return wd.CatTerm
}

func (c *controller) renderModelScanModal() {
	if c.deps.Service == nil {
		return
	}
	ui.Dialog(c.modelScanModalOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(680),
			s.MaxHeight(600),
			s.Padding(0),
			s.Gap(0),
			s.Radius(10),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(28, 25, 23, 0.24)}),
			s.Overflow(s.Clip),
		)

		statusMemo := ui.NewMemoFunc(func() wd.LocalModelStatus {
			_ = c.svcRev.Get()
			return c.deps.Service.LocalModelStatus()
		}, nil)

		cfgMemo := ui.NewMemoFunc(func() wd.LocalModelConfig {
			_ = c.svcRev.Get()
			return c.deps.Service.LocalModelConfig()
		}, nil)

		// Auto-run scan once model finishes downloading without writing signals during render.
		ui.Watch(func() bool {
			st := statusMemo.Get()
			return c.modelScanAutoRun.Get() && st.Ready && !st.Downloading && !c.modelScanLoading.Get()
		}, func(shouldRun, _ bool) {
			if shouldRun {
				c.runSmartScanAsync()
			}
		})

		// Header
		ui.Row().Style(
			s.Padding(14, 18, 12, 18), s.Gap(10), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(
				s.Width(28), s.Height(28), s.Radius(7),
				s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Sparkles()).Style(s.Width(14), s.Height(14), s.TextColor(pal.amber))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text("本地模型智能发现敏感词").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				ui.Text(func() string {
					return fmt.Sprintf("扫描目标：%s · AstrLink Guard 离线推理", c.modelScanTitle.Get())
				}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
			})
			ui.ButtonBase().Style(
				s.Width(26), s.Height(26), s.Radius(5),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(c.closeModelScanModal).Children(func() {
				ui.Icon(lucide.X()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary))
			})
		})

		// Threshold quick-selector bar (when model is ready)
		ui.Show(func() bool { return statusMemo.Get().Ready }, func() {
			ui.Row().Style(
				s.Padding(8, 18), s.Gap(6), s.Align(s.Center), s.Wrap(true),
				s.Background(pal.chrome), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border),
				s.NoShrink(true), s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Text("置信度阈值：").Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
				for _, th := range []float64{0.65, 0.75, 0.80, 0.85, 0.90} {
					th := th
					lbl := fmt.Sprintf("%.2f", th)
					if math.Abs(th-0.80) < 0.001 {
						lbl = "0.80 推荐"
					}
					chipPill(lbl, func() bool {
						return math.Abs(cfgMemo.Get().Threshold-th) < 0.015
					}, func() {
						cfg := c.deps.Service.LocalModelConfig()
						cfg.Threshold = th
						_ = c.deps.Service.UpdateLocalModelConfig(cfg)
						c.runSmartScanAsync()
					})
				}
				ui.Box().Style(s.Grow(1), s.MinWidth(8))
				wdButton("重新扫描", false, c.runSmartScanAsync, s.Height(24))
			})
		})

		// Body state router
		bodyStateMemo := ui.NewMemoFunc(func() string {
			st := statusMemo.Get()
			if !st.Ready {
				return "not_ready"
			}
			if c.modelScanLoading.Get() {
				return "loading"
			}
			if c.modelScanErr.Get() != "" {
				return "error"
			}
			if len(c.modelScanFindings.Get()) == 0 {
				return "empty"
			}
			return "results"
		}, nil)

		ui.Column().Style(s.Grow(1), s.MinHeight(240), s.AlignSelf(s.Stretch)).Children(func() {
			ui.DynamicOn(bodyStateMemo.Get, func(state string) {
				switch state {
				case "not_ready":
					ui.Column().Style(
						s.Padding(28, 28), s.Gap(12), s.Align(s.Center), s.Justify(s.Center),
						s.Grow(1), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Icon(lucide.Cpu()).Style(s.Width(30), s.Height(30), s.TextColor(pal.amber))
						ui.Text("尚未安装本地脱敏模型 AstrLink Guard").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
						ui.Text("约 39 MB（Apache-2.0 开源 INT8 量化模型），完全在本机 CPU 离线运行。可自动捕获未收录词典的人名、密码/密钥、银行卡号、账号工号与物理地址。").
							Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.MaxWidth(480))
						ui.Dynamic(func() {
							st := statusMemo.Get()
							if st.Downloading {
								c.renderLocalModelProgressBlock(st, 420)
								return
							}
							if st.LastError != "" {
								ui.Text("上次失败："+st.LastError).Style(s.FontSize(11), s.TextColor(pal.crimson), s.MaxWidth(460))
							}
							ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
								wdButton("下载 AstrLink Guard (39 MB)", true, func() {
									c.modelScanAutoRun.Set(true)
									if err := c.deps.Service.DownloadLocalModel(); err != nil {
										c.showToast(err.Error())
									}
								})
								wdButton("导入本地模型目录…", false, c.pickAndImportLocalModelDir)
							})
						})
					})

				case "loading":
					ui.Column().Style(
						s.Padding(36, 24), s.Gap(10), s.Align(s.Center), s.Justify(s.Center),
						s.Grow(1), s.AlignSelf(s.Stretch),
					).Children(func() {
						mygoui.Spinner(24, pal.amber)
						ui.Text("正在用本地 AstrLink Guard 离线扫描文档…").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text("首次加载模型需约 1~2 秒，结果会自动缓存").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})

				case "error":
					ui.Column().Style(
						s.Padding(32, 24), s.Gap(10), s.Align(s.Center), s.Justify(s.Center),
						s.Grow(1), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Icon(lucide.AlertCircle()).Style(s.Width(26), s.Height(26), s.TextColor(pal.crimson))
						ui.Text(func() string {
							return "扫描失败：" + c.modelScanErr.Get()
						}).Style(s.FontSize(12), s.TextColor(pal.crimson), s.MaxWidth(500))
						wdButton("重试扫描", true, c.runSmartScanAsync)
					})

				case "empty":
					ui.Column().Style(
						s.Padding(36, 24), s.Gap(8), s.Align(s.Center), s.Justify(s.Center),
						s.Grow(1), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Icon(lucide.ShieldCheck()).Style(s.Width(28), s.Height(28), s.TextColor(pal.accent))
						ui.Text("未发现高于当前阈值的疑似敏感实体").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
						ui.Text("你可以调低上方置信度阈值（如 0.65 / 0.75）再次扫描，或在词典中手动录入专有组织/项目名。").
							Style(s.FontSize(12), s.TextColor(pal.inkMuted), s.MaxWidth(460))
					})

				default:
					// Summary & batch select bar
					ui.Row().Style(
						s.Padding(8, 18), s.Gap(8), s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text(func() string {
							list := c.modelScanFindings.Get()
							newCount := 0
							for _, f := range list {
								if !f.AlreadyInDict {
									newCount++
								}
							}
							summaryMsg := fmt.Sprintf("扫描完成：共发现 %d 项敏感实体（其中 %d 项尚未收录词典）", len(list), newCount)
							if cfgMemo.Get().Enabled {
								summaryMsg += " · 当前已开实时拦截，仅按需手动固化入库"
							}
							return summaryMsg
						}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0))

						ui.Row().Style(
							s.Padding(2, 7), s.Radius(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
							s.Hover(s.Background(pal.hover)),
						).OnClick(func() {
							list := c.modelScanFindings.Peek()
							sel := make([]int, 0, len(list))
							for i, f := range list {
								if !f.AlreadyInDict {
									sel = append(sel, i)
								}
							}
							c.modelScanSelected.Replace(sel...)
						}).Children(func() {
							ui.Text("全选未收录").Style(s.FontSize(11), s.TextColor(pal.accentText), s.NoWrap(true))
						})

						ui.Row().Style(
							s.Padding(2, 7), s.Radius(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
							s.Hover(s.Background(pal.hover)),
						).OnClick(func() {
							c.modelScanSelected.Clear()
						}).Children(func() {
							ui.Text("取消全选").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
						})
					})

					type indexedFinding struct {
						idx int
						f   wd.LocalModelFinding
					}
					indexedMemo := ui.NewMemoFunc(func() []indexedFinding {
						list := c.modelScanFindings.Get()
						out := make([]indexedFinding, len(list))
						for i, f := range list {
							out[i] = indexedFinding{idx: i, f: f}
						}
						return out
					}, nil)

					ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(s.Padding(8, 14), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
							ui.For(indexedMemo, func(it indexedFinding) int { return it.idx }, func(it indexedFinding) {
								idx := it.idx
								f := it.f
								ui.Row().Style(
									s.Padding(8, 10), s.Gap(10), s.Radius(6), s.Align(s.Center),
									s.BorderWidth(1), s.AlignSelf(s.Stretch),
									s.Dynamic(func() s.Attr {
										if c.modelScanSelected.Has(idx) {
											return s.Of(s.Background(pal.accentBg), s.BorderColor(pal.accentBorder))
										}
										return s.Of(s.Background(pal.canvas), s.BorderColor(pal.border))
									}),
								).Children(func() {
									ui.Row().Style(
										s.Width(16), s.Height(16), s.Radius(3),
										s.Align(s.Center), s.Justify(s.Center),
										s.BorderWidth(1), s.Cursor(s.CursorPointer), s.NoShrink(true),
										s.Dynamic(func() s.Attr {
											if c.modelScanSelected.Has(idx) {
												return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
											}
											return s.Of(s.Background(pal.canvas), s.BorderColor(pal.borderStrong))
										}),
									).OnClick(func() {
										c.modelScanSelected.Toggle(idx)
									}).Children(func() {
										ui.Show(func() bool { return c.modelScanSelected.Has(idx) }, func() {
											ui.Icon(lucide.Check()).Style(s.Width(10), s.Height(10), s.TextColor(pal.white))
										})
									})

									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
										ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
											ui.Text(f.Plaintext).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
											ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center)).Children(func() {
												ui.Text(f.LabelCN).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.NoWrap(true))
											})
											ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(4), s.Background(pal.amberBg), s.BorderWidth(1), s.BorderColor(pal.amberBorder), s.Align(s.Center)).Children(func() {
												ui.Text(fmt.Sprintf("%.0f%%", f.Score*100)).Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.amber), s.NoWrap(true))
											})
											ui.Text(fmt.Sprintf("%d 处", f.Occurrences)).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
											if f.AlreadyInDict {
												ui.Row().Style(s.Height(18), s.Padding(0, 5), s.Radius(4), s.Background(pal.subtle), s.Align(s.Center)).Children(func() {
													ui.Text("已在词典").Style(s.FontSize(10), s.TextColor(pal.inkMuted), s.NoWrap(true))
												})
											} else if f.SuggestedGroupBase != "" {
												ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center)).Children(func() {
													ui.Text("并入 "+f.SuggestedGroupBase).Style(s.FontSize(10), s.FontWeight(s.Medium), s.TextColor(pal.accentText), s.NoWrap(true))
												})
											}
										})
										if f.Context != "" {
											ui.Text(f.Context).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
										}
									})

									// Clickable category cycle chip
									ui.Row().Style(
										s.Height(22), s.Padding(0, 8), s.Radius(4),
										s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
										s.Dynamic(func() s.Attr {
											cat := c.modelScanCats.Get()[idx]
											if cat == "" {
												cat = f.Category
											}
											_, catBg, _ := categoryBadgeStyle(cat)
											return s.Background(catBg)
										}),
									).OnClick(func() {
										prev := c.modelScanCats.Peek()
										next := make(map[int]wd.RedactionCategory, len(prev)+1)
										for k, v := range prev {
											next[k] = v
										}
										cur := next[idx]
										if cur == "" {
											cur = f.Category
										}
										next[idx] = cycleModelFindingCategory(cur)
										c.modelScanCats.Set(next)
									}).Children(func() {
										ui.Text(func() string {
											cat := c.modelScanCats.Get()[idx]
											if cat == "" {
												cat = f.Category
											}
											return wd.CategoryDisplayName(cat) + " ▾"
										}).Style(
											s.FontSize(11), s.FontWeight(s.Medium), s.NoWrap(true),
											s.Dynamic(func() s.Attr {
												cat := c.modelScanCats.Get()[idx]
												if cat == "" {
													cat = f.Category
												}
												catFg, _, _ := categoryBadgeStyle(cat)
												return s.TextColor(catFg)
											}),
										)
									})
								})
							})
						})
					})
				}
			})
		})

		// Footer
		ui.Row().Style(
			s.Padding(10, 18), s.Gap(8), s.Align(s.Center),
			s.Background(pal.chrome), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border),
			s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Text("所有推理均在本地离线完成 · 高危口令/银行卡默认禁止还原").
				Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
			wdButton("关闭", false, c.closeModelScanModal, s.Height(28))
			ui.Show(func() bool { return len(c.modelScanFindings.Get()) > 0 }, func() {
				wdButtonDyn(
					func() string {
						return fmt.Sprintf("加入全局词典 (%d)", c.modelScanSelected.Len())
					},
					func() bool { return true },
					func() bool { return c.modelScanSelected.Len() == 0 },
					func() {
						findings := c.modelScanFindings.Peek()
						cats := c.modelScanCats.Peek()
						addedCount := 0
						for i, f := range findings {
							if !c.modelScanSelected.PeekHas(i) {
								continue
							}
							cat := cats[i]
							if cat == "" {
								cat = f.Category
							}
							rehyd := cat != wd.CatSecret && f.Rehydratable
							if f.SuggestedGroupBase != "" && cat == f.Category {
								if _, err := c.deps.Service.AddRedactionGroup([]string{f.Plaintext}, cat, rehyd, f.SuggestedGroupBase); err == nil {
									addedCount++
								}
							} else if _, err := c.deps.Service.AddRedactionEntry(f.Plaintext, cat, rehyd); err == nil {
								addedCount++
							}
						}
						c.closeModelScanModal()
						c.showToast(fmt.Sprintf("已将 %d 项模型发现加入全局脱敏词典", addedCount))
					},
					s.Height(28),
				)
			})
		})
	})
}

func (c *controller) renderLocalModelProgressBlock(st wd.LocalModelStatus, barW float32) {
	prog := st.DownloadProgress
	if prog < 0 {
		prog = 0
	}
	if prog > 1 {
		prog = 1
	}
	pct := int(math.Round(prog * 100))
	ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch), s.Align(s.Center)).Children(func() {
		stage := st.DownloadStage
		if stage == "" {
			stage = "正在下载本地模型…"
		}
		meta := fmt.Sprintf("%s (%d%%)", stage, pct)
		if st.TotalBytes > 0 {
			meta = fmt.Sprintf("%s · %s / %s (%d%%)", stage, wd.FormatBytes(st.DownloadBytes), wd.FormatBytes(st.TotalBytes), pct)
		}
		ui.Text(meta).Style(s.FontSize(11), s.TextColor(pal.inkSecondary))
		ui.ProgressBar(prog).Style(s.Width(barW), s.Height(6))
		wdButton("取消下载", false, func() {
			if c.deps.Service != nil {
				c.deps.Service.CancelLocalModelDownload()
			}
		}, s.Height(24))
	})
}
