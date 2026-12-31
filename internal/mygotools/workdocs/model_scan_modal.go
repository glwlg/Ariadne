package workdocsui

import (
	"fmt"
	"math"
	"strings"

	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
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
	c.modelScanModalOpen = true
	c.modelScanDocID = d.ID
	c.modelScanTitle = d.Name
	c.modelScanRawText = ""
	c.modelScanErr = ""
	c.modelScanFindings = nil
	c.modelScanSelected = make(map[int]bool)
	c.modelScanCats = make(map[int]wd.RedactionCategory)
	c.modelScanAutoRun = false
	c.mu.Unlock()

	st := c.deps.Service.LocalModelStatus()
	if st.Ready {
		c.runSmartScanAsync()
	} else {
		c.invalidate()
	}
}

func (c *controller) openSmartScanForText(title, text string) {
	if c.deps.Service == nil {
		return
	}
	c.mu.Lock()
	c.modelScanModalOpen = true
	c.modelScanDocID = ""
	c.modelScanTitle = title
	c.modelScanRawText = text
	c.modelScanErr = ""
	c.modelScanFindings = nil
	c.modelScanSelected = make(map[int]bool)
	c.modelScanCats = make(map[int]wd.RedactionCategory)
	c.modelScanAutoRun = false
	c.mu.Unlock()

	st := c.deps.Service.LocalModelStatus()
	if st.Ready {
		c.runSmartScanAsync()
	} else {
		c.invalidate()
	}
}

func (c *controller) closeModelScanModal() {
	c.mu.Lock()
	c.modelScanModalOpen = false
	c.modelScanAutoRun = false
	c.mu.Unlock()
	c.invalidate()
}

func (c *controller) runSmartScanAsync() {
	if c.deps.Service == nil {
		return
	}
	c.mu.Lock()
	if c.modelScanLoading {
		c.mu.Unlock()
		return
	}
	docID := c.modelScanDocID
	rawText := c.modelScanRawText
	c.modelScanGen++
	gen := c.modelScanGen
	c.modelScanLoading = true
	c.modelScanErr = ""
	c.modelScanAutoRun = false
	c.mu.Unlock()
	c.invalidate()

	threshold := c.deps.Service.LocalModelConfig().Threshold
	go func() {
		var findings []wd.LocalModelFinding
		var err error
		if docID != "" {
			findings, err = c.deps.Service.ScanDocumentWithLocalModel(docID, threshold)
		} else {
			findings, err = c.deps.Service.ScanTextWithLocalModel(rawText, threshold)
		}

		c.mu.Lock()
		if c.modelScanGen != gen {
			c.mu.Unlock()
			return
		}
		c.modelScanLoading = false
		if err != nil {
			c.modelScanErr = err.Error()
			c.modelScanFindings = nil
		} else {
			c.modelScanErr = ""
			c.modelScanFindings = findings
			c.modelScanSelected = make(map[int]bool, len(findings))
			c.modelScanCats = make(map[int]wd.RedactionCategory, len(findings))
			for i, f := range findings {
				c.modelScanCats[i] = f.Category
				if !f.AlreadyInDict {
					c.modelScanSelected[i] = true
				}
			}
		}
		c.mu.Unlock()
		c.invalidate()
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
		c.mu.Lock()
		openModal := c.modelScanModalOpen
		c.mu.Unlock()
		if openModal && c.deps.Service.LocalModelStatus().Ready {
			c.runSmartScanAsync()
		}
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

func (c *controller) renderModelScanModal(ctx *ui.Context) {
	c.mu.Lock()
	open := c.modelScanModalOpen
	title := c.modelScanTitle
	loading := c.modelScanLoading
	errMsg := c.modelScanErr
	autoRun := c.modelScanAutoRun
	findings := append([]wd.LocalModelFinding(nil), c.modelScanFindings...)
	c.mu.Unlock()

	if !open || c.deps.Service == nil {
		return
	}

	st := c.deps.Service.LocalModelStatus()
	if autoRun && st.Ready && !st.Downloading && !loading {
		c.runSmartScanAsync()
		return
	}

	// Count checked items
	checkedCount := 0
	newCount := 0
	for i, f := range findings {
		if !f.AlreadyInDict {
			newCount++
		}
		if c.modelScanSelected[i] {
			checkedCount++
		}
	}

	backdrop := ui.Box(ctx.Key("mscan-backdrop")).
		Absolute().Top(0).Right(0).Bottom(0).Left(0).
		Background(ui.RGBA(28, 25, 23, 0.42)).
		AlignItems(ui.Center).Justify(ui.Center)
	backdrop.Children(func() {
		modal := ui.Column(ctx.Key("mscan-dialog")).
			Width(680).MaxHeight(580).Radius(10).
			Background(pal.canvas).Border(1, pal.borderStrong).
			Shadow(0, 18, 48, 0, ui.RGBA(28, 25, 23, 0.24))

		modal.Children(func() {
			// Header
			ui.Row(ctx).
				Padding(14, 18, 12, 18).Gap(10).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Row(ctx).Size(28, 28).Radius(7).Background(pal.amberBg).Border(1, pal.amberBorder).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
						ui.Icon(ctx, lucide.Sparkles()).Size(14, 14).TextColor(pal.amber)
					})
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(ctx, "本地模型智能发现敏感词").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
						ui.Text(ctx, fmt.Sprintf("扫描目标：%s · AstrLink Guard 离线推理", title)).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
					})
					closeBtn := ui.ButtonBase(ctx.Key("mscan-close-x")).
						Size(26, 26).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if closeBtn.Hovered() {
						closeBtn.Background(pal.hover)
					}
					closeBtn.Children(func() {
						ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(pal.inkSecondary)
					})
					if closeBtn.Clicked() {
						c.closeModelScanModal()
					}
				})

			// Threshold quick-selector bar (when ready)
			if st.Ready {
				cfg := c.deps.Service.LocalModelConfig()
				ui.Row(ctx).
					Padding(8, 18).Gap(6).AlignItems(ui.Center).Wrap().
					Background(pal.chrome).BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
					Children(func() {
						ui.Text(ctx, "置信度阈值：").FontSize(11).TextColor(pal.inkSecondary)
						for _, th := range []float64{0.65, 0.75, 0.80, 0.85, 0.90} {
							lbl := fmt.Sprintf("%.2f", th)
							if math.Abs(th-0.80) < 0.001 {
								lbl = "0.80 推荐"
							}
							active := math.Abs(cfg.Threshold-th) < 0.015
							if chipPill(ctx.Key("mscan-th-"+fmt.Sprintf("%.2f", th)), lbl, active).Clicked() {
								cfg.Threshold = th
								_ = c.deps.Service.UpdateLocalModelConfig(cfg)
								c.runSmartScanAsync()
							}
						}
						ui.Box(ctx).Grow(1).MinWidth(8)
						if obsidianButton(ctx.Key("mscan-rescan"), "重新扫描", false).Height(24).Clicked() {
							c.runSmartScanAsync()
						}
					})
			}

			// Body
			ui.Column(ctx).Grow(1).MinHeight(220).AlignSelf(ui.Stretch).Children(func() {
				switch {
				case !st.Ready:
					ui.Column(ctx).Padding(28, 28).Gap(12).AlignItems(ui.Center).Justify(ui.Center).Grow(1).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.Cpu()).Size(30, 30).TextColor(pal.amber)
						ui.Text(ctx, "尚未安装本地脱敏模型 AstrLink Guard").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
						ui.Text(ctx, "约 39 MB（Apache-2.0 开源 INT8 量化模型），完全在本机 CPU 离线运行。可自动捕获未收录词典的人名、密码/密钥、银行卡号、账号工号与物理地址。").
							FontSize(12).TextColor(pal.inkSecondary).MaxWidth(480)
						if st.Downloading {
							c.renderLocalModelProgressBlock(ctx, st, 420)
						} else {
							if st.LastError != "" {
								ui.Text(ctx, "上次失败："+st.LastError).FontSize(11).TextColor(pal.crimson).MaxWidth(460)
							}
							ui.Row(ctx).Gap(8).Margin(4, 0, 0, 0).Children(func() {
								if obsidianButton(ctx.Key("mscan-dl-start"), "下载 AstrLink Guard (39 MB)", true).Clicked() {
									c.mu.Lock()
									c.modelScanAutoRun = true
									c.mu.Unlock()
									if err := c.deps.Service.DownloadLocalModel(); err != nil {
										c.showToast(err.Error())
									}
								}
								if obsidianButton(ctx.Key("mscan-import-dir"), "导入本地模型目录…", false).Clicked() {
									c.pickAndImportLocalModelDir()
								}
							})
						}
					})

				case loading:
					ui.Column(ctx).Padding(36, 24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Grow(1).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.Loader()).Size(24, 24).TextColor(pal.amber)
						ui.Text(ctx, "正在用本地 AstrLink Guard 离线扫描文档…").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
						ui.Text(ctx, "首次加载模型需约 1~2 秒，结果会自动缓存").FontSize(11).TextColor(pal.inkMuted)
					})

				case errMsg != "":
					ui.Column(ctx).Padding(32, 24).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Grow(1).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.AlertCircle()).Size(26, 26).TextColor(pal.crimson)
						ui.Text(ctx, "扫描失败："+errMsg).FontSize(12).TextColor(pal.crimson).MaxWidth(500)
						if obsidianButton(ctx.Key("mscan-retry"), "重试扫描", true).Clicked() {
							c.runSmartScanAsync()
						}
					})

				case len(findings) == 0:
					ui.Column(ctx).Padding(36, 24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Grow(1).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.ShieldCheck()).Size(28, 28).TextColor(pal.accent)
						ui.Text(ctx, "未发现高于当前阈值的疑似敏感实体").FontSize(13).FontWeight(600).TextColor(pal.inkPrimary)
						ui.Text(ctx, "你可以调低上方置信度阈值（如 0.65 / 0.75）再次扫描，或在词典中手动录入专有组织/项目名。").
							FontSize(12).TextColor(pal.inkMuted).MaxWidth(460)
					})

				default:
					// Summary & batch select bar
					rtCfg := c.deps.Service.LocalModelConfig()
					ui.Row(ctx).
						Padding(8, 18).Gap(8).AlignItems(ui.Center).
						BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
						Children(func() {
							summaryMsg := fmt.Sprintf("扫描完成：共发现 %d 项敏感实体（其中 %d 项尚未收录词典）", len(findings), newCount)
							if rtCfg.Enabled {
								summaryMsg += " · 当前已开实时拦截，仅按需手动固化入库"
							}
							ui.Text(ctx, summaryMsg).
								FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Grow(1)
							selNewBtn := ui.Row(ctx.Key("mscan-sel-new")).Padding(2, 7).Radius(4).Cursor(ui.CursorPointer)
							if selNewBtn.Hovered() {
								selNewBtn.Background(pal.hover)
							}
							selNewBtn.Children(func() {
								ui.Text(ctx, "全选未收录").FontSize(11).TextColor(pal.accentText).SingleLine()
							})
							if selNewBtn.Clicked() {
								for i, f := range findings {
									c.modelScanSelected[i] = !f.AlreadyInDict
								}
								c.invalidate()
							}
							clrBtn := ui.Row(ctx.Key("mscan-sel-none")).Padding(2, 7).Radius(4).Cursor(ui.CursorPointer)
							if clrBtn.Hovered() {
								clrBtn.Background(pal.hover)
							}
							clrBtn.Children(func() {
								ui.Text(ctx, "取消全选").FontSize(11).TextColor(pal.inkMuted).SingleLine()
							})
							if clrBtn.Clicked() {
								c.modelScanSelected = make(map[int]bool)
								c.invalidate()
							}
						})

					ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
						ui.Column(ctx).Padding(8, 14).Gap(6).AlignSelf(ui.Stretch).Children(func() {
							for i, f := range findings {
								i, f := i, f
								checked := c.modelScanSelected[i]
								chosenCat := c.modelScanCats[i]
								if chosenCat == "" {
									chosenCat = f.Category
								}
								catFg, catBg, _ := categoryBadgeStyle(chosenCat)

								card := ui.Row(ctx.Key(fmt.Sprintf("mscan-row-%d", i))).
									Padding(8, 10).Gap(10).Radius(6).AlignItems(ui.Center).
									Border(1, pal.border).Background(pal.canvas).AlignSelf(ui.Stretch)
								if checked {
									card.Background(pal.accentBg).BorderColor(pal.accentBorder)
								}
								card.Children(func() {
									chk := ui.Row(ctx.Key(fmt.Sprintf("mscan-chk-%d", i))).
										Size(16, 16).Radius(3).AlignItems(ui.Center).Justify(ui.Center).
										Border(1, pal.borderStrong).Background(pal.canvas).Cursor(ui.CursorPointer).Shrink(0)
									if checked {
										chk.Background(pal.accent).BorderColor(pal.accent)
									}
									chk.Children(func() {
										if checked {
											ui.Icon(ctx, lucide.Check()).Size(10, 10).TextColor(pal.white)
										}
									})
									if chk.Clicked() {
										c.modelScanSelected[i] = !checked
										c.invalidate()
									}

									ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
										ui.Row(ctx).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
											ui.Text(ctx, f.Plaintext).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
											ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Children(func() {
												ui.Text(ctx, f.LabelCN).FontSize(10).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
											})
											ui.Row(ctx).Height(18).Padding(0, 5).Radius(4).Background(pal.amberBg).Border(1, pal.amberBorder).AlignItems(ui.Center).Children(func() {
												ui.Text(ctx, fmt.Sprintf("%.0f%%", f.Score*100)).FontSize(10).FontWeight(600).TextColor(pal.amber).SingleLine()
											})
											ui.Text(ctx, fmt.Sprintf("%d 处", f.Occurrences)).FontSize(11).TextColor(pal.inkMuted).SingleLine()
											if f.AlreadyInDict {
												ui.Row(ctx).Height(18).Padding(0, 5).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Children(func() {
													ui.Text(ctx, "已在词典").FontSize(10).TextColor(pal.inkMuted).SingleLine()
												})
											} else if f.SuggestedGroupBase != "" {
												ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
													ui.Text(ctx, "并入 "+f.SuggestedGroupBase).FontSize(10).FontWeight(500).TextColor(pal.accentText).SingleLine()
												})
											}
										})
										if f.Context != "" {
											ui.Text(ctx, f.Context).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
										}
									})

									// Clickable category cycle chip
									catBtn := ui.Row(ctx.Key(fmt.Sprintf("mscan-cat-%d", i))).
										Height(22).Padding(0, 8).Radius(4).Background(catBg).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									catBtn.Children(func() {
										ui.Text(ctx, wd.CategoryDisplayName(chosenCat)+" ▾").FontSize(11).FontWeight(500).TextColor(catFg).SingleLine()
									})
									if catBtn.Clicked() {
										c.modelScanCats[i] = cycleModelFindingCategory(chosenCat)
										c.invalidate()
									}
								})
							}
						})
					})
				}
			})

			// Footer
			ui.Row(ctx).
				Padding(10, 18).Gap(8).AlignItems(ui.Center).
				Background(pal.chrome).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Text(ctx, "所有推理均在本地离线完成 · 高危口令/银行卡默认禁止还原").FontSize(11).TextColor(pal.inkMuted).Grow(1).SingleLine().Ellipsis("…")
					if obsidianButton(ctx.Key("mscan-cancel"), "关闭", false).Height(28).Clicked() {
						c.closeModelScanModal()
					}
					if len(findings) > 0 {
						btnLbl := fmt.Sprintf("加入全局词典 (%d)", checkedCount)
						if obsidianButton(ctx.Key("mscan-apply"), btnLbl, checkedCount > 0).Height(28).Clicked() && checkedCount > 0 {
							addedCount := 0
							for i, f := range findings {
								if !c.modelScanSelected[i] {
									continue
								}
								cat := c.modelScanCats[i]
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
						}
					}
				})
		})
	})
}

func (c *controller) renderLocalModelProgressBlock(ctx *ui.Context, st wd.LocalModelStatus, barW float32) {
	pct := int(math.Round(st.DownloadProgress * 100))
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).AlignItems(ui.Center).Children(func() {
		stage := st.DownloadStage
		if stage == "" {
			stage = "正在下载本地模型…"
		}
		meta := fmt.Sprintf("%s (%d%%)", stage, pct)
		if st.TotalBytes > 0 {
			meta = fmt.Sprintf("%s · %s / %s (%d%%)", stage, wd.FormatBytes(st.DownloadBytes), wd.FormatBytes(st.TotalBytes), pct)
		}
		ui.Text(ctx, meta).FontSize(11).TextColor(pal.inkSecondary)
		fillW := float32(st.DownloadProgress) * barW
		if fillW < 6 && st.DownloadProgress > 0 {
			fillW = 6
		}
		ui.Box(ctx).Width(barW).Height(6).Radius(3).Background(pal.subtle).Clip().Children(func() {
			ui.Box(ctx).Width(fillW).Height(6).Radius(3).Background(pal.amber)
		})
		if obsidianButton(ctx.Key("lm-dl-cancel"), "取消下载", false).Height(24).Clicked() {
			c.deps.Service.CancelLocalModelDownload()
		}
	})
}
