package settingsui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/platform"
	"fancun/internal/release"
	"fancun/internal/settings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ============================================================================
// Section 6: 搜索与索引
// ============================================================================

func (c *controller) renderSearchSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("本机文件索引状态", "Fancun USN/MFT 索引服务实时维护本机文件搜索结果。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.StatCard("已索引文件", st.idxCount)
					mygoui.StatCard("已监控卷数", st.idxVolumes)
					mygoui.StatCard("索引服务状态", st.idxService)
				})
				if st.idxDetail != "" {
					ui.Text(st.idxDetail).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
				if st.idxHasError {
					ui.Text(st.idxError).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.Wrap(true), s.NoShrink(true)).Children(func() {
					mygoui.Button("重新索引", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.handleRebuildIndex()
							syncOnUI()
						},
					})
					if st.idxCanInstall {
						mygoui.Button("安装索引服务", mygoui.ButtonProps{
							Variant: mygoui.BtnPrimary,
							Size:    mygoui.SizeSmall,
							OnClick: c.handleInstallFileSearchService,
						})
					}
					mygoui.Button("刷新状态", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.runAsyncStatus(func() {
								c.refreshPlatformStatus()
								c.toastSuccess("文件索引状态已刷新")
							})
						},
					})
				})
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("文件索引过滤规则", "扩展名白名单优先于黑名单、排除目录和排除正则；保存后立即生效。", func() {
		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("包含扩展名白名单（每行一个）", func() {
				ui.TextArea(vs.searchIncExt).
					Placeholder(".pdf\n.docx").
					Lines(3, 5).
					OnChange(func() {
						c.stateMu.Lock()
						c.searchIncExt = vs.searchIncExt.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("排除扩展名黑名单（每行一个）", func() {
				ui.TextArea(vs.searchExExt).
					Placeholder(".tmp\n.log").
					Lines(3, 5).
					OnChange(func() {
						c.stateMu.Lock()
						c.searchExExt = vs.searchExExt.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("排除目录（每行一个完整路径）", func() {
				ui.TextArea(vs.searchExFolders).
					Placeholder(`C:\Windows`).
					Lines(4, 6).
					OnChange(func() {
						c.stateMu.Lock()
						c.searchExFolders = vs.searchExFolders.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("排除模式（每行一个 Go 正则表达式）", func() {
				ui.TextArea(vs.searchExPatterns).
					Placeholder(`(?i)\.(tmp|log)$`).
					Lines(4, 6).
					OnChange(func() {
						c.stateMu.Lock()
						c.searchExPatterns = vs.searchExPatterns.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("保存索引规则", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleSaveSearchSettings()
					syncOnUI()
				},
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handleSaveSearchSettings() {
	c.stateMu.Lock()
	folders := splitLines(c.searchExFolders)
	patterns := splitLines(c.searchExPatterns)
	incExt := splitLines(c.searchIncExt)
	exExt := splitLines(c.searchExExt)
	c.stateMu.Unlock()

	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.Search.FileExcludeFolders = folders
		cfg.Search.FileExcludePatterns = patterns
		cfg.Search.FileIncludeExtensions = incExt
		cfg.Search.FileExcludeExtensions = exExt
	}); ok {
		c.runAsyncStatus(c.refreshPlatformStatus)
		c.toastSuccess("搜索索引过滤规则已保存")
	}
}

func (c *controller) handleRebuildIndex() {
	if c.deps.FileSearch == nil {
		c.toastError("文件索引服务不可用")
		return
	}
	c.statusMu.Lock()
	c.status.idxDetail = "正在触发后台重新索引..."
	c.statusMu.Unlock()
	c.scheduleSync()

	c.runAsyncStatus(func() {
		st := c.deps.FileSearch.RebuildIndex()
		c.refreshPlatformStatus()
		if st.LastError != "" {
			c.toastError("重新索引异常：" + st.LastError)
		} else {
			c.toastSuccess("已启动文件索引重建")
		}
	})
}

func (c *controller) handleInstallFileSearchService() {
	if c.deps.Platform == nil {
		c.toastError("平台服务不可用")
		return
	}
	c.runAsyncStatus(func() {
		res := c.deps.Platform.InstallFileSearchService()
		c.refreshPlatformStatus()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "文件索引服务已安装"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "安装索引服务失败"))
		}
	})
}

// ============================================================================
// Section 7: 数据与存储
// ============================================================================

func (c *controller) renderStorageSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("历史记录与隐私策略", "控制剪贴板监听行为、历史保留期限和截图存储上限。", func() {
		renderToggleRow("启用剪贴板监听", "自动记录复制的文本与图片以支持检索与置顶。", vs.histClipEnabled, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.History.ClipboardEnabled = on }); ok {
				syncOnUI()
				c.toastSuccess("剪贴板监听开关已保存")
			}
		})
		renderToggleRow("隐私模式（暂停记录）", "临时暂停记录新的剪贴板内容，适合输入敏感信息时开启。", vs.histPrivacy, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.History.PrivacyMode = on }); ok {
				syncOnUI()
				c.toastSuccess("隐私模式设置已保存")
			}
		})
		renderToggleRow("永久保留置顶/收藏项", "超过保留天数或空间上限时，自动跳过已置顶的记录。", vs.histKeepFav, func(on bool) {
			if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) { cfg.History.KeepFavoritesForever = on }); ok {
				syncOnUI()
				c.toastSuccess("置顶项保留策略已保存")
			}
		})

		ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			renderLabeledField("保留天数 (1-3650)", func() {
				ui.TextInput(vs.histRetainDays).
					Placeholder("30").
					OnChange(func() {
						c.stateMu.Lock()
						c.histRetainDays = vs.histRetainDays.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
			renderLabeledField("最大存储上限 (MB, >=128)", func() {
				ui.TextInput(vs.histMaxMB).
					Placeholder("1024").
					OnChange(func() {
						c.stateMu.Lock()
						c.histMaxMB = vs.histMaxMB.Peek()
						c.stateMu.Unlock()
					}).
					Style(s.Width(s.Fill), s.MinWidth(0))
			})
		})

		ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			mygoui.Button("保存保留策略", mygoui.ButtonProps{
				Variant: mygoui.BtnPrimary,
				Size:    mygoui.SizeSmall,
				OnClick: func() {
					c.handleSaveHistorySettings()
					syncOnUI()
				},
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("配置与存储空间占用", "检查本地 SQLite 配置读回校验及存储目录状态。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.StatCard("配置状态", st.storageState)
					mygoui.StatCard("当前占用", st.storageSize)
				})
				renderStatusRow("存储路径", st.storagePath, "", mygoui.TagDefault)
				if st.storageDetail != "" {
					ui.Text(st.storageDetail).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
				if st.storageHasErr {
					ui.Text(st.storageErr).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				}
				storagePath := st.storagePath
				ui.Row().Style(s.Gap(8), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("刷新存储状态", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.runAsyncStatus(func() {
								c.refreshStorageStatus()
								c.toastSuccess("存储状态已刷新")
							})
						},
					})
					mygoui.Button("复制配置路径", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.copyWithFeedback(storagePath, "配置路径已复制")
						},
					})
				})
			})
		})
	}).Style(s.MinWidth(0))

	mygoui.SectionCard("回滚检查点", "打包备份 Fancun 本地数据；恢复前会自动创建 pre_restore 保护点。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(12), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.StatCard("检查点数量 / 大小", st.backupSummary)
				})
				renderStatusRow("备份目录", st.backupDir, "", mygoui.TagDefault)
				renderStatusRow("最近检查点", st.backupLatest, "", mygoui.TagDefault)
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("创建回滚检查点", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: c.handleCreateCheckpoint,
					})
					restoreLabel := "恢复最近检查点"
					if st.restoreArmed {
						restoreLabel = "确认恢复最近检查点"
					}
					dangerButton(restoreLabel, st.restoreArmed, !st.backupCanRest, func() {
						c.handleRestoreCheckpoint()
						syncOnUI()
					})
				})
			})
		})
	}).Style(s.MinWidth(0))
}

func (c *controller) handleSaveHistorySettings() {
	c.stateMu.Lock()
	rawDays := strings.TrimSpace(c.histRetainDays)
	rawMB := strings.TrimSpace(c.histMaxMB)
	c.stateMu.Unlock()

	days, err := strconv.Atoi(rawDays)
	if err != nil || days < 1 || days > 3650 {
		c.toastError("保留天数需为 1 到 3650 的整数")
		return
	}
	maxMB, err := strconv.Atoi(rawMB)
	if err != nil || maxMB < 128 {
		c.toastError("最大存储上限需为不小于 128 的整数 (MB)")
		return
	}
	if _, ok := c.mutateSettings(func(cfg *settings.AppSettings) {
		cfg.History.RetentionDays = days
		cfg.History.MaxStorageMB = maxMB
	}); ok {
		c.toastSuccess("历史保留与存储上限已保存")
	}
}

func (c *controller) refreshStorageStatus() {
	if c.deps.Settings != nil {
		st := c.deps.Settings.StorageStatus()
		var stateText string
		if st.Exists && st.ReadBackOK && st.LastSaveError == "" && st.ReadBackError == "" {
			stateText = fmt.Sprintf("已读回 (v%d)", st.ReadBackVersion)
		} else if st.Exists {
			stateText = "需检查"
		} else {
			stateText = "尚未写入"
		}
		detail := fmt.Sprintf("目录文件数 %d · APPDATA %s", len(st.Entries), firstNonEmpty(st.AppDataEnv, "未设置"))
		if st.VirtualizedExists {
			detail += " · 检测到 MSIX 虚拟化路径：" + st.VirtualizedPath
		}
		errText := firstNonEmpty(st.LastSaveError, st.ReadBackError)

		c.statusMu.Lock()
		c.status.storageState = stateText
		c.status.storageSize = mygoui.FormatBytes(st.Bytes)
		c.status.storagePath = firstNonEmpty(st.Path, "-")
		c.status.storageDetail = detail
		c.status.storageErr = errText
		c.status.storageHasErr = errText != ""
		c.statusMu.Unlock()
	}
}

func (c *controller) refreshReleaseStatus() {
	if c.deps.Release == nil {
		c.statusMu.Lock()
		c.status.backupSummary = "备份服务未接入"
		c.status.backupDir = "-"
		c.status.backupLatest = "-"
		c.status.backupCanRest = false
		c.statusMu.Unlock()
		return
	}
	st := c.deps.Release.Status()
	summary := "暂无检查点"
	if st.BackupCount > 0 {
		summary = fmt.Sprintf("%d 个 / %s", st.BackupCount, mygoui.FormatBytes(st.BackupBytes))
	}

	c.statusMu.Lock()
	c.status.backupSummary = summary
	c.status.backupDir = firstNonEmpty(st.BackupDir, "-")
	c.status.backupLatest = firstNonEmpty(st.LatestBackup, "暂无最近检查点")
	c.status.backupCanRest = strings.TrimSpace(st.LatestBackup) != ""
	c.statusMu.Unlock()
}

func (c *controller) handleCreateCheckpoint() {
	if c.deps.Release == nil {
		c.toastError("回滚备份服务不可用")
		return
	}
	c.runAsyncStatus(func() {
		res := c.deps.Release.CreateRollbackCheckpoint(release.BackupRequest{Reason: "settings_manual"})
		c.refreshReleaseStatus()
		if res.OK {
			c.toastSuccess(fmt.Sprintf("%s（%d 文件 / %s）", firstNonEmpty(res.Message, "已创建回滚检查点"), res.FileCount, mygoui.FormatBytes(res.Bytes)))
		} else {
			c.toastError(firstNonEmpty(res.Message, "创建回滚检查点失败"))
		}
	})
}

func (c *controller) handleRestoreCheckpoint() {
	if c.deps.Release == nil {
		c.toastError("回滚备份服务不可用")
		return
	}
	c.statusMu.Lock()
	armed := c.status.restoreArmed
	if !armed {
		c.status.restoreArmed = true
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.restTimer != nil {
			c.restTimer.Stop()
		}
		c.restTimer = time.AfterFunc(armedWindowDuration, c.disarmRestore)
		c.mu.Unlock()

		c.scheduleSync()
		c.toastWarning("再次点击以确认恢复最近检查点（恢复前会自动备份当前数据）")
		return
	}
	c.status.restoreArmed = false
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.restTimer != nil {
		c.restTimer.Stop()
		c.restTimer = nil
	}
	c.mu.Unlock()
	c.scheduleSync()

	c.runAsyncStatus(func() {
		res := c.deps.Release.RestoreRollbackCheckpoint(release.RestoreRequest{
			Confirm:                true,
			CreatePreRestoreBackup: true,
		})
		c.refreshReleaseStatus()
		if c.deps.Settings != nil {
			c.applySettingsToState(c.deps.Settings.GetSettings())
		}
		if res.OK {
			c.toastSuccess(fmt.Sprintf("%s（恢复 %d 文件）", firstNonEmpty(res.Message, "回滚检查点已恢复"), res.FileCount))
		} else {
			c.toastError(firstNonEmpty(res.Message, "恢复检查点失败"))
		}
	})
}

func (c *controller) disarmRestore() {
	c.mu.Lock()
	c.restTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.restoreArmed = false
	c.statusMu.Unlock()
	c.scheduleSync()
}

// ============================================================================
// Section 8: 平台与诊断
// ============================================================================

func (c *controller) renderDiagnosticsSection(vs *viewSignals, syncOnUI func()) {
	mygoui.SectionCard("运行环境与性能指标", "查看 Fancun 运行时环境、能力接入情况、搜索 p95 耗时和日志文件状态。", func() {
		ui.Dynamic(func() {
			st := vs.status.Get()
			ui.Column().Style(s.Gap(10), s.AlignSelf(s.Stretch), s.MinWidth(0)).Children(func() {
				renderStatusRow("运行时环境", st.diagRuntime, "", mygoui.TagDefault)
				renderStatusRow("能力接入", st.diagCaps, "", mygoui.TagDefault)
				renderStatusRow("搜索性能", st.diagPerf, "", mygoui.TagDefault)
				renderStatusRow("运行日志", st.diagLogs, "", mygoui.TagDefault)

				ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					mygoui.Button("刷新平台诊断", mygoui.ButtonProps{
						Variant: mygoui.BtnDefault,
						Size:    mygoui.SizeSmall,
						OnClick: func() {
							c.runAsyncStatus(func() {
								c.refreshPlatformStatus()
								c.toastSuccess("平台诊断信息已刷新")
							})
						},
					})
					mygoui.Button("导出诊断包", mygoui.ButtonProps{
						Variant: mygoui.BtnFilled,
						Size:    mygoui.SizeSmall,
						OnClick: c.handleExportDiagnostics,
					})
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

func (c *controller) refreshPlatformStatus() {
	if c.deps.Platform != nil {
		env := c.deps.Platform.Status()
		c.applyShellStatus(env.Shell)
		c.applyFileSearchStatus(env.FileSearch)

		d := env.Diagnostics
		runtimeStr := fmt.Sprintf("%s/%s · %s · PID %d · %s", d.OS, d.Arch, d.GoVersion, d.ProcessID, mygoui.FormatBytes(d.ExecutableBytes))
		enabledCaps := 0
		for _, capItem := range env.Capabilities {
			if capItem.Enabled {
				enabledCaps++
			}
		}
		capsStr := fmt.Sprintf("%d 已启用 / 共 %d 项能力", enabledCaps, len(env.Capabilities))

		perf := env.SearchPerformance
		perfStr := fmt.Sprintf("暂无查询样本（目标 p95 < %dms）", perf.TargetP95Ms)
		if perf.SampleCount > 0 {
			perfStr = fmt.Sprintf("p95 %dms（目标 %dms）· 平均 %dms · 样本 %d", perf.P95Ms, perf.TargetP95Ms, perf.AverageMs, perf.SampleCount)
		}

		logState := "待写入"
		if env.Logs.Exists {
			logState = mygoui.FormatBytes(env.Logs.Bytes)
		} else if !env.Logs.DirectoryExists {
			logState = "目录未创建"
		}
		logsStr := fmt.Sprintf("%s · %s", logState, firstNonEmpty(env.Logs.Path, "-"))

		c.statusMu.Lock()
		c.status.diagRuntime = runtimeStr
		c.status.diagCaps = capsStr
		c.status.diagPerf = perfStr
		c.status.diagLogs = logsStr
		c.statusMu.Unlock()
		return
	}

	if c.deps.FileSearch != nil {
		fs := c.deps.FileSearch.Status()
		c.applyFileSearchStatus(platform.FileSearchStatus{
			Ready:        fs.Ready,
			Provider:     fs.Provider,
			Indexing:     fs.Indexing,
			IndexedCount: fs.IndexedCount,
			VolumeCount:  fs.VolumeCount,
			LastError:    fs.LastError,
			CoverageHint: fs.CoverageHint,
			PolicyErrors: fs.PolicyErrors,
		})
	}
}

func (c *controller) applyShellStatus(sh platform.ShellStatus) {
	var silentText string
	if sh.AutostartEnabled {
		if sh.AutostartCommandValid && sh.AutostartHiddenArgPresent {
			silentText = "已启用且已校验 --hidden 静默启动：" + sh.AutostartPath
		} else if len(sh.AutostartNotes) > 0 {
			silentText = "已启用开机自启（需检查）：" + strings.Join(sh.AutostartNotes, "；")
		} else {
			silentText = "已启用开机自启：" + firstNonEmpty(sh.AutostartPath, "默认注册表项")
		}
	} else if sh.AutostartSupported {
		silentText = "开机自启默认附加 --hidden 静默托盘启动参数（当前未启用）"
	} else {
		silentText = "当前运行态未启用开机自启校验（静默启动默认由托盘承载）"
	}

	c.stateMu.Lock()
	hkToggle := c.hkToggle
	hkShot := c.hkScreenshot
	hkPin := c.hkPinClip
	c.stateMu.Unlock()

	toggleCombo := firstNonEmpty(sh.GlobalHotkey, hkToggle)
	shotCombo := firstNonEmpty(sh.ScreenshotHotkey, hkShot)
	pinCombo := firstNonEmpty(sh.PinClipboardHotkey, hkPin)

	c.statusMu.Lock()
	c.status.silentStart = silentText
	c.status.hkToggleReg = sh.GlobalHotkeyRegistered
	c.status.hkShotReg = sh.ScreenshotHotkeyRegistered
	c.status.hkPinReg = sh.PinClipboardHotkeyRegistered
	c.status.hkToggleStat = formatHotkeyStatus(sh.GlobalHotkeyRegistered, toggleCombo)
	c.status.hkShotStat = formatHotkeyStatus(sh.ScreenshotHotkeyRegistered, shotCombo)
	c.status.hkPinStat = formatHotkeyStatus(sh.PinClipboardHotkeyRegistered, pinCombo)
	c.status.hkError = sh.LastError
	c.status.hkHasError = strings.TrimSpace(sh.LastError) != "" && (!sh.GlobalHotkeyRegistered || !sh.ScreenshotHotkeyRegistered || !sh.PinClipboardHotkeyRegistered)
	c.statusMu.Unlock()
}

func formatHotkeyStatus(registered bool, combo string) string {
	if registered {
		return "已注册 · " + combo
	}
	return "未注册 · " + combo
}

func (c *controller) applyFileSearchStatus(fs platform.FileSearchStatus) {
	serviceText := "未安装"
	switch {
	case fs.ServiceRunning:
		serviceText = "运行中"
	case fs.ServiceInstalled:
		serviceText = "已停止"
	case fs.Ready:
		serviceText = "内存索引就绪"
	}

	detail := firstNonEmpty(fs.CoverageHint, fs.Provider)
	if fs.Indexing {
		detail = "正在后台扫描并建立文件索引..."
	} else if detail == "" {
		detail = fmt.Sprintf("索引已索引 %d 项文件", fs.IndexedCount)
	}

	errParts := []string{}
	if strings.TrimSpace(fs.LastError) != "" {
		errParts = append(errParts, fs.LastError)
	}
	if strings.TrimSpace(fs.ServiceError) != "" {
		errParts = append(errParts, fs.ServiceError)
	}
	for _, pe := range fs.PolicyErrors {
		errParts = append(errParts, "排除正则无效："+pe)
	}
	errMsg := strings.Join(errParts, "；")

	c.statusMu.Lock()
	c.status.idxCount = strconv.Itoa(fs.IndexedCount)
	c.status.idxVolumes = strconv.Itoa(fs.VolumeCount)
	c.status.idxService = serviceText
	c.status.idxCanInstall = !fs.ServiceInstalled && !fs.ServiceRunning
	c.status.idxDetail = detail
	c.status.idxError = errMsg
	c.status.idxHasError = errMsg != ""
	c.statusMu.Unlock()
}
