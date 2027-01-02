package settingsui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	"fancun/internal/ocr"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// Section 4: 截图与网速小窗
// ============================================================================

func (c *controller) renderCaptureNetSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("截图行为与保存", "配置区域截图完成后的自动动作、保存路径、画质以及自动打码规则。", func() {
		renderToggleRow("截图后自动复制", "区域截图完成后自动复制 PNG 到系统剪贴板。", vs.shotAutoCopy, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.Screenshot.AutoCopy = on }); ok {
				syncOnUI()
				c.toastSuccess("截图自动复制设置已保存")
			}
		})
		renderToggleRow("截图后自动贴图", "区域截图完成后自动创建独立置顶贴图窗口。", vs.shotAutoPin, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.Screenshot.AutoPin = on }); ok {
				syncOnUI()
				c.toastSuccess("截图自动贴图设置已保存")
			}
		})
		renderToggleRow("截图后自动保存", "区域截图完成后按下方目录与文件名模板写入 PNG。", vs.shotAutoSave, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.Screenshot.AutoSave = on }); ok {
				syncOnUI()
				c.toastSuccess("截图自动保存设置已保存")
			}
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("截图保存目录", func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
					ui.TextInput(vs.shotSaveDir).
						Placeholder(`C:\Users\...\Pictures\Fancun`).
						OnChange(func() {
							c.stateMu.Lock()
							c.shotSaveDir = vs.shotSaveDir.Peek()
							c.stateMu.Unlock()
						}).
						Style(s.Grow(1), s.Basis(0), s.MinWidth(0))

					mygoui.Button("浏览...", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						Icon:    lucide.FolderOpen(),
						OnClick: c.handlePickScreenshotDir,
					})
				})
			})
		})

		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("文件名模板", func() {
				ui.TextInput(vs.shotTemplate).
					Placeholder("fancun_{date}_{time}").
					OnChange(func() {
						c.stateMu.Lock()
						c.shotTemplate = vs.shotTemplate.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("截图画质 (1-100)", func() {
				ui.TextInput(vs.shotQuality).
					Placeholder("90").
					OnChange(func() {
						c.stateMu.Lock()
						c.shotQuality = vs.shotQuality.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		mygoui.DividerH()

		renderToggleRow("截图自动打码", "复制、保存或贴图前自动按统一脱敏词库与内置规则遮盖敏感文字区域。", vs.shotAutoRedact, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.Screenshot.AutoRedact = on }); ok {
				syncOnUI()
				c.toastSuccess("自动打码开关已保存")
			}
		})

		ui.Row().Style(
			s.Gap(12),
			s.Align(s.Center),
			s.Padding(10, 12),
			s.Radius(8),
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border.Alpha(0.7)),
			s.AlignSelf(s.Stretch),
			s.MinWidth(0),
			s.NoShrink(true),
		).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
				ui.Text("敏感词与内置规则已与工作文档打通").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
				ui.Text("公司词库包、个人全局词典、手机号/密钥/IP 规则与本地模型均自动同步生效。").Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
			})
			if c.deps.OpenWorkDocsDict != nil {
				mygoui.Button("前往工作文档脱敏词库", mygoui.ButtonProps{
					Variant: mygoui.BtnDefault,
					Size:    mygoui.SizeSmall,
					OnClick: c.deps.OpenWorkDocsDict,
				})
			}
		})

		ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("保存截图配置", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleSaveScreenshotSettings()
					syncOnUI()
				},
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("网速悬浮小窗", "管理贴边实时网速小窗的显示状态、吸附位置与全屏自动隐藏。", func() {
		renderToggleRow("显示网速小窗", "开启后在桌面或任务栏旁置顶显示实时上下行速率。", vs.netMiniVisible, func(on bool) {
			c.handleToggleNetworkMini(on)
			syncOnUI()
		})

		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					ui.Text("贴边位置").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
						for _, item := range netMiniAnchors {
							anchor := item
							variant := mygoui.BtnDefault
							if st.netMiniAnchor == anchor.id {
								variant = mygoui.BtnPrimary
							}
							mygoui.Button(anchor.label, mygoui.ButtonProps{
								Variant: variant,
								Size:    mygoui.SizeSmall,
								OnClick: func() {
									c.handleSetNetworkMiniAnchor(anchor.id)
									syncOnUI()
								},
							})
						}
					})
				})

				ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					ui.Text("多屏跟随策略").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
						for _, item := range netMiniScreenModes {
							mode := item
							variant := mygoui.BtnDefault
							if st.netMiniScreen == mode.id {
								variant = mygoui.BtnPrimary
							}
							mygoui.Button(mode.label, mygoui.ButtonProps{
								Variant: variant,
								Size:    mygoui.SizeSmall,
								OnClick: func() {
									c.handleSetNetworkMiniScreenMode(mode.id)
									syncOnUI()
								},
							})
						}
					})
				})
			})
		})

		renderToggleRow("全屏应用自动隐藏", "检测到游戏或视频全屏时自动隐藏网速小窗。", vs.netMiniAutoHide, func(on bool) {
			c.handleSetNetworkMiniAutoHide(on)
			syncOnUI()
		})

		ui.Dynamic(func() {
			st := vs.status.Get()
			tagText, tagColor := "已隐藏", mygoui.TagDefault
			if st.netMiniVisible {
				tagText, tagColor = "运行中", mygoui.TagSuccess
			}
			ui.Column().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				renderStatusRow("当前状态", st.netMiniStatus, tagText, tagColor)
				if st.netMiniHasErr {
					ui.Text(st.netMiniError).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
			})
		})

		ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("重置小窗位置", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleResetNetworkMini()
					syncOnUI()
				},
			})
			mygoui.Button("刷新小窗状态", mygoui.ButtonProps{
				Variant: mygoui.BtnFilled,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.runAsyncStatus(func() {
						c.refreshNetworkMiniStatus()
						c.toastSuccess("网速小窗状态已刷新")
					})
				},
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handlePickScreenshotDir() {
	picker := c.pickDirectory
	if picker == nil {
		picker = defaultPickDirectory
	}
	c.stateMu.Lock()
	curDir := strings.TrimSpace(c.shotSaveDir)
	c.stateMu.Unlock()
	win := c.window()

	c.runAsyncStatus(func() {
		dir, err := picker(win, curDir)
		if err != nil {
			c.toastError("选择目录失败：" + err.Error())
			return
		}
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		c.stateMu.Lock()
		c.shotSaveDir = dir
		c.stateMu.Unlock()
		if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
			cfg.Screenshot.SaveDir = dir
		}); ok {
			c.toastSuccess("截图保存目录已更新")
		}
	})
}

func (c *controller) handleSaveScreenshotSettings() {
	c.stateMu.Lock()
	rawQuality := strings.TrimSpace(c.shotQuality)
	saveDir := strings.TrimSpace(c.shotSaveDir)
	template := strings.TrimSpace(c.shotTemplate)
	c.stateMu.Unlock()

	quality, err := strconv.Atoi(rawQuality)
	if err != nil || quality < 1 || quality > 100 {
		c.toastError("截图画质需为 1 到 100 的整数")
		return
	}

	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.Screenshot.SaveDir = saveDir
		cfg.Screenshot.FilenameTemplate = template
		cfg.Screenshot.Quality = quality
	}); ok {
		c.toastSuccess("截图配置已保存")
	}
}

func (c *controller) refreshNetworkMiniStatus() {
	if c.deps.ToolWindows == nil {
		c.statusMu.Lock()
		c.status.netMiniStatus = "工具窗口服务未接入"
		c.statusMu.Unlock()
		return
	}
	c.applyNetworkMiniStatus(c.deps.ToolWindows.NetworkMiniStatus())
}

func (c *controller) applyNetworkMiniStatus(st toolwindows.NetworkMiniStatus) {
	visText := "已隐藏"
	if st.Visible {
		if st.AutoHidden {
			visText = "全屏自动隐藏中"
		} else {
			visText = "显示中"
		}
	}
	anchor := firstNonEmpty(st.Anchor, "taskbar-left")
	screenMode := firstNonEmpty(st.ScreenMode, "cursor")
	screenInfo := firstNonEmpty(st.ScreenLabel, st.ScreenName, screenMode)

	c.statusMu.Lock()
	c.status.netMiniVisible = st.Visible
	c.status.netMiniAutoHide = st.AutoHideFullscreen
	c.status.netMiniAnchor = anchor
	c.status.netMiniScreen = screenMode
	c.status.netMiniStatus = fmt.Sprintf("%s · 位置 %s · %s", visText, anchor, screenInfo)
	c.status.netMiniError = st.LastError
	c.status.netMiniHasErr = strings.TrimSpace(st.LastError) != ""
	c.statusMu.Unlock()
}

func (c *controller) handleToggleNetworkMini(on bool) {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	var res toolwindows.OpenResult
	if on {
		res = c.deps.ToolWindows.Open("network-mini")
	} else {
		res = c.deps.ToolWindows.CloseNetworkMini()
	}
	c.refreshNetworkMiniStatus()
	c.scheduleSync()
	if res.OK {
		c.toastSuccess(firstNonEmpty(res.Message, "网速小窗状态已更新"))
	} else {
		c.toastError(firstNonEmpty(res.Message, "切换网速小窗失败"))
	}
}

func (c *controller) handleSetNetworkMiniAnchor(anchor string) {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniAnchor(anchor)
	c.applyNetworkMiniStatus(st)
	c.scheduleSync()
	if st.LastError != "" {
		c.toastError(st.LastError)
	} else {
		c.toastSuccess("网速小窗贴边位置已更新")
	}
}

func (c *controller) handleSetNetworkMiniScreenMode(mode string) {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniScreenMode(mode, "")
	c.applyNetworkMiniStatus(st)
	c.scheduleSync()
	if st.LastError != "" {
		c.toastError(st.LastError)
	} else {
		c.toastSuccess("网速小窗屏幕策略已更新")
	}
}

func (c *controller) handleSetNetworkMiniAutoHide(enabled bool) {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniAutoHideFullscreen(enabled)
	c.applyNetworkMiniStatus(st)
	c.scheduleSync()
	c.toastSuccess("全屏自动隐藏设置已更新")
}

func (c *controller) handleResetNetworkMini() {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	st := c.deps.ToolWindows.ResetNetworkMiniPlacement()
	c.applyNetworkMiniStatus(st)
	c.scheduleSync()
	c.toastSuccess("网速小窗位置已重置为默认")
}

// ============================================================================
// Section 5: OCR 模型
// ============================================================================

func (c *controller) renderOCRSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("OCR 模型配置", "截图、贴图和剪贴板图片共用此文字识别配置；关闭远端模型时自动使用本地 RapidOCR。", func() {
		renderToggleRow("使用远端模型识别文字", "开启后优先调用配置的视觉模型，失败时回退本地 OCR。", vs.ocrRemote, func(on bool) {
			updated, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
				cfg.AI.OCRModelEnabled = on
			})
			if ok {
				c.syncOCRPolicy(updated.AI)
				syncOnUI()
				c.runAsyncStatus(c.refreshOCRStatus)
				c.toastSuccess("远端 OCR 模型开关已保存")
			}
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("接口类型", func() {
				ui.SelectNamed(vs.ocrProvider, []string{"openai-compatible", "ollama", "ollama-generate"}, func(v string) string {
					switch v {
					case "ollama":
						return "Ollama (ollama)"
					case "ollama-generate":
						return "Ollama Generate (ollama-generate)"
					default:
						return "OpenAI 兼容接口 (openai-compatible)"
					}
				}).Label("接口类型").OnChange(func() {
					c.stateMu.Lock()
					c.ocrProvider = vs.ocrProvider.Peek()
					c.stateMu.Unlock()
				}).Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("接口地址 (Base URL)", func() {
				ui.TextInput(vs.ocrBaseURL).
					Placeholder("https://api.openai.com/v1").
					OnChange(func() {
						c.stateMu.Lock()
						c.ocrBaseURL = vs.ocrBaseURL.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("模型名称", func() {
				ui.TextInput(vs.ocrModel).
					Placeholder("gpt-4o-mini / qwen2.5-vl").
					OnChange(func() {
						c.stateMu.Lock()
						c.ocrModel = vs.ocrModel.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("保存 OCR 配置", mygoui.ButtonProps{
						Variant: mygoui.BtnPrimary,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.handleSaveOCRSettings()
							syncOnUI()
						},
					})
					testLabel := "测试连通性"
					if st.ocrTestBusy {
						testLabel = "测试中..."
					}
					mygoui.Button(testLabel, mygoui.ButtonProps{
						Variant:  mygoui.BtnDefault,
						Size:     mygoui.SizeSmall,
						Disabled: st.ocrTestBusy,
						OnClick: func() {
							c.handleTestOCRConnectivity()
							syncOnUI()
						},
					})
				})

				if st.ocrTestStatus != "" {
					tagText, tagColor := "连接异常", mygoui.TagError
					if st.ocrTestBusy {
						tagText, tagColor = "测试中", mygoui.TagInfo
					} else if st.ocrTestOK {
						tagText, tagColor = "连通正常", mygoui.TagSuccess
					}
					renderStatusRow("连通性测试", st.ocrTestStatus, tagText, tagColor)
				}
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("OCR 接口密钥", "密钥保存在系统安全凭据库（Windows Credential Manager），不会明文写入配置文件。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			secTag, secColor := "未配置", mygoui.TagDefault
			if st.ocrSecretClear {
				secTag, secColor = "已保存", mygoui.TagSuccess
			} else if !st.ocrSecretAvail {
				secTag, secColor = "不可用", mygoui.TagWarning
			}
			renderStatusRow("密钥状态", st.ocrSecretStat, secTag, secColor)
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("API Key", func() {
				ui.TextInput(vs.ocrSecretInput).
					Password(true).
					Placeholder("输入新 API Key 后点击保存").
					OnChange(func() {
						c.stateMu.Lock()
						c.ocrSecretInput = vs.ocrSecretInput.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
				mygoui.Button("保存密钥", mygoui.ButtonProps{
					Variant:  mygoui.BtnPrimary,
					Size:     mygoui.SizeSmall,
					Disabled: !st.ocrSecretAvail,
					OnClick: func() {
						c.handleSaveOCRSecret()
						syncOnUI()
					},
				})
				clearLabel := "清除密钥"
				if st.clearSecretArmed {
					clearLabel = "确认清除密钥"
				}
				dangerButton(clearLabel, st.clearSecretArmed, !st.ocrSecretClear, func() {
					c.handleClearOCRSecret()
					syncOnUI()
				})
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("当前 OCR 引擎状态", "实时反映远端视觉模型与本地 RapidOCR 的就绪状态。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.StatCard("可用状态", st.ocrEngineAvail)
					mygoui.StatCard("当前引擎", st.ocrEngineProv)
					mygoui.StatCard("运行模式", st.ocrEngineMode)
				})
				ui.Text(st.ocrEngineNote).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})

		ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("刷新 OCR 状态", mygoui.ButtonProps{
				Variant: mygoui.BtnFilled,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.runAsyncStatus(func() {
						c.refreshSecretsStatus()
						c.refreshOCRStatus()
						c.toastSuccess("OCR 状态已刷新")
					})
				},
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handleSaveOCRSettings() {
	c.stateMu.Lock()
	provider := firstNonEmpty(c.ocrProvider, "openai-compatible")
	baseURL := strings.TrimSpace(c.ocrBaseURL)
	model := strings.TrimSpace(c.ocrModel)
	enabled := c.ocrRemote
	c.stateMu.Unlock()

	updated, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.AI.OCRModelEnabled = enabled
		cfg.AI.OCRProvider = provider
		cfg.AI.OCRBaseURL = baseURL
		cfg.AI.OCRModel = model
	})
	if !ok {
		return
	}
	c.syncOCRPolicy(updated.AI)
	c.runAsyncStatus(c.refreshOCRStatus)
	c.toastSuccess("OCR 模型配置已保存")
}

func (c *controller) resolveOCRProbeAPIKey(typedInput string) string {
	if key := strings.TrimSpace(typedInput); key != "" {
		return key
	}
	// Priority matches internal/secrets: FANCUN_* env vars override stored credentials.
	for _, envName := range []string{"FANCUN_OCR_API_KEY", "FANCUN_AI_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	c.mu.Lock()
	sessionKey := strings.TrimSpace(c.sessionOCRKey)
	reader := c.readSavedOCRKey
	c.mu.Unlock()
	if sessionKey != "" {
		return sessionKey
	}
	if reader != nil {
		if stored, ok, err := reader(); err == nil && ok && strings.TrimSpace(stored) != "" {
			return strings.TrimSpace(stored)
		}
	}
	for _, envName := range []string{"OPENAI__API_KEY", "OPENAI_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	return ""
}

func (c *controller) handleTestOCRConnectivity() {
	c.stateMu.Lock()
	provider := firstNonEmpty(c.ocrProvider, "openai-compatible")
	rawBase := strings.TrimSpace(c.ocrBaseURL)
	typedKey := strings.TrimSpace(c.ocrSecretInput)
	c.stateMu.Unlock()

	if rawBase == "" {
		msg := "请先填写接口地址 (Base URL) 再测试连通性"
		c.statusMu.Lock()
		c.status.ocrTestBusy = false
		c.status.ocrTestOK = false
		c.status.ocrTestStatus = msg
		c.statusMu.Unlock()
		c.scheduleSync()
		c.toastError(msg)
		return
	}
	probeURL, err := buildOCRProbeURL(provider, rawBase)
	if err != nil {
		msg := "接口地址格式无效：" + err.Error()
		c.statusMu.Lock()
		c.status.ocrTestBusy = false
		c.status.ocrTestOK = false
		c.status.ocrTestStatus = msg
		c.statusMu.Unlock()
		c.scheduleSync()
		c.toastError(msg)
		return
	}

	c.statusMu.Lock()
	c.status.ocrTestBusy = true
	c.status.ocrTestOK = false
	c.status.ocrTestStatus = "正在连接 " + probeURL + " ..."
	c.statusMu.Unlock()
	c.scheduleSync()

	c.runAsyncStatus(func() {
		apiKey := c.resolveOCRProbeAPIKey(typedKey)
		c.runOCRConnectivityProbe(probeURL, apiKey)
	})
}

func (c *controller) runOCRConnectivityProbe(probeURL, apiKey string) {
	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: 6 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		c.finishOCRProbe(false, "构造请求失败："+err.Error())
		return
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		c.finishOCRProbe(false, "连接失败："+err.Error())
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		c.finishOCRProbe(true, fmt.Sprintf("HTTP %d 连通正常（耗时 %s）", resp.StatusCode, elapsed))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		c.finishOCRProbe(false, fmt.Sprintf("端点可达但鉴权失败（HTTP %d，耗时 %s），请检查 API Key", resp.StatusCode, elapsed))
	default:
		c.finishOCRProbe(false, fmt.Sprintf("服务端返回 HTTP %d（耗时 %s）", resp.StatusCode, elapsed))
	}
}

func (c *controller) finishOCRProbe(ok bool, status string) {
	c.statusMu.Lock()
	c.status.ocrTestBusy = false
	c.status.ocrTestOK = ok
	c.status.ocrTestStatus = status
	c.statusMu.Unlock()
	c.scheduleSync()
	if ok {
		c.toastSuccess(status)
	} else {
		c.toastError(status)
	}
}

func buildOCRProbeURL(provider, rawBase string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawBase))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("需要包含 http:// 或 https:// 主机地址")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("仅支持 http 或 https 协议")
	}
	base := strings.TrimRight(parsed.String(), "/")
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "ollama", "ollama-generate":
		return base + "/api/tags", nil
	default:
		if strings.HasSuffix(base, "/chat/completions") {
			return strings.TrimSuffix(base, "/chat/completions") + "/models", nil
		}
		if strings.HasSuffix(base, "/v1") {
			return base + "/models", nil
		}
		return base + "/v1/models", nil
	}
}

func (c *controller) syncOCRPolicy(ai settings.AISettings) {
	if c.deps.OCR == nil {
		return
	}
	c.deps.OCR.ApplyAIOCRPolicy(ocr.AIOCRPolicy{
		Enabled:  ai.OCRModelEnabled,
		Provider: ai.OCRProvider,
		BaseURL:  ai.OCRBaseURL,
		Model:    ai.OCRModel,
	})
}

func (c *controller) refreshSecretsStatus() {
	if c.deps.Secrets == nil {
		c.statusMu.Lock()
		c.status.ocrSecretStat = "安全凭据服务未接入"
		c.status.ocrSecretAvail = false
		c.status.ocrSecretClear = false
		c.statusMu.Unlock()
		return
	}
	st := c.deps.Secrets.Status()
	var rec *secrets.SecretRecordStatus
	for i := range st.Records {
		if st.Records[i].Kind == "ai_api_key" {
			rec = &st.Records[i]
			break
		}
	}

	var statText string
	var canClear bool
	if rec == nil {
		statText = "未找到 OCR 密钥槽位 · 后端 " + firstNonEmpty(st.Backend, "unknown")
		canClear = false
	} else {
		canClear = st.Available && rec.Stored
		switch rec.ActiveSource {
		case "credential_manager":
			statText = "已保存到安全凭据库 (" + firstNonEmpty(st.Backend, "Credential Manager") + ")"
		case "environment":
			if rec.Stored {
				statText = "环境变量优先生效（凭据库亦已保存）"
			} else {
				statText = "使用环境变量中的密钥 (" + strings.Join(rec.EnvNames, " / ") + ")"
			}
		default:
			if !st.Available {
				statText = "当前平台无可用安全凭据存储 (" + firstNonEmpty(st.Backend, "unsupported") + ")"
			} else {
				statText = "尚未配置密钥"
			}
		}
	}

	c.statusMu.Lock()
	c.status.ocrSecretAvail = st.Available
	c.status.ocrSecretClear = canClear
	c.status.ocrSecretStat = statText
	c.statusMu.Unlock()
}

func (c *controller) handleSaveOCRSecret() {
	if c.deps.Secrets == nil {
		c.toastError("安全凭据服务不可用")
		return
	}
	c.stateMu.Lock()
	val := strings.TrimSpace(c.ocrSecretInput)
	c.stateMu.Unlock()
	if val == "" {
		c.toastError("请输入有效的 API Key")
		return
	}
	res := c.deps.Secrets.SaveSecret(secrets.SaveSecretRequest{
		Kind:  "ai_api_key",
		Value: val,
	})
	if res.OK {
		c.stateMu.Lock()
		c.ocrSecretInput = ""
		c.stateMu.Unlock()
		c.mu.Lock()
		c.sessionOCRKey = val
		c.mu.Unlock()
		c.scheduleSync()
		c.runAsyncStatus(c.refreshSecretsStatus)
		c.toastSuccess(firstNonEmpty(res.Message, "密钥已安全保存"))
	} else {
		c.runAsyncStatus(c.refreshSecretsStatus)
		c.toastError(firstNonEmpty(res.Message, "保存密钥失败"))
	}
}

func (c *controller) handleClearOCRSecret() {
	if c.deps.Secrets == nil {
		c.toastError("安全凭据服务不可用")
		return
	}
	c.statusMu.Lock()
	armed := c.status.clearSecretArmed
	if !armed {
		c.status.clearSecretArmed = true
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.secretTimer != nil {
			c.secretTimer.Stop()
		}
		c.secretTimer = time.AfterFunc(armedWindowDuration, c.disarmClearSecret)
		c.mu.Unlock()

		c.scheduleSync()
		c.toastWarning("再次点击以确认清除已保存的 OCR API Key")
		return
	}
	c.status.clearSecretArmed = false
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.secretTimer != nil {
		c.secretTimer.Stop()
		c.secretTimer = nil
	}
	c.mu.Unlock()

	res := c.deps.Secrets.ClearSecret(secrets.ClearSecretRequest{
		Kind:    "ai_api_key",
		Confirm: true,
	})
	if res.OK {
		c.mu.Lock()
		c.sessionOCRKey = ""
		c.mu.Unlock()
		c.scheduleSync()
		c.runAsyncStatus(c.refreshSecretsStatus)
		c.toastSuccess(firstNonEmpty(res.Message, "密钥已清除"))
	} else {
		c.runAsyncStatus(c.refreshSecretsStatus)
		c.toastError(firstNonEmpty(res.Message, "清除密钥失败"))
	}
}

func (c *controller) disarmClearSecret() {
	c.mu.Lock()
	c.secretTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.clearSecretArmed = false
	c.statusMu.Unlock()
	c.scheduleSync()
}

func (c *controller) refreshOCRStatus() {
	if c.deps.OCR == nil {
		c.statusMu.Lock()
		c.status.ocrEngineReady = false
		c.status.ocrEngineAvail = "未接入"
		c.status.ocrEngineProv = "-"
		c.status.ocrEngineMode = "-"
		c.status.ocrEngineNote = "OCR 服务未初始化。"
		c.statusMu.Unlock()
		return
	}
	st := c.deps.OCR.Status()
	availText := "不可用"
	if st.Available {
		availText = "已就绪"
	}
	note := st.LastError
	if note == "" && st.PythonPath != "" {
		note = "本地 Python：" + st.PythonPath
	}
	if note == "" {
		note = "OCR 引擎运行正常。"
	}

	c.statusMu.Lock()
	c.status.ocrEngineReady = st.Available
	c.status.ocrEngineAvail = availText
	c.status.ocrEngineProv = firstNonEmpty(st.Provider, "-")
	c.status.ocrEngineMode = firstNonEmpty(st.Mode, "-")
	c.status.ocrEngineNote = note
	c.statusMu.Unlock()
}
