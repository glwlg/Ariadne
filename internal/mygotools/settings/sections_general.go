package settingsui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/platform"
	"fancun/internal/settings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// ============================================================================
// Section 1: 通用与更新
// ============================================================================

func (c *controller) renderGeneralSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "启动与外观", "配置 Fancun 的开机自启、静默启动与基础界面偏好。", func() {
		renderToggleRow(
			ctx, tk, "run-on-startup",
			"开机自启",
			"登录 Windows 时自动在后台启动 Fancun，并驻留系统托盘。",
			&c.runOnStartup,
			func(on bool) {
				if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
					s.General.RunOnStartup = on
				}); ok {
					c.refreshPlatformStatus()
					if on {
						c.toastSuccess("已开启开机自启（静默托盘模式）")
					} else {
						c.toastSuccess("已关闭开机自启")
					}
				}
			},
		)

		renderStatusRow(ctx, tk, "静默启动", st.silentStart, "", "")

		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "主题风格", func() {
				prev := c.theme
				field.Select(ctx.Key("theme"), &c.theme, field.SelectProps{
					Options: []field.SelectOption{
						{Value: "cloud-blue", Label: "云蓝（默认）"},
						{Value: "light-graphite", Label: "亮石墨（亮色）"},
						{Value: "professional-pink", Label: "专业粉（亮色）"},
					},
				}).AlignSelf(ui.Stretch).MinWidth(0)
				if c.theme != prev && strings.TrimSpace(c.theme) != "" {
					c.handleThemeStyleChanged(c.theme)
				}
			})

			renderLabeledField(ctx, tk, "显示语言", func() {
				prev := c.language
				field.Select(ctx.Key("language"), &c.language, field.SelectProps{
					Options: []field.SelectOption{
						{Value: "zh-CN", Label: "简体中文"},
						{Value: "en-US", Label: "English"},
					},
				}).AlignSelf(ui.Stretch).MinWidth(0)
				if c.language != prev && strings.TrimSpace(c.language) != "" {
					c.handleLanguageChanged(c.language)
				}
			})
		})

		ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, "明暗外观").FontSize(12).FontWeight(600).TextColor(tk.Text).Width(104).Shrink(0).SingleLine()
			ui.Row(ctx).Gap(8).Grow(1).Basis(0).MinWidth(0).Wrap().Children(func() {
				for _, m := range appearanceModes {
					variant := action.Default
					if c.appearanceMode == m.id {
						variant = action.Primary
					}
					btn := action.Button(ctx.Key("mode-"+m.id), m.label, action.ButtonProps{
						Variant: variant,
						Size:    theme.Small,
					})
					if btn.Clicked() {
						c.handleAppearanceModeChanged(m.id)
					}
				}
			})
		})

		mygoui.DividerH(ctx)

		ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, "恢复全部出厂默认配置（不会删除本地历史数据或安全密钥）。").
				FontSize(12).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0)
			resetLabel := "重置全部设置"
			if st.resetArmed {
				resetLabel = "确认重置全部设置"
			}
			if dangerButton(ctx.Key("reset-settings"), tk, resetLabel, st.resetArmed, false).Clicked() {
				c.handleResetSettingsClick()
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "应用版本与更新", "检查 GitHub Releases 最新版本并启动经过 SHA-256 校验的安装器。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "当前版本", st.appVersion)
			mygoui.StatCard(ctx, "更新状态", st.updateState)
		})
		ui.Text(ctx, st.updateDetail).FontSize(12).TextColor(tk.TextSecondary)
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			checkBtn := action.Button(ctx.Key("check-update"), "检查更新", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(!st.updateCanCheck)
			if checkBtn.Clicked() {
				c.handleCheckUpdates()
			}
			if st.updateShowInst {
				instBtn := action.Button(ctx.Key("install-update"), "下载并安装", action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Small,
				}).Disabled(!st.updateCanInst)
				if instBtn.Clicked() {
					c.handleDownloadAndInstallUpdate()
				}
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "诊断导出与应用控制", "快速导出本地诊断压缩包或查看应用退出入口状态。", func() {
		ui.Text(ctx, st.diagSummary).FontSize(12).TextColor(tk.TextSecondary)
		if st.diagHasPath {
			renderStatusRow(ctx, tk, "最近导出路径", st.diagPath, "", "")
		}
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("export-diag"), "导出诊断包", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.handleExportDiagnostics()
			}
			if st.diagHasPath {
				if action.Button(ctx.Key("copy-diag-path"), "复制导出路径", action.ButtonProps{
					Variant: action.Default,
					Size:    theme.Small,
				}).Clicked() {
					c.copyWithFeedback(st.diagPath, "诊断包路径已复制")
				}
			}
		})

		mygoui.DividerH(ctx)

		ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, st.quitStatus).FontSize(12).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0)
			if st.quitAvailable {
				if dangerButton(ctx.Key("quit-app"), tk, "退出应用", true, false).Clicked() {
					c.handleQuitApplication()
				}
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleThemeStyleChanged(val string) {
	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.General.Theme = val
	}); ok {
		mygoui.SetThemeMode(val)
		c.appearanceMode = "light"
		c.invalidate()
		c.toastSuccess("界面主题已保存")
	}
}

func (c *controller) handleAppearanceModeChanged(mode string) {
	c.appearanceMode = mode
	mygoui.SetThemeMode(mode)
	c.invalidate()
	switch mode {
	case "dark":
		c.toastSuccess("已切换为深色外观")
	case "system":
		c.toastSuccess("已切换为跟随系统外观")
	default:
		c.toastSuccess("已切换为浅色外观")
	}
}

func (c *controller) handleLanguageChanged(val string) {
	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.General.Language = val
	}); ok {
		c.toastSuccess("界面语言已保存")
	}
}

func (c *controller) handleResetSettingsClick() {
	if c.deps.Settings == nil {
		c.toastError("设置服务不可用")
		return
	}
	c.statusMu.Lock()
	armed := c.status.resetArmed
	if !armed {
		c.status.resetArmed = true
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.resetTimer != nil {
			c.resetTimer.Stop()
		}
		c.resetTimer = time.AfterFunc(armedWindowDuration, c.disarmReset)
		c.mu.Unlock()

		c.invalidate()
		c.toastWarning("再次点击以确认重置全部设置")
		return
	}
	c.status.resetArmed = false
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.resetTimer != nil {
		c.resetTimer.Stop()
		c.resetTimer = nil
	}
	c.mu.Unlock()

	updated := c.deps.Settings.ResetSettings()
	c.applySettingsToState(updated)
	mygoui.SetThemeMode(updated.General.Theme)
	c.appearanceMode = "light"
	c.refreshAuxStatus()
	c.invalidate()
	c.toastSuccess("已恢复全部默认设置")
}

func (c *controller) disarmReset() {
	c.mu.Lock()
	c.resetTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.resetArmed = false
	c.statusMu.Unlock()
	c.invalidate()
}

func (c *controller) refreshAppUpdateStatus() {
	if c.deps.AppUpdate == nil {
		c.statusMu.Lock()
		c.status.appVersion = "dev"
		c.status.updateState = "未接入更新服务"
		c.status.updateCanCheck = false
		c.status.updateCanInst = false
		c.status.updateShowInst = false
		c.statusMu.Unlock()
		return
	}
	st := c.deps.AppUpdate.Status()
	stateText := "可以检查更新"
	switch {
	case !st.Enabled:
		stateText = "开发构建未启用"
	case st.InstallerLaunched:
		stateText = "安装器已启动"
	case st.UpdateAvailable:
		stateText = "可更新至 " + firstNonEmpty(st.AvailableVersion, "新版本")
	case st.State == "up-to-date":
		stateText = "已是最新版本"
	}

	detail := firstNonEmpty(st.Message, st.ReleaseNotes, st.ArtifactName, "通过 GitHub Releases 检查 Fancun Windows 安装器")
	if st.LastError != "" {
		detail = st.LastError
	}

	c.statusMu.Lock()
	c.status.appVersion = firstNonEmpty(st.CurrentVersion, "dev")
	c.status.updateState = stateText
	c.status.updateDetail = detail
	c.status.updateCanCheck = st.CanCheck
	c.status.updateCanInst = st.CanInstall && !st.InstallerLaunched
	c.status.updateShowInst = st.UpdateAvailable || st.InstallerLaunched
	c.statusMu.Unlock()
}

func (c *controller) handleCheckUpdates() {
	if c.deps.AppUpdate == nil {
		c.toastError("更新服务不可用")
		return
	}
	c.statusMu.Lock()
	c.status.updateCanCheck = false
	c.status.updateState = "检查中..."
	c.statusMu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.AppUpdate.CheckForUpdates()
		c.refreshAppUpdateStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "更新检查完成"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "检查更新失败"))
		}
	}()
}

func (c *controller) handleDownloadAndInstallUpdate() {
	if c.deps.AppUpdate == nil {
		c.toastError("更新服务不可用")
		return
	}
	c.statusMu.Lock()
	c.status.updateCanInst = false
	c.status.updateState = "下载校验中..."
	c.statusMu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.AppUpdate.DownloadAndLaunchInstaller()
		c.refreshAppUpdateStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "更新安装器已启动"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "下载或启动安装器失败"))
		}
	}()
}

func (c *controller) handleExportDiagnostics() {
	if c.deps.Platform == nil {
		c.toastError("平台诊断服务不可用")
		return
	}
	go func() {
		res := c.deps.Platform.ExportDiagnostics()
		if res.OK {
			c.statusMu.Lock()
			c.status.diagPath = res.Path
			c.status.diagHasPath = strings.TrimSpace(res.Path) != ""
			c.status.diagSummary = fmt.Sprintf("已导出 %s（包含 %d 项诊断数据）", mygoui.FormatBytes(res.Bytes), len(res.Included))
			c.statusMu.Unlock()
			c.invalidate()
			c.toastSuccess(firstNonEmpty(res.Message, "诊断包已导出"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "导出诊断包失败"))
		}
	}()
}

func (c *controller) handleQuitApplication() {
	if c.deps.Platform == nil {
		c.toastWarning("请从系统托盘菜单退出 Fancun")
		return
	}
	if quitter, ok := any(c.deps.Platform).(interface{ QuitApplication() }); ok {
		quitter.QuitApplication()
		return
	}
	c.toastWarning("当前运行态请通过系统托盘菜单退出 Fancun")
}

func (c *controller) copyWithFeedback(text string, successMsg string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if c.deps.CopyText == nil {
		c.toastWarning("剪贴板复制不可用")
		return
	}
	if c.deps.CopyText(text) {
		c.toastSuccess(successMsg)
	} else {
		c.toastError("复制失败")
	}
}

// ============================================================================
// Section 2: 快捷键
// ============================================================================

func (c *controller) renderHotkeysSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "全局快捷键设置", "输入修饰键组合（如 alt+q、ctrl+shift+a）或功能键（F1-F24），保存后立即重新注册。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "唤起启动器", func() {
				field.Input(ctx.Key("hk-toggle"), &c.hkToggle, field.InputProps{
					Placeholder: "alt+q",
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "区域截图", func() {
				field.Input(ctx.Key("hk-shot"), &c.hkScreenshot, field.InputProps{
					Placeholder: "alt+a",
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "剪贴板贴图", func() {
				field.Input(ctx.Key("hk-pin"), &c.hkPinClip, field.InputProps{
					Placeholder: "alt+v",
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-hotkeys"), "保存快捷键", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Clicked() {
				c.handleSaveHotkeys()
			}
			if action.Button(ctx.Key("retry-hotkeys"), "重试注册快捷键", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.handleRetryHotkeys()
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "当前注册状态", "展示 Windows 全局热键的实际接管情况。", func() {
		tagFor := func(ok bool) (string, display.TagColor) {
			if ok {
				return "已注册", display.TagSuccess
			}
			return "未注册", display.TagWarning
		}
		tLabel, tColor := tagFor(st.hkToggleReg)
		sLabel, sColor := tagFor(st.hkShotReg)
		pLabel, pColor := tagFor(st.hkPinReg)

		renderStatusRow(ctx, tk, "唤起启动器", st.hkToggleStat, tLabel, tColor)
		renderStatusRow(ctx, tk, "区域截图", st.hkShotStat, sLabel, sColor)
		renderStatusRow(ctx, tk, "剪贴板贴图", st.hkPinStat, pLabel, pColor)

		if st.hkHasError {
			ui.Text(ctx, st.hkError).FontSize(12).TextColor(tk.Error)
		}

		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("refresh-hotkeys"), "刷新热键状态", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshPlatformStatus()
				c.invalidate()
				c.toastSuccess("快捷键状态已刷新")
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleSaveHotkeys() {
	toggle := normalizeHotkeyText(c.hkToggle)
	shot := normalizeHotkeyText(c.hkScreenshot)
	pin := normalizeHotkeyText(c.hkPinClip)

	if errMsg := validateHotkeys(toggle, shot, pin); errMsg != "" {
		c.toastError(errMsg)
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
	c.invalidate()
	st := c.snapshotStatus()
	if st.hkHasError {
		c.toastError("快捷键已保存，但注册存在冲突：" + st.hkError)
		return
	}
	c.toastSuccess("快捷键已保存并应用")
}

func (c *controller) handleRetryHotkeys() {
	if c.deps.Platform != nil {
		if retrier, ok := any(c.deps.Platform).(interface{ RetryHotkeyRegistration() platform.ShellStatus }); ok {
			shell := retrier.RetryHotkeyRegistration()
			c.applyShellStatus(shell)
			c.invalidate()
			if shell.LastError != "" {
				c.toastError("重试注册失败：" + shell.LastError)
			} else {
				c.toastSuccess("全局快捷键重试注册完成")
			}
			return
		}
	}

	if c.deps.Settings != nil {
		current := c.deps.Settings.GetSettings()
		_ = c.deps.Settings.UpdateSettings(current)
	}
	if c.deps.Platform != nil {
		st := c.deps.Platform.Status()
		if !st.LegacyRuntime.ProcessRunning {
			res := c.deps.Platform.ResolveLegacyConflict(platform.LegacyHandoffRequest{Confirm: true})
			c.applyShellStatus(res.Shell)
			c.invalidate()
			if res.Shell.LastError != "" {
				c.toastError("快捷键重试未完全成功：" + res.Shell.LastError)
				return
			}
			c.toastSuccess("全局快捷键已重试注册")
			return
		}
	}
	c.refreshPlatformStatus()
	c.invalidate()
	c.toastSuccess("已重新触发快捷键注册")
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

func (c *controller) renderPluginsSection(ctx *ui.Context, tk *theme.Tokens, _ auxState) {
	if len(c.pluginRows) == 0 {
		mygoui.SectionCard(ctx, "内置插件管理", "当前未加载到可用插件清单。", func() {
			ui.Text(ctx, "请确认插件服务已正确挂载。").FontSize(12.5).TextColor(tk.TextSecondary)
		}).MinWidth(0)
		return
	}

	mygoui.SectionCard(ctx, "内置插件管理", "按需启用或停用启动器内置插件与工具入口。", func() {
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, "启停插件会立即影响启动器搜索补全与命令执行。").
				FontSize(12).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0)
			display.Tag(ctx, c.pluginSummary, display.TagProps{
				Variant: display.TagFilled,
				Color:   display.TagInfo,
				Size:    theme.Small,
			}).Shrink(0)
		})

		for i := range c.pluginRows {
			row := &c.pluginRows[i]
			ui.Row(ctx.Key("plugin-"+row.manifest.ID)).
				Padding(10, 12).
				Gap(12).
				AlignItems(ui.Center).
				Radius(tk.BorderRadius).
				Background(tk.FillQuaternary).
				Border(1, tk.BorderSecondary).
				AlignSelf(ui.Stretch).
				MinWidth(0).
				Shrink(0).
				Children(func() {
					ui.Column(ctx).Gap(4).Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(ctx, mygoui.SingleLineText(row.manifest.Name)).
							FontSize(13).FontWeight(600).TextColor(tk.Text).SingleLine()
						if desc := mygoui.SingleLineText(row.manifest.Description); desc != "" {
							ui.Text(ctx, desc).FontSize(12).TextColor(tk.TextSecondary)
						}
						if len(row.manifest.Keywords) > 0 || strings.TrimSpace(row.manifest.CommandSchema.Usage) != "" {
							ui.Row(ctx).Gap(6).AlignItems(ui.Center).Wrap().MinWidth(0).Children(func() {
								for _, kw := range row.manifest.Keywords {
									if trimmed := strings.TrimSpace(kw); trimmed != "" {
										display.Tag(ctx.Key("kw-"+trimmed), trimmed, display.TagProps{
											Variant: display.TagOutlined,
											Color:   display.TagBlue,
											Size:    theme.Small,
										})
									}
								}
								if usage := strings.TrimSpace(row.manifest.CommandSchema.Usage); usage != "" {
									ui.Text(ctx, "用法："+mygoui.SingleLineText(usage)).
										FontSize(11.5).TextColor(tk.TextTertiary).SingleLine()
								}
							})
						}
					})

					prev := row.enabled
					choice.Switch(ctx, &row.enabled, choice.SwitchProps{}).Label(row.manifest.Name).Shrink(0)
					if row.enabled != prev {
						c.setPluginEnabled(row.manifest.ID, row.manifest.Name, row.enabled)
					}
				})
		}
	}).MinWidth(0)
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
		c.toastSuccess("已启用插件：" + name)
	} else {
		c.toastSuccess("已停用插件：" + name)
	}
}
