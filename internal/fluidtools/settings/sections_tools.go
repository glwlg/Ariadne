package settingsui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/ocr"
	"fancun/internal/secrets"
	"fancun/internal/settings"
	"fancun/internal/toolwindows"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// ============================================================================
// Section 4: 截图与网速小窗
// ============================================================================

func (c *controller) buildCaptureNetSection() fluidui.Element {
	shotCard := sectionCard(
		"截图行为与保存",
		"配置区域截图完成后的自动动作、保存路径、画质以及自动打码规则。",
		toggleRow("截图后自动复制", "区域截图完成后自动复制 PNG 到系统剪贴板。", c.shotAutoCopyProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoCopy = on }); ok {
				c.showBanner("截图自动复制设置已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		toggleRow("截图后自动贴图", "区域截图完成后自动创建独立置顶贴图窗口。", c.shotAutoPinProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoPin = on }); ok {
				c.showBanner("截图自动贴图设置已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		toggleRow("截图后自动保存", "区域截图完成后按下方目录与文件名模板写入 PNG。", c.shotAutoSaveProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoSave = on }); ok {
				c.showBanner("截图自动保存设置已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		labeledControl("截图保存目录", fluidui.Input().Placeholder(`C:\Users\...\Pictures\Fancun`).BindValue(c.shotSaveDirProp).Fluid()),
		fluidui.FlexRow(
			labeledControl("文件名模板", fluidui.Input().Placeholder("fancun_{date}_{time}").BindValue(c.shotTemplateProp).Fluid()),
			labeledControl("截图画质 (1-100)", fluidui.Input().Placeholder("90").BindValue(c.shotQualityProp).Fluid()),
		).Gap(12).NoShrink(),
		fluiduiapp.DividerH(),
		toggleRow("截图自动打码", "复制、保存或贴图前自动遮盖命中的敏感文字区域。", c.shotAutoRedactProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.AutoRedact = on }); ok {
				c.showBanner("自动打码开关已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		toggleRow("自动遮盖手机号", "开启自动打码后自动识别并遮盖手机号码。", c.shotRedactPhnProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.Screenshot.RedactPhones = on }); ok {
				c.showBanner("手机号打码设置已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		labeledControl(
			"打码关键词（每行一个）",
			fluidui.Textarea().Placeholder("每行输入一个敏感关键词").BindValue(c.shotRedactKwProp).Height(fluidui.Px(88)).Fluid(),
		),
		fluidui.FlexRow(
			fluidui.Button("保存截图与打码配置").
				Variant(fluidui.Default).
				Small().
				OnClick(c.handleSaveScreenshotSettings),
		).NoShrink(),
	)

	anchorButtons := make([]fluidui.Element, 0, len(netMiniAnchors))
	for _, item := range netMiniAnchors {
		anchor := item
		anchorButtons = append(anchorButtons,
			fluidui.Button(anchor.label).
				ID(netAnchorButtonID(anchor.id)).
				Variant(c.netAnchorVariants[anchor.id].Get()).
				Small().
				OnClick(func() {
					c.handleSetNetworkMiniAnchor(anchor.id)
				}),
		)
	}

	screenButtons := make([]fluidui.Element, 0, len(netMiniScreenModes))
	for _, item := range netMiniScreenModes {
		mode := item
		screenButtons = append(screenButtons,
			fluidui.Button(mode.label).
				ID(netScreenButtonID(mode.id)).
				Variant(c.netScreenVariants[mode.id].Get()).
				Small().
				OnClick(func() {
					c.handleSetNetworkMiniScreenMode(mode.id)
				}),
		)
	}

	netCard := sectionCard(
		"网速悬浮小窗",
		"管理贴边实时网速小窗的显示状态、吸附位置与全屏自动隐藏。",
		toggleRow("显示网速小窗", "开启后在桌面或任务栏旁置顶显示实时上下行速率。", c.netMiniVisibleProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			c.handleToggleNetworkMini(on)
		}),
		fluidui.FlexColumn(
			fluidui.Text("贴边位置").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
			fluidui.FlexRow(anchorButtons...).Gap(8).Wrap(),
		).Gap(6).NoShrink(),
		fluidui.FlexColumn(
			fluidui.Text("多屏跟随策略").FontSize(12).Weight(600).Color(fluiduiapp.ColorForeground),
			fluidui.FlexRow(screenButtons...).Gap(8).Wrap(),
		).Gap(6).NoShrink(),
		toggleRow("全屏应用自动隐藏", "检测到游戏或视频全屏时自动隐藏网速小窗。", c.netMiniAutoHideProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			c.handleSetNetworkMiniAutoHide(on)
		}),
		statusLine("当前状态", c.netMiniStatusProp),
		fluidui.Text("").BindText(c.netMiniErrorProp).BindVisible(c.netMiniHasErrProp).FontSize(12).Color(fluiduiapp.ColorDanger),
		fluidui.FlexRow(
			fluidui.Button("重置小窗位置").
				Variant(fluidui.Outline).
				Small().
				OnClick(c.handleResetNetworkMini),
			fluidui.Button("刷新小窗状态").
				Variant(fluidui.Secondary).
				Small().
				OnClick(func() {
					c.refreshNetworkMiniStatus()
					c.showBanner("网速小窗状态已刷新", fluiduiapp.ColorPrimaryInk)
				}),
		).Gap(8).NoShrink(),
	)

	return fluidui.FlexColumn(shotCard, netCard).Gap(14)
}

func (c *controller) handleSaveScreenshotSettings() {
	quality, err := strconv.Atoi(strings.TrimSpace(c.shotQualityProp.Get()))
	if err != nil || quality < 1 || quality > 100 {
		c.showBanner("截图画质需为 1 到 100 的整数", fluiduiapp.ColorDanger)
		return
	}
	saveDir := strings.TrimSpace(c.shotSaveDirProp.Get())
	template := strings.TrimSpace(c.shotTemplateProp.Get())
	keywords := splitLines(c.shotRedactKwProp.Get())

	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.Screenshot.SaveDir = saveDir
		s.Screenshot.FilenameTemplate = template
		s.Screenshot.Quality = quality
		s.Screenshot.RedactKeywords = keywords
	}); ok {
		c.showBanner("截图与打码配置已保存", fluiduiapp.ColorPrimaryInk)
	}
}

func (c *controller) refreshNetworkMiniStatus() {
	if c.deps.ToolWindows == nil {
		c.netMiniStatusProp.Set("工具窗口服务未接入")
		return
	}
	c.applyNetworkMiniStatus(c.deps.ToolWindows.NetworkMiniStatus())
}

func (c *controller) applyNetworkMiniStatus(st toolwindows.NetworkMiniStatus) {
	c.syncing.Store(true)
	c.netMiniVisibleProp.Set(st.Visible)
	c.netMiniAutoHideProp.Set(st.AutoHideFullscreen)
	c.syncing.Store(false)

	for _, item := range netMiniAnchors {
		if item.id == st.Anchor {
			c.netAnchorVariants[item.id].Set(fluidui.Default)
		} else {
			c.netAnchorVariants[item.id].Set(fluidui.Outline)
		}
	}
	for _, item := range netMiniScreenModes {
		if item.id == st.ScreenMode {
			c.netScreenVariants[item.id].Set(fluidui.Default)
		} else {
			c.netScreenVariants[item.id].Set(fluidui.Outline)
		}
	}

	visText := "已隐藏"
	if st.Visible {
		if st.AutoHidden {
			visText = "全屏自动隐藏中"
		} else {
			visText = "显示中"
		}
	}
	screenInfo := firstNonEmpty(st.ScreenLabel, st.ScreenName, st.ScreenMode)
	c.netMiniStatusProp.Set(fmt.Sprintf("%s · 位置 %s · %s", visText, firstNonEmpty(st.Anchor, "taskbar-left"), screenInfo))
	c.netMiniErrorProp.Set(st.LastError)
	c.netMiniHasErrProp.Set(strings.TrimSpace(st.LastError) != "")
}

func (c *controller) handleToggleNetworkMini(on bool) {
	if c.deps.ToolWindows == nil {
		c.showBanner("工具窗口服务不可用", fluiduiapp.ColorDanger)
		return
	}
	var res toolwindows.OpenResult
	if on {
		res = c.deps.ToolWindows.Open("network-mini")
	} else {
		res = c.deps.ToolWindows.CloseNetworkMini()
	}
	c.refreshNetworkMiniStatus()
	if res.OK {
		c.showBanner(firstNonEmpty(res.Message, "网速小窗状态已更新"), fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner(firstNonEmpty(res.Message, "切换网速小窗失败"), fluiduiapp.ColorDanger)
	}
}

func (c *controller) handleSetNetworkMiniAnchor(anchor string) {
	if c.deps.ToolWindows == nil {
		c.showBanner("工具窗口服务不可用", fluiduiapp.ColorDanger)
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniAnchor(anchor)
	c.applyNetworkMiniStatus(st)
	if st.LastError != "" {
		c.showBanner(st.LastError, fluiduiapp.ColorDanger)
	} else {
		c.showBanner("网速小窗贴边位置已更新", fluiduiapp.ColorPrimaryInk)
	}
}

func (c *controller) handleSetNetworkMiniScreenMode(mode string) {
	if c.deps.ToolWindows == nil {
		c.showBanner("工具窗口服务不可用", fluiduiapp.ColorDanger)
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniScreenMode(mode, "")
	c.applyNetworkMiniStatus(st)
	if st.LastError != "" {
		c.showBanner(st.LastError, fluiduiapp.ColorDanger)
	} else {
		c.showBanner("网速小窗屏幕策略已更新", fluiduiapp.ColorPrimaryInk)
	}
}

func (c *controller) handleSetNetworkMiniAutoHide(enabled bool) {
	if c.deps.ToolWindows == nil {
		c.showBanner("工具窗口服务不可用", fluiduiapp.ColorDanger)
		return
	}
	st := c.deps.ToolWindows.SetNetworkMiniAutoHideFullscreen(enabled)
	c.applyNetworkMiniStatus(st)
	c.showBanner("全屏自动隐藏设置已更新", fluiduiapp.ColorPrimaryInk)
}

func (c *controller) handleResetNetworkMini() {
	if c.deps.ToolWindows == nil {
		c.showBanner("工具窗口服务不可用", fluiduiapp.ColorDanger)
		return
	}
	st := c.deps.ToolWindows.ResetNetworkMiniPlacement()
	c.applyNetworkMiniStatus(st)
	c.showBanner("网速小窗位置已重置为默认", fluiduiapp.ColorPrimaryInk)
}

// ============================================================================
// Section 5: OCR 模型
// ============================================================================

func (c *controller) buildOCRSection() fluidui.Element {
	providerSelect := fluidui.Select().
		Options([]fluidui.SelectOption{
			{Value: "openai-compatible", Label: "OpenAI 兼容接口 (openai-compatible)"},
			{Value: "ollama", Label: "Ollama (ollama)"},
			{Value: "ollama-generate", Label: "Ollama Generate (ollama-generate)"},
		}).
		BindValue(c.ocrProviderProp).
		Fluid()

	modelCard := sectionCard(
		"OCR 模型配置",
		"截图、贴图和剪贴板图片共用此文字识别配置；关闭远端模型时自动使用本地 RapidOCR。",
		toggleRow("使用远端模型识别文字", "开启后优先调用配置的视觉模型，失败时回退本地 OCR。", c.ocrRemoteProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			updated, ok := c.mutateSettings(func(s *settings.AppSettings) {
				s.AI.OCRModelEnabled = on
			})
			if ok {
				c.syncOCRPolicy(updated.AI)
				c.refreshOCRStatus()
				c.showBanner("远端 OCR 模型开关已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		labeledControl("接口类型", providerSelect),
		fluidui.FlexRow(
			labeledControl("接口地址 (Base URL)", fluidui.Input().Placeholder("https://api.openai.com/v1").BindValue(c.ocrBaseURLProp).Fluid()),
			labeledControl("模型名称", fluidui.Input().Placeholder("gpt-4o-mini / qwen2.5-vl").BindValue(c.ocrModelProp).Fluid()),
		).Gap(12).NoShrink(),
		fluidui.FlexRow(
			fluidui.Button("保存 OCR 配置").
				Variant(fluidui.Default).
				Small().
				OnClick(c.handleSaveOCRSettings),
		).NoShrink(),
	)

	secretCard := sectionCard(
		"OCR 接口密钥",
		"密钥保存在系统安全凭据库（Windows Credential Manager），不会明文写入配置文件。",
		statusLine("密钥状态", c.ocrSecretStatProp),
		labeledControl("API Key", passwordInput("输入新 API Key 后点击保存", c.ocrSecretInputProp)),
		fluidui.FlexRow(
			fluidui.Button("保存密钥").
				Variant(fluidui.Default).
				Small().
				BindEnabled(c.ocrSecretAvailProp).
				OnClick(c.handleSaveOCRSecret),
			fluidui.Button("清除密钥").
				ID("settings-ocr-clear-secret-btn").
				Variant(fluidui.Outline).
				Small().
				BindText(c.clearSecretBtnLabelProp).
				BindEnabled(c.ocrSecretClearProp).
				OnClick(c.handleClearOCRSecret),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	)

	statusCard := sectionCard(
		"当前 OCR 引擎状态",
		"实时反映远端视觉模型与本地 RapidOCR 的就绪状态。",
		fluidui.FlexRow(
			fluiduiapp.StatCard("可用状态", c.ocrEngineAvailProp),
			fluiduiapp.StatCard("当前引擎", c.ocrEngineProvProp),
			fluiduiapp.StatCard("运行模式", c.ocrEngineModeProp),
		).Gap(12).NoShrink(),
		fluidui.Text("").BindText(c.ocrEngineNoteProp).FontSize(12).Muted(),
		fluidui.FlexRow(
			fluidui.Button("刷新 OCR 状态").
				Variant(fluidui.Secondary).
				Small().
				OnClick(func() {
					c.refreshSecretsStatus()
					c.refreshOCRStatus()
					c.showBanner("OCR 状态已刷新", fluiduiapp.ColorPrimaryInk)
				}),
		).NoShrink(),
	)

	return fluidui.FlexColumn(modelCard, secretCard, statusCard).Gap(14)
}

func (c *controller) handleSaveOCRSettings() {
	provider := firstNonEmpty(c.ocrProviderProp.Get(), "openai-compatible")
	baseURL := strings.TrimSpace(c.ocrBaseURLProp.Get())
	model := strings.TrimSpace(c.ocrModelProp.Get())
	enabled := c.ocrRemoteProp.Get()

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
	c.showBanner("OCR 模型配置已保存", fluiduiapp.ColorPrimaryInk)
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
		c.ocrSecretStatProp.Set("安全凭据服务未接入")
		c.ocrSecretAvailProp.Set(false)
		c.ocrSecretClearProp.Set(false)
		return
	}
	st := c.deps.Secrets.Status()
	c.ocrSecretAvailProp.Set(st.Available)

	var rec *secrets.SecretRecordStatus
	for i := range st.Records {
		if st.Records[i].Kind == "ai_api_key" {
			rec = &st.Records[i]
			break
		}
	}
	if rec == nil {
		c.ocrSecretStatProp.Set("未找到 OCR 密钥槽位 · 后端 " + firstNonEmpty(st.Backend, "unknown"))
		c.ocrSecretClearProp.Set(false)
		return
	}
	c.ocrSecretClearProp.Set(st.Available && rec.Stored)
	switch rec.ActiveSource {
	case "credential_manager":
		c.ocrSecretStatProp.Set("已保存到安全凭据库 (" + firstNonEmpty(st.Backend, "Credential Manager") + ")")
	case "environment":
		if rec.Stored {
			c.ocrSecretStatProp.Set("环境变量优先生效（凭据库亦已保存）")
		} else {
			c.ocrSecretStatProp.Set("使用环境变量中的密钥 (" + strings.Join(rec.EnvNames, " / ") + ")")
		}
	default:
		if !st.Available {
			c.ocrSecretStatProp.Set("当前平台无可用安全凭据存储 (" + firstNonEmpty(st.Backend, "unsupported") + ")")
		} else {
			c.ocrSecretStatProp.Set("尚未配置密钥")
		}
	}
}

func (c *controller) handleSaveOCRSecret() {
	if c.deps.Secrets == nil {
		c.showBanner("安全凭据服务不可用", fluiduiapp.ColorDanger)
		return
	}
	val := strings.TrimSpace(c.ocrSecretInputProp.Get())
	if val == "" {
		c.showBanner("请输入有效的 API Key", fluiduiapp.ColorDanger)
		return
	}
	res := c.deps.Secrets.SaveSecret(secrets.SaveSecretRequest{
		Kind:  "ai_api_key",
		Value: val,
	})
	c.refreshSecretsStatus()
	if res.OK {
		c.ocrSecretInputProp.Set("")
		c.showBanner(firstNonEmpty(res.Message, "密钥已安全保存"), fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner(firstNonEmpty(res.Message, "保存密钥失败"), fluiduiapp.ColorDanger)
	}
}

func (c *controller) handleClearOCRSecret() {
	if c.deps.Secrets == nil {
		c.showBanner("安全凭据服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.mu.Lock()
	if !c.clearSecretArmed {
		c.clearSecretArmed = true
		if c.clearSecretTimer != nil {
			c.clearSecretTimer.Stop()
		}
		c.clearSecretTimer = time.AfterFunc(armedWindowDuration, func() {
			c.disarmClearSecret()
		})
		c.mu.Unlock()
		c.clearSecretBtnLabelProp.Set("确认清除密钥")
		c.clearSecretBtnVarProp.Set(fluidui.Destructive)
		c.showBanner("再次点击以确认清除已保存的 OCR API Key", fluiduiapp.ColorWarning)
		return
	}
	c.clearSecretArmed = false
	if c.clearSecretTimer != nil {
		c.clearSecretTimer.Stop()
		c.clearSecretTimer = nil
	}
	c.mu.Unlock()

	c.clearSecretBtnLabelProp.Set("清除密钥")
	c.clearSecretBtnVarProp.Set(fluidui.Outline)

	res := c.deps.Secrets.ClearSecret(secrets.ClearSecretRequest{
		Kind:    "ai_api_key",
		Confirm: true,
	})
	c.refreshSecretsStatus()
	if res.OK {
		c.showBanner(firstNonEmpty(res.Message, "密钥已清除"), fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner(firstNonEmpty(res.Message, "清除密钥失败"), fluiduiapp.ColorDanger)
	}
}

func (c *controller) disarmClearSecret() {
	c.mu.Lock()
	c.clearSecretArmed = false
	c.clearSecretTimer = nil
	c.mu.Unlock()
	c.clearSecretBtnLabelProp.Set("清除密钥")
	c.clearSecretBtnVarProp.Set(fluidui.Outline)
}

func (c *controller) refreshOCRStatus() {
	if c.deps.OCR == nil {
		c.ocrEngineAvailProp.Set("未接入")
		c.ocrEngineProvProp.Set("-")
		c.ocrEngineModeProp.Set("-")
		c.ocrEngineNoteProp.Set("OCR 服务未初始化。")
		return
	}
	st := c.deps.OCR.Status()
	if st.Available {
		c.ocrEngineAvailProp.Set("已就绪")
	} else {
		c.ocrEngineAvailProp.Set("不可用")
	}
	c.ocrEngineProvProp.Set(firstNonEmpty(st.Provider, "-"))
	c.ocrEngineModeProp.Set(firstNonEmpty(st.Mode, "-"))
	note := st.LastError
	if note == "" && st.PythonPath != "" {
		note = "本地 Python：" + st.PythonPath
	}
	if note == "" {
		note = "OCR 引擎运行正常。"
	}
	c.ocrEngineNoteProp.Set(note)
}
