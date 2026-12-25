package settingsui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/platform"
	"fancun/internal/settings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// ============================================================================
// Section 1: 通用与更新
// ============================================================================

func (c *controller) buildGeneralSection() fluidui.Element {
	themeSelect := fluidui.Select().
		Options([]fluidui.SelectOption{
			{Value: "cloud-blue", Label: "云蓝（默认）"},
			{Value: "light-graphite", Label: "亮石墨（亮色）"},
			{Value: "professional-pink", Label: "专业粉（亮色）"},
		}).
		BindValue(c.themeProp).
		OnChange(func(val string) {
			if c.syncing.Load() || strings.TrimSpace(val) == "" {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
				s.General.Theme = val
			}); ok {
				c.showBanner("界面主题已保存", fluiduiapp.ColorPrimaryInk)
			}
		}).
		Fluid()

	langSelect := fluidui.Select().
		Options([]fluidui.SelectOption{
			{Value: "zh-CN", Label: "简体中文"},
			{Value: "en-US", Label: "English"},
		}).
		BindValue(c.languageProp).
		OnChange(func(val string) {
			if c.syncing.Load() || strings.TrimSpace(val) == "" {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
				s.General.Language = val
			}); ok {
				c.showBanner("界面语言已保存", fluiduiapp.ColorPrimaryInk)
			}
		}).
		Fluid()

	generalCard := sectionCard(
		"启动与外观",
		"配置 Fancun 的开机自启、静默启动与基础界面偏好。",
		toggleRow(
			"开机自启",
			"登录 Windows 时自动在后台启动 Fancun，并驻留系统托盘。",
			c.runOnStartupProp,
			func(on bool) {
				if c.syncing.Load() {
					return
				}
				if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
					s.General.RunOnStartup = on
				}); ok {
					c.refreshPlatformStatus()
					if on {
						c.showBanner("已开启开机自启（静默托盘模式）", fluiduiapp.ColorPrimaryInk)
					} else {
						c.showBanner("已关闭开机自启", fluiduiapp.ColorPrimaryInk)
					}
				}
			},
		),
		statusLine("静默启动", c.silentStartProp),
		fluidui.FlexRow(
			labeledControl("主题风格", themeSelect),
			labeledControl("显示语言", langSelect),
		).Gap(12).NoShrink(),
		fluidui.FlexRow(
			fluidui.Text("恢复全部出厂默认配置（不会删除本地历史数据或安全密钥）。").FontSize(12).Muted().Grow(1),
			fluidui.Button("重置全部设置").
				ID("settings-reset-btn").
				Variant(fluidui.Outline).
				Small().
				BindText(c.resetBtnLabelProp).
				OnClick(c.handleResetSettingsClick),
		).Gap(12).Align(fluidui.AlignCenter).NoShrink(),
	)

	updateCard := sectionCard(
		"应用版本与更新",
		"检查 GitHub Releases 最新版本并启动经过 SHA-256 校验的安装器。",
		fluidui.FlexRow(
			fluiduiapp.StatCard("当前版本", c.appVersionProp),
			fluiduiapp.StatCard("更新状态", c.updateStateProp),
		).Gap(12).NoShrink(),
		fluidui.Text("").BindText(c.updateDetailProp).FontSize(12).Muted(),
		fluidui.FlexRow(
			fluidui.Button("检查更新").
				Variant(fluidui.Outline).
				Small().
				BindEnabled(c.updateCanCheckProp).
				OnClick(c.handleCheckUpdates),
			fluidui.Button("下载并安装").
				Variant(fluidui.Default).
				Small().
				BindVisible(c.updateShowInstProp).
				BindEnabled(c.updateCanInstProp).
				OnClick(c.handleDownloadAndInstallUpdate),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	)

	opsCard := sectionCard(
		"诊断导出与应用控制",
		"快速导出本地诊断压缩包或查看应用退出入口状态。",
		fluidui.Text("").BindText(c.diagSummaryProp).FontSize(12).Muted(),
		statusLine("最近导出路径", c.diagPathProp).BindVisible(c.diagHasPathProp),
		fluidui.FlexRow(
			fluidui.Button("导出诊断包").
				Variant(fluidui.Secondary).
				Small().
				OnClick(c.handleExportDiagnostics),
			fluidui.Button("复制导出路径").
				Variant(fluidui.Outline).
				Small().
				BindVisible(c.diagHasPathProp).
				OnClick(func() {
					c.copyWithFeedback(c.diagPathProp.Get(), "诊断包路径已复制")
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
		fluiduiapp.DividerH(),
		fluidui.FlexRow(
			fluidui.Text("").BindText(c.quitStatusProp).FontSize(12).Muted().Grow(1),
			fluidui.Button("退出应用").
				Variant(fluidui.Destructive).
				Small().
				BindVisible(c.quitAvailableProp).
				OnClick(c.handleQuitApplication),
		).Gap(12).Align(fluidui.AlignCenter).NoShrink(),
	)

	return fluidui.FlexColumn(generalCard, updateCard, opsCard).Gap(14)
}

func (c *controller) handleResetSettingsClick() {
	if c.deps.Settings == nil {
		c.showBanner("设置服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.mu.Lock()
	if !c.resetArmed {
		c.resetArmed = true
		if c.resetTimer != nil {
			c.resetTimer.Stop()
		}
		c.resetTimer = time.AfterFunc(armedWindowDuration, func() {
			c.disarmReset()
		})
		c.mu.Unlock()
		c.resetBtnLabelProp.Set("确认重置全部设置")
		c.resetBtnVarProp.Set(fluidui.Destructive)
		c.showBanner("再次点击以确认重置全部设置", fluiduiapp.ColorWarning)
		return
	}
	c.resetArmed = false
	if c.resetTimer != nil {
		c.resetTimer.Stop()
		c.resetTimer = nil
	}
	c.mu.Unlock()

	c.resetBtnLabelProp.Set("重置全部设置")
	c.resetBtnVarProp.Set(fluidui.Outline)

	updated := c.deps.Settings.ResetSettings()
	c.applySettingsToProps(updated)
	c.refreshAuxStatus()
	c.showBanner("已恢复全部默认设置", fluiduiapp.ColorPrimaryInk)
}

func (c *controller) disarmReset() {
	c.mu.Lock()
	c.resetArmed = false
	c.resetTimer = nil
	c.mu.Unlock()
	c.resetBtnLabelProp.Set("重置全部设置")
	c.resetBtnVarProp.Set(fluidui.Outline)
}

func (c *controller) refreshAppUpdateStatus() {
	if c.deps.AppUpdate == nil {
		c.appVersionProp.Set("dev")
		c.updateStateProp.Set("未接入更新服务")
		c.updateCanCheckProp.Set(false)
		c.updateCanInstProp.Set(false)
		c.updateShowInstProp.Set(false)
		return
	}
	st := c.deps.AppUpdate.Status()
	c.appVersionProp.Set(firstNonEmpty(st.CurrentVersion, "dev"))
	switch {
	case !st.Enabled:
		c.updateStateProp.Set("开发构建未启用")
	case st.InstallerLaunched:
		c.updateStateProp.Set("安装器已启动")
	case st.UpdateAvailable:
		c.updateStateProp.Set("可更新至 " + firstNonEmpty(st.AvailableVersion, "新版本"))
	case st.State == "up-to-date":
		c.updateStateProp.Set("已是最新版本")
	default:
		c.updateStateProp.Set("可以检查更新")
	}

	detail := firstNonEmpty(st.Message, st.ReleaseNotes, st.ArtifactName, "通过 GitHub Releases 检查 Fancun Windows 安装器")
	if st.LastError != "" {
		detail = st.LastError
	}
	c.updateDetailProp.Set(detail)
	c.updateCanCheckProp.Set(st.CanCheck)
	c.updateCanInstProp.Set(st.CanInstall && !st.InstallerLaunched)
	c.updateShowInstProp.Set(st.UpdateAvailable || st.InstallerLaunched)
}

func (c *controller) handleCheckUpdates() {
	if c.deps.AppUpdate == nil {
		c.showBanner("更新服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.updateCanCheckProp.Set(false)
	c.updateStateProp.Set("检查中...")
	go func() {
		res := c.deps.AppUpdate.CheckForUpdates()
		c.refreshAppUpdateStatus()
		if res.OK {
			c.showBanner(firstNonEmpty(res.Message, "更新检查完成"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "检查更新失败"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) handleDownloadAndInstallUpdate() {
	if c.deps.AppUpdate == nil {
		c.showBanner("更新服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.updateCanInstProp.Set(false)
	c.updateStateProp.Set("下载校验中...")
	go func() {
		res := c.deps.AppUpdate.DownloadAndLaunchInstaller()
		c.refreshAppUpdateStatus()
		if res.OK {
			c.showBanner(firstNonEmpty(res.Message, "更新安装器已启动"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "下载或启动安装器失败"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) handleExportDiagnostics() {
	if c.deps.Platform == nil {
		c.showBanner("平台诊断服务不可用", fluiduiapp.ColorDanger)
		return
	}
	go func() {
		res := c.deps.Platform.ExportDiagnostics()
		if res.OK {
			c.diagPathProp.Set(res.Path)
			c.diagHasPathProp.Set(strings.TrimSpace(res.Path) != "")
			c.diagSummaryProp.Set(fmt.Sprintf("已导出 %s（包含 %d 项诊断数据）", fluiduiapp.FormatBytes(res.Bytes), len(res.Included)))
			c.showBanner(firstNonEmpty(res.Message, "诊断包已导出"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "导出诊断包失败"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) handleQuitApplication() {
	if c.deps.Platform == nil {
		c.showBanner("请从系统托盘菜单退出 Fancun", fluiduiapp.ColorWarning)
		return
	}
	if quitter, ok := any(c.deps.Platform).(interface{ QuitApplication() }); ok {
		quitter.QuitApplication()
		return
	}
	c.showBanner("当前运行态请通过系统托盘菜单退出 Fancun", fluiduiapp.ColorWarning)
}

func (c *controller) copyWithFeedback(text string, successMsg string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if c.deps.CopyText == nil {
		c.showBanner("剪贴板复制不可用", fluiduiapp.ColorWarning)
		return
	}
	if c.deps.CopyText(text) {
		c.showBanner(successMsg, fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner("复制失败", fluiduiapp.ColorDanger)
	}
}

// ============================================================================
// Section 2: 快捷键
// ============================================================================

func (c *controller) buildHotkeysSection() fluidui.Element {
	configCard := sectionCard(
		"全局快捷键设置",
		"输入修饰键组合（如 alt+q、ctrl+shift+a）或功能键（F1-F24），保存后立即重新注册。",
		fluidui.FlexRow(
			labeledControl("唤起启动器", fluidui.Input().Placeholder("alt+q").BindValue(c.hkToggleProp).Fluid()),
			labeledControl("区域截图", fluidui.Input().Placeholder("alt+a").BindValue(c.hkScreenshotProp).Fluid()),
			labeledControl("剪贴板贴图", fluidui.Input().Placeholder("alt+v").BindValue(c.hkPinClipProp).Fluid()),
		).Gap(12).NoShrink(),
		fluidui.FlexRow(
			fluidui.Button("保存快捷键").
				Variant(fluidui.Default).
				Small().
				OnClick(c.handleSaveHotkeys),
			fluidui.Button("重试注册快捷键").
				Variant(fluidui.Outline).
				Small().
				OnClick(c.handleRetryHotkeys),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	)

	statusCard := sectionCard(
		"当前注册状态",
		"展示 Windows 全局热键的实际接管情况。",
		statusLine("唤起启动器", c.hkToggleStatProp),
		statusLine("区域截图", c.hkShotStatProp),
		statusLine("剪贴板贴图", c.hkPinStatProp),
		fluidui.Text("").
			BindText(c.hkErrorProp).
			BindVisible(c.hkHasErrorProp).
			FontSize(12).
			Color(fluiduiapp.ColorDanger),
		fluidui.FlexRow(
			fluidui.Button("刷新热键状态").
				Variant(fluidui.Secondary).
				Small().
				OnClick(func() {
					c.refreshPlatformStatus()
					c.showBanner("快捷键状态已刷新", fluiduiapp.ColorPrimaryInk)
				}),
		).NoShrink(),
	)

	return fluidui.FlexColumn(configCard, statusCard).Gap(14)
}

func (c *controller) handleSaveHotkeys() {
	toggle := normalizeHotkeyText(c.hkToggleProp.Get())
	shot := normalizeHotkeyText(c.hkScreenshotProp.Get())
	pin := normalizeHotkeyText(c.hkPinClipProp.Get())

	if errMsg := validateHotkeys(toggle, shot, pin); errMsg != "" {
		c.showBanner(errMsg, fluiduiapp.ColorDanger)
		return
	}
	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.Hotkeys.ToggleWindow = toggle
		s.Hotkeys.Screenshot = shot
		s.Hotkeys.PinClipboard = pin
	}); !ok {
		return
	}
	c.refreshPlatformStatus()
	if c.hkHasErrorProp.Get() {
		c.showBanner("快捷键已保存，但注册存在冲突："+c.hkErrorProp.Get(), fluiduiapp.ColorDanger)
		return
	}
	c.showBanner("快捷键已保存并应用", fluiduiapp.ColorPrimaryInk)
}

func (c *controller) handleRetryHotkeys() {
	if c.deps.Platform != nil {
		if retrier, ok := any(c.deps.Platform).(interface{ RetryHotkeyRegistration() platform.ShellStatus }); ok {
			shell := retrier.RetryHotkeyRegistration()
			c.applyShellStatus(shell)
			if shell.LastError != "" {
				c.showBanner("重试注册失败："+shell.LastError, fluiduiapp.ColorDanger)
			} else {
				c.showBanner("全局快捷键重试注册完成", fluiduiapp.ColorPrimaryInk)
			}
			return
		}
	}

	// Re-apply current settings so the shell hotkey change handler re-registers all hotkeys.
	if c.deps.Settings != nil {
		current := c.deps.Settings.GetSettings()
		_ = c.deps.Settings.UpdateSettings(current)
	}
	// If no legacy process is running, ResolveLegacyConflict safely invokes platform's hotkeyRetry hook.
	if c.deps.Platform != nil {
		st := c.deps.Platform.Status()
		if !st.LegacyRuntime.ProcessRunning {
			res := c.deps.Platform.ResolveLegacyConflict(platform.LegacyHandoffRequest{Confirm: true})
			c.applyShellStatus(res.Shell)
			if res.Shell.LastError != "" {
				c.showBanner("快捷键重试未完全成功："+res.Shell.LastError, fluiduiapp.ColorDanger)
				return
			}
			c.showBanner("全局快捷键已重试注册", fluiduiapp.ColorPrimaryInk)
			return
		}
	}
	c.refreshPlatformStatus()
	c.showBanner("已重新触发快捷键注册", fluiduiapp.ColorPrimaryInk)
}

func normalizeHotkeyText(raw string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "+")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, "+")
}

func validateHotkeys(toggle, shot, pin string) string {
	if toggle == "" || shot == "" || pin == "" {
		return "快捷键不能为空，请填写如 alt+q 的组合键"
	}
	if toggle == shot || toggle == pin || shot == pin {
		return "三个全局快捷键不能重复"
	}
	return ""
}

// ============================================================================
// Section 3: 插件
// ============================================================================

func (c *controller) buildPluginsSection() fluidui.Element {
	if len(c.pluginRows) == 0 {
		return sectionCard(
			"内置插件管理",
			"当前未加载到可用插件清单。",
			fluidui.Text("请确认插件服务已正确挂载。").FontSize(12.5).Muted(),
		)
	}

	rows := make([]fluidui.Element, 0, len(c.pluginRows)+1)
	rows = append(rows,
		fluidui.FlexRow(
			fluidui.Text("启停插件会立即影响启动器搜索补全与命令执行。").FontSize(12).Muted().Grow(1),
			fluidui.NewBadge("0 / 0 启用", fluidui.Secondary).BindText(c.pluginSummaryProp).NoShrink(),
		).Align(fluidui.AlignCenter).Gap(8).NoShrink(),
	)

	for _, entry := range c.pluginRows {
		row := entry
		kwText := "关键词：" + strings.Join(row.manifest.Keywords, " / ")
		if usage := strings.TrimSpace(row.manifest.CommandSchema.Usage); usage != "" {
			kwText += "  ·  用法：" + usage
		}
		infoCol := fluidui.FlexColumn(
			fluidui.Text(row.manifest.Name).FontSize(13).Weight(600).Color(fluiduiapp.ColorForeground),
			fluidui.Text(row.manifest.Description).FontSize(12).Muted(),
			fluidui.Text(kwText).FontSize(11.5).Color(fluiduiapp.ColorPrimaryInk).WithFontFamily(fluidui.MonospaceFont).Truncate(true),
		).Gap(2).Grow(1).MinWidth(fluidui.Px(0))

		sw := fluidui.Switch().
			BindChecked(row.enabled).
			OnChange(func(on bool) {
				if c.syncing.Load() {
					return
				}
				c.setPluginEnabled(row.manifest.ID, row.manifest.Name, on)
			}).
			NoShrink()

		rows = append(rows,
			fluidui.FlexRow(infoCol, sw).
				Padding(10, 12).
				Gap(12).
				Align(fluidui.AlignCenter).
				Radius(8).
				Background(fluidui.Solid(fluiduiapp.ColorShellBg)).
				Border(1, fluidui.Solid(fluiduiapp.ColorBorder)).
				NoShrink(),
		)
	}

	return sectionCard("内置插件管理", "按需启用或停用启动器内置插件与工具入口。", rows...)
}

func (c *controller) setPluginEnabled(id string, name string, on bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	updated, ok := c.mutateSettings(func(s *settings.AppSettings) {
		cloned := make(map[string]bool, len(s.Plugins.Enabled)+1)
		for k, v := range s.Plugins.Enabled {
			cloned[k] = v
		}
		cloned[key] = on
		s.Plugins.Enabled = cloned
	})
	if !ok {
		return
	}
	if c.deps.Plugins != nil {
		c.deps.Plugins.ApplyEnabled(updated.Plugins.Enabled)
	}
	if on {
		c.showBanner("已启用插件："+name, fluiduiapp.ColorPrimaryInk)
	} else {
		c.showBanner("已停用插件："+name, fluiduiapp.ColorPrimaryInk)
	}
}
