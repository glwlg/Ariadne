package settingsui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fancun/internal/migration"
	"fancun/internal/mygoui"
	"fancun/internal/platform"
	"fancun/internal/release"
	"fancun/internal/settings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/theme"
)

// ============================================================================
// Section 6: 搜索与索引
// ============================================================================

func (c *controller) renderSearchSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "本机文件索引状态", "Fancun USN/MFT 索引服务实时维护本机文件搜索结果。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "已索引文件", st.idxCount)
			mygoui.StatCard(ctx, "已监控卷数", st.idxVolumes)
			mygoui.StatCard(ctx, "索引服务状态", st.idxService)
		})
		if st.idxDetail != "" {
			ui.Text(ctx, st.idxDetail).FontSize(12).TextColor(tk.TextSecondary)
		}
		if st.idxHasError {
			ui.Text(ctx, st.idxError).FontSize(12).TextColor(tk.Error)
		}
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Wrap().Shrink(0).Children(func() {
			if action.Button(ctx.Key("rebuild-index"), "重新索引", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.handleRebuildIndex()
			}
			if st.idxCanInstall {
				if action.Button(ctx.Key("install-fs-service"), "安装索引服务", action.ButtonProps{
					Variant: action.Primary,
					Size:    theme.Small,
				}).Clicked() {
					c.handleInstallFileSearchService()
				}
			}
			if action.Button(ctx.Key("refresh-index"), "刷新状态", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshPlatformStatus()
				c.invalidate()
				c.toastSuccess("文件索引状态已刷新")
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "文件索引过滤规则", "扩展名白名单优先于黑名单、排除目录和排除正则；保存后立即生效。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "包含扩展名白名单（每行一个）", func() {
				field.TextArea(ctx.Key("search-inc-ext"), &c.searchIncExt, field.TextAreaProps{
					Placeholder: ".pdf\n.docx",
					MinRows:     3,
					MaxRows:     5,
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "排除扩展名黑名单（每行一个）", func() {
				field.TextArea(ctx.Key("search-ex-ext"), &c.searchExExt, field.TextAreaProps{
					Placeholder: ".tmp\n.log",
					MinRows:     3,
					MaxRows:     5,
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "排除目录（每行一个完整路径）", func() {
				field.TextArea(ctx.Key("search-ex-folders"), &c.searchExFolders, field.TextAreaProps{
					Placeholder: `C:\Windows`,
					MinRows:     4,
					MaxRows:     6,
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "排除模式（每行一个 Go 正则表达式）", func() {
				field.TextArea(ctx.Key("search-ex-patterns"), &c.searchExPatterns, field.TextAreaProps{
					Placeholder: `(?i)\.(tmp|log)$`,
					MinRows:     4,
					MaxRows:     6,
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-search-rules"), "保存索引规则", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Clicked() {
				c.handleSaveSearchSettings()
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleSaveSearchSettings() {
	folders := splitLines(c.searchExFolders)
	patterns := splitLines(c.searchExPatterns)
	incExt := splitLines(c.searchIncExt)
	exExt := splitLines(c.searchExExt)

	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.Search.FileExcludeFolders = folders
		s.Search.FileExcludePatterns = patterns
		s.Search.FileIncludeExtensions = incExt
		s.Search.FileExcludeExtensions = exExt
	}); ok {
		c.refreshPlatformStatus()
		c.invalidate()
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
	c.invalidate()

	go func() {
		st := c.deps.FileSearch.RebuildIndex()
		c.refreshPlatformStatus()
		c.invalidate()
		if st.LastError != "" {
			c.toastError("重新索引异常：" + st.LastError)
		} else {
			c.toastSuccess("已启动文件索引重建")
		}
	}()
}

func (c *controller) handleInstallFileSearchService() {
	if c.deps.Platform == nil {
		c.toastError("平台服务不可用")
		return
	}
	go func() {
		res := c.deps.Platform.InstallFileSearchService()
		c.refreshPlatformStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "文件索引服务已安装"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "安装索引服务失败"))
		}
	}()
}

// ============================================================================
// Section 7: 数据与存储
// ============================================================================

func (c *controller) renderStorageSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "历史记录与隐私策略", "控制剪贴板监听行为、历史保留期限和截图存储上限。", func() {
		renderToggleRow(ctx, tk, "hist-clip-enabled", "启用剪贴板监听", "自动记录复制的文本与图片以支持检索与置顶。", &c.histClipEnabled, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.ClipboardEnabled = on }); ok {
				c.toastSuccess("剪贴板监听开关已保存")
			}
		})
		renderToggleRow(ctx, tk, "hist-privacy", "隐私模式（暂停记录）", "临时暂停记录新的剪贴板内容，适合输入敏感信息时开启。", &c.histPrivacy, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.PrivacyMode = on }); ok {
				c.toastSuccess("隐私模式设置已保存")
			}
		})
		renderToggleRow(ctx, tk, "hist-keep-fav", "永久保留置顶/收藏项", "超过保留天数或空间上限时，自动跳过已置顶的记录。", &c.histKeepFav, func(on bool) {
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.KeepFavoritesForever = on }); ok {
				c.toastSuccess("置顶项保留策略已保存")
			}
		})

		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			renderLabeledField(ctx, tk, "保留天数 (1-3650)", func() {
				field.Input(ctx.Key("hist-retain-days"), &c.histRetainDays, field.InputProps{
					Placeholder: "30",
				}).MinWidth(0)
			})
			renderLabeledField(ctx, tk, "最大存储上限 (MB, >=128)", func() {
				field.Input(ctx.Key("hist-max-mb"), &c.histMaxMB, field.InputProps{
					Placeholder: "1024",
				}).MinWidth(0)
			})
		})

		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("save-history"), "保存保留策略", action.ButtonProps{
				Variant: action.Primary,
				Size:    theme.Small,
			}).Clicked() {
				c.handleSaveHistorySettings()
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "配置与存储空间占用", "检查本地 SQLite 配置读回校验及存储目录状态。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "配置状态", st.storageState)
			mygoui.StatCard(ctx, "当前占用", st.storageSize)
		})
		renderStatusRow(ctx, tk, "存储路径", st.storagePath, "", "")
		if st.storageDetail != "" {
			ui.Text(ctx, st.storageDetail).FontSize(12).TextColor(tk.TextSecondary)
		}
		if st.storageHasErr {
			ui.Text(ctx, st.storageErr).FontSize(12).TextColor(tk.Error)
		}
		ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("refresh-storage"), "刷新存储状态", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshStorageAndMigrationStatus()
				c.invalidate()
				c.toastSuccess("存储状态已刷新")
			}
			if action.Button(ctx.Key("copy-storage-path"), "复制配置路径", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.copyWithFeedback(st.storagePath, "配置路径已复制")
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "旧版数据迁移", "安全导入旧版 Ariadne / x-tools 配置与本地历史记录，绝不改写或删除旧目录。", func() {
		renderStatusRow(ctx, tk, "旧版配置", st.migrationConfig, "", "")
		renderStatusRow(ctx, tk, "旧版历史", st.migrationData, "", "")
		if st.migrationNote != "" {
			ui.Text(ctx, st.migrationNote).FontSize(12).TextColor(tk.TextSecondary)
		}
		ui.Row(ctx).Gap(8).Wrap().AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("import-legacy-cfg"), "导入旧版配置", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Disabled(!st.migrationCanCfg).Clicked() {
				c.handleImportLegacyConfig()
			}
			if action.Button(ctx.Key("import-legacy-data"), "迁移旧版历史数据", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Disabled(!st.migrationCanDat).Clicked() {
				c.handleImportLegacyData()
			}
			if action.Button(ctx.Key("refresh-migration"), "刷新检测", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshStorageAndMigrationStatus()
				c.invalidate()
				c.toastSuccess("旧版数据检测已刷新")
			}
		})
	}).MinWidth(0)

	mygoui.SectionCard(ctx, "回滚检查点", "打包备份 Fancun 本地数据；恢复前会自动创建 pre_restore 保护点。", func() {
		ui.Row(ctx).Gap(12).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			mygoui.StatCard(ctx, "检查点数量 / 大小", st.backupSummary)
		})
		renderStatusRow(ctx, tk, "备份目录", st.backupDir, "", "")
		renderStatusRow(ctx, tk, "最近检查点", st.backupLatest, "", "")
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("create-checkpoint"), "创建回滚检查点", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.handleCreateCheckpoint()
			}
			restoreLabel := "恢复最近检查点"
			if st.restoreArmed {
				restoreLabel = "确认恢复最近检查点"
			}
			if dangerButton(ctx.Key("restore-checkpoint"), tk, restoreLabel, st.restoreArmed, !st.backupCanRest).Clicked() {
				c.handleRestoreCheckpoint()
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleSaveHistorySettings() {
	days, err := strconv.Atoi(strings.TrimSpace(c.histRetainDays))
	if err != nil || days < 1 || days > 3650 {
		c.toastError("保留天数需为 1 到 3650 的整数")
		return
	}
	maxMB, err := strconv.Atoi(strings.TrimSpace(c.histMaxMB))
	if err != nil || maxMB < 128 {
		c.toastError("最大存储上限需为不小于 128 的整数 (MB)")
		return
	}
	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.History.RetentionDays = days
		s.History.MaxStorageMB = maxMB
	}); ok {
		c.toastSuccess("历史保留与存储上限已保存")
	}
}

func (c *controller) refreshStorageAndMigrationStatus() {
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

		legCfg := c.deps.Settings.LegacyConfigStatus()
		var migCfgText string
		if !legCfg.Exists {
			migCfgText = "未发现旧版配置文件"
		} else if legCfg.NeedsImport {
			migCfgText = fmt.Sprintf("发现旧配置，可导入 %d 项：%s", len(legCfg.ImportedKeys), legCfg.Path)
		} else {
			migCfgText = "旧版配置已与当前设置一致"
		}

		c.statusMu.Lock()
		c.status.storageState = stateText
		c.status.storageSize = mygoui.FormatBytes(st.Bytes)
		c.status.storagePath = firstNonEmpty(st.Path, "-")
		c.status.storageDetail = detail
		c.status.storageErr = errText
		c.status.storageHasErr = errText != ""
		c.status.migrationCanCfg = legCfg.Exists
		c.status.migrationConfig = migCfgText
		c.statusMu.Unlock()
	}

	if c.deps.Migration != nil {
		mst := c.deps.Migration.Status()
		var dataText string
		switch {
		case !mst.Exists:
			dataText = "未发现旧版历史数据目录"
		case mst.TotalCount == 0:
			dataText = "旧版目录存在，但无历史记录"
		case !mst.NeedsImport:
			dataText = fmt.Sprintf("已迁移（共 %d 条 / %s）", mst.TotalCount, mygoui.FormatBytes(mst.TotalBytes))
		default:
			dataText = fmt.Sprintf("待迁移 %d 条 / %s（%s）", mst.TotalCount, mygoui.FormatBytes(mst.TotalBytes), mst.Root)
		}

		c.statusMu.Lock()
		c.status.migrationCanDat = mst.Exists && mst.TotalCount > 0
		c.status.migrationData = dataText
		if len(mst.Notes) > 0 {
			c.status.migrationNote = strings.Join(mst.Notes, " ")
		}
		c.statusMu.Unlock()
	} else {
		c.statusMu.Lock()
		c.status.migrationCanDat = false
		c.status.migrationData = "数据迁移服务未接入"
		c.statusMu.Unlock()
	}
}

func (c *controller) handleImportLegacyConfig() {
	if c.deps.Settings == nil {
		c.toastError("设置服务不可用")
		return
	}
	updated := c.deps.Settings.ImportLegacyConfig()
	c.applySettingsToState(updated)
	c.refreshStorageAndMigrationStatus()
	c.invalidate()
	c.toastSuccess("已从旧版配置导入偏好设置")
}

func (c *controller) handleImportLegacyData() {
	if c.deps.Migration == nil {
		c.toastError("迁移服务不可用")
		return
	}
	go func() {
		res := c.deps.Migration.ImportLegacyData(migration.LegacyImportRequest{})
		c.refreshStorageAndMigrationStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "旧版历史数据迁移完成"))
		} else {
			c.toastWarning(firstNonEmpty(res.Message, "迁移存在跳过或失败项"))
		}
	}()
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
	go func() {
		res := c.deps.Release.CreateRollbackCheckpoint(release.BackupRequest{Reason: "settings_manual"})
		c.refreshReleaseStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(fmt.Sprintf("%s（%d 文件 / %s）", firstNonEmpty(res.Message, "已创建回滚检查点"), res.FileCount, mygoui.FormatBytes(res.Bytes)))
		} else {
			c.toastError(firstNonEmpty(res.Message, "创建回滚检查点失败"))
		}
	}()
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

		c.invalidate()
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
	c.invalidate()

	go func() {
		res := c.deps.Release.RestoreRollbackCheckpoint(release.RestoreRequest{
			Confirm:                true,
			CreatePreRestoreBackup: true,
		})
		c.refreshReleaseStatus()
		if c.deps.Settings != nil {
			cfg := c.deps.Settings.GetSettings()
			c.statusMu.Lock()
			c.status.pendingSettings = &cfg
			c.statusMu.Unlock()
		}
		c.invalidate()
		if res.OK {
			c.toastSuccess(fmt.Sprintf("%s（恢复 %d 文件）", firstNonEmpty(res.Message, "回滚检查点已恢复"), res.FileCount))
		} else {
			c.toastError(firstNonEmpty(res.Message, "恢复检查点失败"))
		}
	}()
}

func (c *controller) disarmRestore() {
	c.mu.Lock()
	c.restTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.restoreArmed = false
	c.statusMu.Unlock()
	c.invalidate()
}

// ============================================================================
// Section 8: 平台与诊断
// ============================================================================

func (c *controller) renderDiagnosticsSection(ctx *ui.Context, tk *theme.Tokens, st auxState) {
	mygoui.SectionCard(ctx, "运行环境与性能指标", "查看 Fancun 运行时环境、能力接入情况、搜索 p95 耗时和日志文件状态。", func() {
		renderStatusRow(ctx, tk, "运行时环境", st.diagRuntime, "", "")
		renderStatusRow(ctx, tk, "能力接入", st.diagCaps, "", "")
		renderStatusRow(ctx, tk, "搜索性能", st.diagPerf, "", "")
		renderStatusRow(ctx, tk, "运行日志", st.diagLogs, "", "")

		legacyTag, legacyColor := "正常", display.TagSuccess
		if st.diagShowHand {
			legacyTag, legacyColor = "需处理", display.TagWarning
		}
		renderStatusRow(ctx, tk, "旧版共存检测", st.diagLegacy, legacyTag, legacyColor)

		ui.Row(ctx).Gap(8).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			if action.Button(ctx.Key("refresh-diag"), "刷新平台诊断", action.ButtonProps{
				Variant: action.Default,
				Size:    theme.Small,
			}).Clicked() {
				c.refreshPlatformStatus()
				c.invalidate()
				c.toastSuccess("平台诊断信息已刷新")
			}
			if action.Button(ctx.Key("export-diag-2"), "导出诊断包", action.ButtonProps{
				Variant: action.Filled,
				Size:    theme.Small,
			}).Clicked() {
				c.handleExportDiagnostics()
			}
			if st.diagShowHand {
				handLabel := "交接旧版热键冲突"
				if st.handoffArmed {
					handLabel = "确认交接旧版冲突"
				}
				if dangerButton(ctx.Key("legacy-handoff"), tk, handLabel, st.handoffArmed, false).Clicked() {
					c.handleLegacyHandoff()
				}
			}
		})

		mygoui.DividerH(ctx)

		ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).MinWidth(0).Shrink(0).Children(func() {
			ui.Text(ctx, st.quitStatus).FontSize(12).TextColor(tk.TextSecondary).Grow(1).Basis(0).MinWidth(0)
			if st.quitAvailable {
				if dangerButton(ctx.Key("diag-quit-app"), tk, "退出应用", true, false).Clicked() {
					c.handleQuitApplication()
				}
			}
		})
	}).MinWidth(0)
}

func (c *controller) handleLegacyHandoff() {
	if c.deps.Platform == nil {
		c.toastError("平台服务不可用")
		return
	}
	c.statusMu.Lock()
	armed := c.status.handoffArmed
	if !armed {
		c.status.handoffArmed = true
		c.statusMu.Unlock()

		c.mu.Lock()
		if c.handTimer != nil {
			c.handTimer.Stop()
		}
		c.handTimer = time.AfterFunc(armedWindowDuration, c.disarmHandoff)
		c.mu.Unlock()

		c.invalidate()
		c.toastWarning("再次点击以确认关闭旧版进程并重注册快捷键")
		return
	}
	c.status.handoffArmed = false
	c.statusMu.Unlock()

	c.mu.Lock()
	if c.handTimer != nil {
		c.handTimer.Stop()
		c.handTimer = nil
	}
	c.mu.Unlock()
	c.invalidate()

	go func() {
		res := c.deps.Platform.ResolveLegacyConflict(platform.LegacyHandoffRequest{Confirm: true})
		c.refreshPlatformStatus()
		c.invalidate()
		if res.OK {
			c.toastSuccess(firstNonEmpty(res.Message, "旧版冲突交接完成"))
		} else {
			c.toastError(firstNonEmpty(res.Message, "旧版冲突交接未完成"))
		}
	}()
}

func (c *controller) disarmHandoff() {
	c.mu.Lock()
	c.handTimer = nil
	c.mu.Unlock()

	c.statusMu.Lock()
	c.status.handoffArmed = false
	c.statusMu.Unlock()
	c.invalidate()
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

		leg := env.LegacyRuntime
		showHand := leg.ProcessRunning || leg.HotkeyConflictLikely
		legacyStr := "未发现旧版运行时冲突"
		if leg.HotkeyConflictLikely {
			legacyStr = "检测到旧版热键冲突：" + strings.Join(leg.Notes, "；")
		} else if leg.ProcessRunning {
			legacyStr = fmt.Sprintf("旧版进程运行中 (%s PID %d)", firstNonEmpty(leg.ProcessName, "x-tools.exe"), leg.ProcessID)
		}

		c.statusMu.Lock()
		c.status.diagRuntime = runtimeStr
		c.status.diagCaps = capsStr
		c.status.diagPerf = perfStr
		c.status.diagLogs = logsStr
		c.status.diagLegacy = legacyStr
		c.status.diagShowHand = showHand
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

	toggleCombo := firstNonEmpty(sh.GlobalHotkey, c.hkToggle)
	shotCombo := firstNonEmpty(sh.ScreenshotHotkey, c.hkScreenshot)
	pinCombo := firstNonEmpty(sh.PinClipboardHotkey, c.hkPinClip)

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
