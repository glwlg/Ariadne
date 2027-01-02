package settingsui

import (
	"fmt"
	"strings"
	"time"

	"fancun/internal/appupdate"
	"fancun/internal/mygoui"
	"fancun/internal/settings"
	"fancun/internal/shell"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// Section 1: 通用与更新
// ============================================================================

func (c *controller) renderGeneralSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("启动与外观", "配置 Fancun 的开机自启、静默启动与基础界面偏好。", func() {
		renderToggleRow(
			"开机自启",
			"登录系统时自动在后台启动 Fancun，并驻留系统托盘。",
			vs.runOnStartup,
			func(on bool) {
				if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
					cfg.General.RunOnStartup = on
				}); ok {
					syncOnUI()
					c.runAsyncStatus(c.refreshPlatformStatus)
					if on {
						c.toastSuccess("已开启开机自启（静默托盘模式）")
					} else {
						c.toastSuccess("已关闭开机自启")
					}
				}
			},
		)

		ui.Dynamic(func() {
			st := vs.status.Get()
			renderStatusRow("静默启动", st.silentStart, "", mygoui.TagDefault)
		})

		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("主题风格", func() {
				ui.SelectNamed(vs.theme, []string{"cloud-blue", "light-graphite", "professional-pink"}, func(v string) string {
					switch v {
					case "light-graphite":
						return "亮石墨（亮色）"
					case "professional-pink":
						return "专业粉（亮色）"
					default:
						return "云蓝（默认）"
					}
				}).Label("主题风格").OnChange(func() {
					if val := strings.TrimSpace(vs.theme.Peek()); val != "" {
						c.handleThemeStyleChanged(val)
						syncOnUI()
					}
				}).Style(s.Width(s.Fill), s.MinWidth(0))
			})

			renderLabeledField("显示语言", func() {
				ui.SelectNamed(vs.language, []string{"zh-CN", "en-US"}, func(v string) string {
					if v == "en-US" {
						return "English"
					}
					return "简体中文"
				}).Label("显示语言").OnChange(func() {
					if val := strings.TrimSpace(vs.language.Peek()); val != "" {
						c.handleLanguageChanged(val)
						syncOnUI()
					}
				}).Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			ui.Text("明暗外观").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.Width(104), s.NoShrink(true), s.NoWrap(true))
			ui.Dynamic(func() {
				cur := vs.appearanceMode.Get()
				ui.Row().Style(s.Gap(8), s.Grow(1), s.Basis(0), s.MinWidth(0), s.Wrap(true)).Children(func() {
					for _, m := range appearanceModes {
						mode := m
						variant := mygoui.BtnDefault
						if cur == mode.id {
							variant = mygoui.BtnPrimary
						}
						mygoui.Button(mode.label, mygoui.ButtonProps{
							Variant: variant,
							Size:    mygoui.SizeSmall,
							OnClick: func() {
								c.handleAppearanceModeChanged(mode.id)
								syncOnUI()
							},
						})
					}
				})
			})
		})

		mygoui.DividerH()

		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
				ui.Text("恢复全部出厂默认配置（不会删除本地历史数据或安全密钥）。").Style(
					s.FontSize(12),
					s.TextColor(s.Palette.TextMuted),
					s.Grow(1),
					s.Basis(0),
					s.MinWidth(0),
				)
				resetLabel := "重置全部设置"
				if st.resetArmed {
					resetLabel = "确认重置全部设置"
				}
				dangerButton(resetLabel, st.resetArmed, false, func() {
					c.handleResetSettingsClick()
					syncOnUI()
				})
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("应用版本与更新", "检查 GitHub Releases 最新版本并启动经过 SHA-256 校验的安装器。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.StatCard("当前版本", st.appVersion)
					mygoui.StatCard("更新状态", st.updateState)
				})
				ui.Text(st.updateDetail).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("检查更新", mygoui.ButtonProps{
						Variant:  mygoui.BtnDefault,
						Size:     mygoui.SizeSmall,
						Disabled: !st.updateCanCheck,
						OnClick: func() {
							c.handleCheckUpdates()
							syncOnUI()
						},
					})
					if st.updateShowInst {
						mygoui.Button("下载并安装", mygoui.ButtonProps{
							Variant:  mygoui.BtnPrimary,
							Size:     mygoui.SizeSmall,
							Disabled: !st.updateCanInst,
							OnClick: func() {
								c.handleDownloadAndInstallUpdate()
								syncOnUI()
							},
						})
					}
				})
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("诊断导出与应用控制", "快速导出本地诊断压缩包或查看应用退出入口状态。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Text(st.diagSummary).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				if st.diagHasPath {
					renderStatusRow("最近导出路径", st.diagPath, "", mygoui.TagDefault)
				}
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("导出诊断包", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: c.handleExportDiagnostics,
					})
					if st.diagHasPath {
						diagPath := st.diagPath
						mygoui.Button("复制导出路径", mygoui.ButtonProps{
							Variant: mygoui.BtnDefault,
							Size:    mygoui.SizeSmall,
							OnClick: func() {
								c.copyWithFeedback(diagPath, "诊断包路径已复制")
							},
						})
					}
				})

				mygoui.DividerH()

				ui.Row().Style(s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					ui.Text(st.quitStatus).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.Basis(0), s.MinWidth(0))
					if st.quitAvailable {
						quitLabel := "退出应用"
						if st.quitArmed {
							quitLabel = "确认退出应用"
						}
						dangerButton(quitLabel, st.quitArmed, false, func() {
							c.handleQuitApplication()
							syncOnUI()
						})
					}
				})
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handleThemeStyleChanged(val string) {
	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.General.Theme = val
	}); ok {
		mygoui.SetThemeMode(val)
		c.stateMu.Lock()
		c.appearanceMode = appearanceModeFromTheme(val)
		c.stateMu.Unlock()
		c.scheduleSync()
		c.toastSuccess("界面主题已保存")
	}
}

func (c *controller) handleAppearanceModeChanged(mode string) {
	normalized := appearanceModeFromTheme(mode)
	if c.deps.Settings != nil {
		if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
			cfg.General.Theme = normalized
		}); !ok {
			return
		}
	} else {
		c.stateMu.Lock()
		c.theme = normalized
		c.appearanceMode = normalized
		c.stateMu.Unlock()
	}
	mygoui.SetThemeMode(normalized)
	c.scheduleSync()
	switch normalized {
	case "dark":
		c.toastSuccess("已切换为深色外观并保存")
	case "system":
		c.toastSuccess("已切换为跟随系统外观并保存")
	default:
		c.toastSuccess("已切换为浅色外观并保存")
	}
}

func (c *controller) handleLanguageChanged(val string) {
	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.General.Language = val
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

		c.scheduleSync()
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
	c.scheduleSync()
	c.runAsyncStatus(c.refreshAuxStatus)
	c.toastSuccess("已恢复全部默认设置")
}

func (c *controller) disarmReset() {
	c.mu.Lock()
	c.resetTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.resetArmed = false
	c.statusMu.Unlock()
	c.scheduleSync()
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
	case st.State == string(appupdate.StateUpToDate):
		stateText = "已是最新版本"
	case st.State == string(appupdate.StateChecking):
		stateText = "检查中..."
	case st.State == string(appupdate.StateDownloading):
		stateText = "下载校验中..."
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
	c.scheduleSync()

	c.runAsyncStatus(func() {
		res := c.deps.AppUpdate.CheckForUpdates()
		c.refreshAppUpdateStatus()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "更新检查完成"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "检查更新失败"))
		}
	})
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
	c.scheduleSync()

	c.runAsyncStatus(func() {
		res := c.deps.AppUpdate.DownloadAndLaunchInstaller()
		c.refreshAppUpdateStatus()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "更新安装器已启动"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "下载或启动安装器失败"))
		}
	})
}

func (c *controller) handleExportDiagnostics() {
	if c.deps.Platform == nil {
		c.toastError("平台诊断服务不可用")
		return
	}
	c.runAsyncStatus(func() {
		res := c.deps.Platform.ExportDiagnostics()
		if res.OK {
			c.statusMu.Lock()
			c.status.diagPath = res.Path
			c.status.diagHasPath = strings.TrimSpace(res.Path) != ""
			c.status.diagSummary = fmt.Sprintf("已导出 %s（包含 %d 项诊断数据）", mygoui.FormatBytes(res.Bytes), len(res.Included))
			c.statusMu.Unlock()
			c.toastSuccess(firstNonEmpty(res.Message, "诊断包已导出"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "导出诊断包失败"))
		}
	})
}

func (c *controller) handleQuitApplication() {
	if !hasQuitApplication(c.deps.Platform) {
		c.toastWarning("当前运行态请通过系统托盘菜单退出 Fancun")
		return
	}

	c.statusMu.Lock()
	armed := c.status.quitArmed
	if !armed {
		c.status.quitArmed = true
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.quitTimer != nil {
			c.quitTimer.Stop()
		}
		c.quitTimer = time.AfterFunc(armedWindowDuration, c.disarmQuit)
		c.mu.Unlock()

		c.scheduleSync()
		c.toastWarning("再次点击以确认退出 Fancun")
		return
	}
	c.status.quitArmed = false
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.quitTimer != nil {
		c.quitTimer.Stop()
		c.quitTimer = nil
	}
	c.mu.Unlock()
	c.scheduleSync()

	c.deps.Platform.QuitApplication()
}

func (c *controller) disarmQuit() {
	c.mu.Lock()
	c.quitTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.quitArmed = false
	c.statusMu.Unlock()
	c.scheduleSync()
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

func (c *controller) renderHotkeysSection(vs *viewSignals, syncOnUI func()) {
	validateShortcut := func(ks ui.KeyShortcut) error {
		if ks.IsZero() {
			return nil
		}
		combo := shortcutToSettingString(ks)
		if _, err := shell.ParseHotkey(combo); err != nil {
			return fmt.Errorf("不支持的快捷键：%v", err)
		}
		return nil
	}

	mygoui.SectionCard("全局快捷键设置", "点击录制框后直接按下修饰键组合（如 Alt+Q、Ctrl+Shift+Space）或功能键（F1-F12），保存后立即重新注册。", func() {
		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("唤起启动器", func() {
				ui.ShortcutRecorder(vs.hkToggle).
					Label("唤起启动器").
					Placeholder("点击录制 (如 Alt+Q)").
					Validate(validateShortcut).
					OnChange(func() {
						c.stateMu.Lock()
						c.hkToggle = shortcutToSettingString(vs.hkToggle.Peek())
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("区域截图", func() {
				ui.ShortcutRecorder(vs.hkScreenshot).
					Label("区域截图").
					Placeholder("点击录制 (如 Alt+A)").
					Validate(validateShortcut).
					OnChange(func() {
						c.stateMu.Lock()
						c.hkScreenshot = shortcutToSettingString(vs.hkScreenshot.Peek())
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("剪贴板贴图", func() {
				ui.ShortcutRecorder(vs.hkPinClip).
					Label("剪贴板贴图").
					Placeholder("点击录制 (如 Alt+V)").
					Validate(validateShortcut).
					OnChange(func() {
						c.stateMu.Lock()
						c.hkPinClip = shortcutToSettingString(vs.hkPinClip.Peek())
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("保存快捷键", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleSaveHotkeys()
					syncOnUI()
				},
			})
			mygoui.Button("重试注册快捷键", mygoui.ButtonProps{
				Variant: mygoui.BtnDefault,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleRetryHotkeys()
					syncOnUI()
				},
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("当前注册状态", "展示系统全局热键的实际接管情况。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			tagFor := func(ok bool) (string, mygoui.TagColor) {
				if ok {
					return "已注册", mygoui.TagSuccess
				}
				return "未注册", mygoui.TagWarning
			}
			tLabel, tColor := tagFor(st.hkToggleReg)
			sLabel, sColor := tagFor(st.hkShotReg)
			pLabel, pColor := tagFor(st.hkPinReg)

			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				renderStatusRow("唤起启动器", st.hkToggleStat, tLabel, tColor)
				renderStatusRow("区域截图", st.hkShotStat, sLabel, sColor)
				renderStatusRow("剪贴板贴图", st.hkPinStat, pLabel, pColor)

				if st.hkHasError {
					ui.Text(st.hkError).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}

				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("刷新热键状态", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.runAsyncStatus(func() {
								c.refreshPlatformStatus()
								c.toastSuccess("快捷键状态已刷新")
							})
						},
					})
				})
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handleSaveHotkeys() {
	c.stateMu.Lock()
	toggle := normalizeHotkeyText(c.hkToggle)
	shot := normalizeHotkeyText(c.hkScreenshot)
	pin := normalizeHotkeyText(c.hkPinClip)
	c.stateMu.Unlock()

	if errMsg := validateHotkeys(toggle, shot, pin); errMsg != "" {
		c.toastError(errMsg)
		return
	}
	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.Hotkeys.ToggleWindow = toggle
		cfg.Hotkeys.Screenshot = shot
		cfg.Hotkeys.PinClipboard = pin
	}); !ok {
		return
	}
	c.toastSuccess("快捷键已保存并应用")
	c.runAsyncStatus(func() {
		c.refreshPlatformStatus()
		st := c.snapshotStatus()
		if st.hkHasError {
			c.toastError("快捷键已保存，但注册存在冲突：" + st.hkError)
		}
	})
}

func (c *controller) handleRetryHotkeys() {
	if c.deps.Platform != nil {
		c.runAsyncStatus(func() {
			sh := c.deps.Platform.RetryHotkeyRegistration()
			c.applyShellStatus(sh)
			if sh.LastError != "" {
				c.toastError("重试注册失败：" + sh.LastError)
			} else {
				c.toastSuccess("全局快捷键重试注册完成")
			}
		})
		return
	}

	if c.deps.Settings != nil {
		current := c.deps.Settings.GetSettings()
		_ = c.deps.Settings.UpdateSettings(current)
	}
	c.runAsyncStatus(c.refreshPlatformStatus)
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

func parseSettingHotkeyToUI(raw string) ui.KeyShortcut {
	norm := normalizeHotkeyText(raw)
	if norm == "" {
		return ui.KeyShortcut{}
	}
	parts := strings.Split(norm, "+")
	mapped := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "win", "meta", "cmd", "command", "super":
			mapped = append(mapped, "Super")
		case "ctrl", "control":
			mapped = append(mapped, "Ctrl")
		case "alt", "option":
			mapped = append(mapped, "Alt")
		case "shift":
			mapped = append(mapped, "Shift")
		default:
			mapped = append(mapped, p)
		}
	}
	ks, err := ui.ParseKeyShortcut(strings.Join(mapped, "+"))
	if err != nil {
		return ui.KeyShortcut{}
	}
	return ks
}

func shortcutToSettingString(ks ui.KeyShortcut) string {
	if ks.IsZero() {
		return ""
	}
	return normalizeHotkeyText(ks.Accelerator())
}

func validateHotkeys(toggle, shot, pin string) string {
	if toggle == "" || shot == "" || pin == "" {
		return "快捷键不能为空，请录制如 Alt+Q 的组合键"
	}
	if toggle == shot || toggle == pin || shot == pin {
		return "三个全局快捷键不能重复"
	}
	for _, item := range []struct {
		label string
		combo string
	}{
		{"唤起启动器", toggle},
		{"区域截图", shot},
		{"剪贴板贴图", pin},
	} {
		if _, err := shell.ParseHotkey(item.combo); err != nil {
			return fmt.Sprintf("%s快捷键无效：%v", item.label, err)
		}
	}
	return ""
}

// ============================================================================
// Section 3: 插件
// ============================================================================

func (c *controller) renderPluginsSection(vs *viewSignals, syncOnUI func()) {
	ui.Dynamic(func() {
		rows := vs.pluginRows.Get()
		if len(rows) == 0 {
			mygoui.SectionCard("内置插件管理", "当前未加载到可用插件清单。", func() {
				ui.Text("请确认插件服务已正确挂载。").Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
			}).Style(s.MinWidth(0))
			return
		}

		mygoui.SectionCard("内置插件管理", "按需启用或停用启动器内置插件与工具入口。", func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
				ui.Text("启停插件会立即影响启动器搜索补全与命令执行。").Style(
					s.FontSize(12),
					s.TextColor(s.Palette.TextMuted),
					s.Grow(1),
					s.Basis(0),
					s.MinWidth(0),
				)
				ui.Dynamic(func() {
					mygoui.Tag(vs.pluginSummary.Get(), mygoui.TagInfo)
				})
			})

			for _, entry := range rows {
				row := entry
				enabledSig := ui.NewSignal(row.enabled)
				ui.Row().Style(
					s.Padding(10, 12),
					s.Gap(12),
					s.Align(s.Center),
					s.Radius(6),
					s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.03))),
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border.Alpha(0.7)),
					s.AlignSelf(s.Stretch),
					s.MinWidth(0),
					s.NoShrink(true),
				).Children(func() {
					ui.Column().Style(s.Gap(4), s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
						ui.Text(mygoui.SingleLineText(row.manifest.Name)).Style(
							s.FontSize(13),
							s.FontWeight(s.Semibold),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
						)
						if desc := mygoui.SingleLineText(row.manifest.Description); desc != "" {
							ui.Text(desc).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						}
						if len(row.manifest.Keywords) > 0 || strings.TrimSpace(row.manifest.CommandSchema.Usage) != "" {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.MinWidth(0)).Children(func() {
								for _, kw := range row.manifest.Keywords {
									if trimmed := strings.TrimSpace(kw); trimmed != "" {
										mygoui.Tag(trimmed, mygoui.TagBlue)
									}
								}
								if usage := strings.TrimSpace(row.manifest.CommandSchema.Usage); usage != "" {
									ui.Text("用法：" + mygoui.SingleLineText(usage)).Style(
										s.FontSize(11.5),
										s.TextColor(s.Palette.TextMuted),
										s.NoWrap(true),
									)
								}
							})
						}
					})

					ui.Switch(enabledSig, "").Label(row.manifest.Name).Style(s.NoShrink(true)).OnChange(func() {
						c.setPluginEnabled(row.manifest.ID, row.manifest.Name, enabledSig.Peek())
						syncOnUI()
					})
				})
			}
		}).Style(s.MinWidth(0))
	})
}

func (c *controller) setPluginEnabled(id string, name string, on bool) {
	key := strings.ToLower(strings.TrimSpace(id))
	updated, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cloned := make(map[string]bool, len(cfg.Plugins.Enabled)+1)
		for k, v := range cfg.Plugins.Enabled {
			cloned[k] = v
		}
		cloned[key] = on
		cfg.Plugins.Enabled = cloned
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
