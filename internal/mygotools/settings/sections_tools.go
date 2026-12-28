package settingsui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/ocr"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// ============================================================================
// Section 4: 截图与网速小窗
// ============================================================================

func (c *controller) renderCaptureNetSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "截图行为与保存", "配置区域截图完成后的自动动作、保存路径、画质以及自动打码规则。", func() {
		renderToggleRow(ctx, tk, "shot-auto-copy", "截图后自动复制", "区域截图完成后自动复制 PNG 到系统剪贴板。", &c.shotAutoCopy, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoCopy = on }); ok {
				c.toastSuccess("截图自动复制设置已保存")
			}
		})
		renderToggleRow(ctx, tk, "shot-auto-pin", "截图后自动贴图", "区域截图完成后自动创建独立置顶贴图窗口。", &c.shotAutoPin, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoPin = on }); ok {
				c.toastSuccess("截图自动贴图设置已保存")
			}
		})
		renderToggleRow(ctx, tk, "shot-auto-save", "截图后自动保存", "区域截图完成后按下方目录与文件名模板写入 PNG。", &c.shotAutoSave, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoSave = on }); ok {
				c.toastSuccess("截图自动保存设置已保存")
			}
		})

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "截图保存目录", func() {
				field.Input(ctx.Key("shot-save-dir"), &c.shotSaveDir, field.InputProps{
					Placeholder: `C:\Users\...\Pictures\Fancun`,
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "文件名模板", func() {
				field.Input(ctx.Key("shot-template"), &c.shotTemplate, field.InputProps{
					Placeholder: "fancun_{date}_{time}",
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "截图画质 (1-100)", func() {
				field.Input(ctx.Key("shot-quality"), &c.shotQuality, field.InputProps{
					Placeholder: "90",
				}).MinWidth(0)
			})
		})

		mygoui.DividerH(ctx)

		renderToggleRow(ctx, tk, "shot-auto-redact", "截图自动打码", "复制、保存或贴图前自动遮盖命中的敏感文字区域。", &c.shotAutoRedact, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoRedact = on }); ok {
				c.toastSuccess("自动打码开关已保存")
			}
		})
		renderToggleRow(ctx, tk, "shot-redact-phones", "自动遮盖手机号", "开启自动打码后自动识别并遮盖手机号码。", &c.shotRedactPhn, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.RedactPhones = on }); ok {
				c.toastSuccess("手机号打码设置已保存")
			}
		})

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "打码关键词（每行一个）", func() {
				field.TextArea(ctx.Key("shot-redact-kw"), &c.shotRedactKw, field.TextAreaProps{
					Placeholder: "每行输入一个敏感关键词",
					MinRows:     3,
					MaxRows:     5,
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-shot"), "保存截图与打码配置", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Clicked() {
				c.handleSaveScreenshotSettings()
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "网速悬浮小窗", "管理贴边实时网速小窗的显示状态、吸附位置与全屏自动隐藏。", func() {
		renderToggleRow(ctx, tk, "net-mini-visible", "显示网速小窗", "开启后在桌面或任务栏旁置顶显示实时上下行速率。", &c.netMiniVisible, func(on bool) {
			c.handleToggleNetworkMini(on)
		})

		ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, "贴边位置").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Row(ctx).Gap(8).Wrap().AlignSelf(ui.Stretch).MinWidth(0).Children(func() {
				for _, item := range netMiniAnchors {
					variant := action.Default
					if st.netMiniAnchor == item.id {
						variant = action.Primary
					}
					if action.Button(ctx.Key("net-anchor-"+item.id), item.label, action.ButtonProps{
						Variant: variant,
						Size:    theme.Small,
					}).Clicked() {
						c.handleSetNetworkMiniAnchor(item.id)
					}
				}
			})
		})

		ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, "多屏跟随策略").FontSize(12).FontWeight(600).TextColor(tk.Text).SingleLine()
			ui.Row(ctx).Gap(8).Wrap().AlignSelf(ui.Stretch).MinWidth(0).Children(func() {
				for _, item := range netMiniScreenModes {
					variant := action.Default
					if st.netMiniScreen == item.id {
						variant = action.Primary
					}
					if action.Button(ctx.Key("net-screen-"+item.id), item.label, action.ButtonProps{
						Variant: variant,
						Size:    theme.Small,
					}).Clicked() {
						c.handleSetNetworkMiniScreenMode(item.id)
					}
				}
			})
		})

		renderToggleRow(ctx, tk, "net-mini-autohide", "全屏应用自动隐藏", "检测到游戏或视频全屏时自动隐藏网速小窗。", &c.netMiniAutoHide, func(on bool) {
			c.handleSetNetworkMiniAutoHide(on)
		})

		tagText, tagColor := "已隐藏", display.TagGray
		if st.netMiniVisible {
			tagText, tagColor = "运行中", display.TagSuccess
		}
		renderStatusRow(ctx, tk, "当前状态", st.netMiniStatus, tagText, tagColor)
		if st.netMiniHasErr {
			ui.Text(ctx, st.netMiniError).FontSize(12).TextColor(tk.Error)
		}

		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("reset-net-mini"), "重置小窗位置", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.handleResetNetworkMini()
			}
			if action.Button(ctx.Key("refresh-net-mini"), "刷新小窗状态", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshNetworkMiniStatus()
				c.invalidate()
				c.toastSuccess("网速小窗状态已刷新")
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleSaveScreenshotSettings() {
	quality, err := strconv.Atoi(strings.TrimSpace(c.shotQuality))
	if err != nil || quality < 1 || quality > 100 {
		c.toastError("截图画质需为 1 到 100 的整数")
		return
	}
	saveDir := strings.TrimSpace(c.shotSaveDir)
	template := strings.TrimSpace(c.shotTemplate)
	keywords := splitLines(c.shotRedactKw)

	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.Screenshot.SaveDir = saveDir
		s.Screenshot.FilenameTemplate = template
		s.Screenshot.Quality = quality
		s.Screenshot.RedactKeywords = keywords
	}); ok {
		c.toastSuccess("截图与打码配置已保存")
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
	c.invalidate()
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
	c.invalidate()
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
	c.invalidate()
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
	c.invalidate()
	c.toastSuccess("全屏自动隐藏设置已更新")
}

func (c *controller) handleResetNetworkMini() {
	if c.deps.ToolWindows == nil {
		c.toastError("工具窗口服务不可用")
		return
	}
	st := c.deps.ToolWindows.ResetNetworkMiniPlacement()
	c.applyNetworkMiniStatus(st)
	c.invalidate()
	c.toastSuccess("网速小窗位置已重置为默认")
}

// ============================================================================
// Section 5: OCR 模型
// ============================================================================

func (c *controller) renderOCRSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "OCR 模型配置", "截图、贴图和剪贴板图片共用此文字识别配置；关闭远端模型时自动使用本地 RapidOCR。", func() {
		renderToggleRow(ctx, tk, "ocr-remote-enabled", "使用远端模型识别文字", "开启后优先调用配置的视觉模型，失败时回退本地 OCR。", &c.ocrRemote, func(on bool) {
			updated, ok := c.mutateSettings(func(s *settings.AppSettings) {
				s.AI.OCRModelEnabled = on
			})
			if ok {
				c.syncOCRPolicy(updated.AI)
				c.refreshOCRStatus()
				c.invalidate()
				c.toastSuccess("远端 OCR 模型开关已保存")
			}
		})

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "接口类型", func() {
				field.Select(ctx.Key("ocr-provider"), &c.ocrProvider, field.SelectProps{
					Options: []field.SelectOption{
						{Value: "openai-compatible", Label: "OpenAI 兼容接口 (openai-compatible)"},
						{Value: "ollama", Label: "Ollama (ollama)"},
						{Value: "ollama-generate", Label: "Ollama Generate (ollama-generate)"},
					},
				}).AlignSelf(ui.Stretch).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "接口地址 (Base URL)", func() {
				field.Input(ctx.Key("ocr-base-url"), &c.ocrBaseURL, field.InputProps{
					Placeholder: "https://api.openai.com/v1",
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "模型名称", func() {
				field.Input(ctx.Key("ocr-model"), &c.ocrModel, field.InputProps{
					Placeholder: "gpt-4o-mini / qwen2.5-vl",
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-ocr"), "保存 OCR 配置", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Clicked() {
				c.handleSaveOCRSettings()
			}
			testLabel := "测试连通性"
			if st.ocrTestBusy {
				testLabel = "测试中..."
			}
			if action.Button(ctx.Key("test-ocr"), testLabel, action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(st.ocrTestBusy).Clicked() {
				c.handleTestOCRConnectivity()
			}
		})

		if st.ocrTestStatus != "" {
			tagText, tagColor := "连接异常", display.TagError
			if st.ocrTestBusy {
				tagText, tagColor = "测试中", display.TagProcessing
			} else if st.ocrTestOK {
				tagText, tagColor = "连通正常", display.TagSuccess
			}
			renderStatusRow(ctx, tk, "连通性测试", st.ocrTestStatus, tagText, tagColor)
		}
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "OCR 接口密钥", "密钥保存在系统安全凭据库（Windows Credential Manager），不会明文写入配置文件。", func() {
		secTag, secColor := "未配置", display.TagGray
		if st.ocrSecretClear {
			secTag, secColor = "已保存", display.TagSuccess
		} else if !st.ocrSecretAvail {
			secTag, secColor = "不可用", display.TagWarning
		}
		renderStatusRow(ctx, tk, "密钥状态", st.ocrSecretStat, secTag, secColor)

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "API Key", func() {
				field.InputPassword(ctx.Key("ocr-secret-input"), &c.ocrSecretInput, field.InputProps{
					Placeholder: "输入新 API Key 后点击保存",
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-ocr-secret"), "保存密钥", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Disabled(!st.ocrSecretAvail).Clicked() {
				c.handleSaveOCRSecret()
			}
			clearLabel := "清除密钥"
			if st.clearSecretArmed {
				clearLabel = "确认清除密钥"
			}
			if dangerButton(ctx.Key("clear-ocr-secret"), tk, clearLabel, st.clearSecretArmed, !st.ocrSecretClear).Clicked() {
				c.handleClearOCRSecret()
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "当前 OCR 引擎状态", "实时反映远端视觉模型与本地 RapidOCR 的就绪状态。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "可用状态", st.ocrEngineAvail)
			mygoui.StatCard(ctx, "当前引擎", st.ocrEngineProv)
			mygoui.StatCard(ctx, "运行模式", st.ocrEngineMode)
		})
		ui.Text(ctx, st.ocrEngineNote).FontSize(12).TextColor(tk.TextSecondary)
		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("refresh-ocr"), "刷新 OCR 状态", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshSecretsStatus()
				c.refreshOCRStatus()
				c.invalidate()
				c.toastSuccess("OCR 状态已刷新")
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleSaveOCRSettings() {
	provider := firstNonEmpty(c.ocrProvider, "openai-compatible")
	baseURL := strings.TrimSpace(c.ocrBaseURL)
	model := strings.TrimSpace(c.ocrModel)
	enabled := c.ocrRemote

	updated, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.AI.OCRModelEnabled = enabled
		s.AI.OCRProvider = provider
		s.AI.OCRBaseURL = baseURL
		s.AI.OCRModel = model
	})
	if !ok {
		return
	}
	c.syncOCRPolicy(updated.AI)
	c.refreshOCRStatus()
	c.invalidate()
	c.toastSuccess("OCR 模型配置已保存")
}

func (c *controller) handleTestOCRConnectivity() {
	provider := firstNonEmpty(c.ocrProvider, "openai-compatible")
	rawBase := strings.TrimSpace(c.ocrBaseURL)
	if rawBase == "" {
		msg := "请先填写接口地址 (Base URL) 再测试连通性"
		c.statusMu.Lock()
		c.status.ocrTestBusy = false
		c.status.ocrTestOK = false
		c.status.ocrTestStatus = msg
		c.statusMu.Unlock()
		c.invalidate()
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
		c.invalidate()
		c.toastError(msg)
		return
	}

	c.statusMu.Lock()
	c.status.ocrTestBusy = true
	c.status.ocrTestOK = false
	c.status.ocrTestStatus = "正在连接 " + probeURL + " ..."
	c.statusMu.Unlock()
	c.invalidate()

	apiKey := strings.TrimSpace(c.ocrSecretInput)
	go c.runOCRConnectivityProbe(probeURL, apiKey)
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
	c.invalidate()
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
	val := strings.TrimSpace(c.ocrSecretInput)
	if val == "" {
		c.toastError("请输入有效的 API Key")
		return
	}
	res := c.deps.Secrets.SaveSecret(secrets.SaveSecretRequest{
		Kind:  "ai_api_key",
		Value: val,
	})
	c.refreshSecretsStatus()
	c.invalidate()
	if res.OK {
		c.ocrSecretInput = ""
		c.toastSuccess(firstNonEmpty(res.Message, "密钥已安全保存"))
	} else {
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

		c.invalidate()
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
	c.refreshSecretsStatus()
	c.invalidate()
	if res.OK {
		c.toastSuccess(firstNonEmpty(res.Message, "密钥已清除"))
	} else {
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
	c.invalidate()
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
