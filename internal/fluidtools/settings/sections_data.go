package settingsui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"fancun/internal/fluiduiapp"
	"fancun/internal/migration"
	"fancun/internal/platform"
	"fancun/internal/release"
	"fancun/internal/settings"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// ============================================================================
// Section 6: 搜索与索引
// ============================================================================

func (c *controller) buildSearchSection() fluidui.Element {
	statusCard := sectionCard(
		"本机文件索引状态",
		"Fancun USN/MFT 索引服务实时维护本机文件搜索结果。",
		fluidui.FlexRow(
			fluiduiapp.StatCard("已索引文件", c.idxCountProp),
			fluiduiapp.StatCard("已监控卷数", c.idxVolumesProp),
			fluiduiapp.StatCard("索引服务状态", c.idxServiceProp),
		).Gap(12).NoShrink(),
		fluidui.Text("").BindText(c.idxDetailProp).FontSize(12).Muted(),
		fluidui.Text("").BindText(c.idxErrorProp).BindVisible(c.idxHasErrorProp).FontSize(12).Color(fluiduiapp.ColorDanger),
		fluidui.FlexRow(
			fluidui.Button("重新索引").
				Variant(fluidui.Secondary).
				Small().
				OnClick(c.handleRebuildIndex),
			fluidui.Button("安装索引服务").
				Variant(fluidui.Default).
				Small().
				BindVisible(c.idxCanInstallProp).
				OnClick(c.handleInstallFileSearchService),
			fluidui.Button("刷新状态").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					c.refreshPlatformStatus()
					c.showBanner("文件索引状态已刷新", fluiduiapp.ColorPrimaryInk)
				}),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	)

	rulesCard := sectionCard(
		"文件索引过滤规则",
		"扩展名白名单优先于黑名单、排除目录和排除正则；保存后立即生效。",
		fluidui.FlexRow(
			labeledControl(
				"包含扩展名白名单（每行一个，如 .pdf）",
				fluidui.Textarea().Placeholder(".pdf\n.docx").BindValue(c.searchIncExtProp).Height(fluidui.Px(90)).Fluid(),
			),
			labeledControl(
				"排除扩展名黑名单（每行一个，如 .tmp）",
				fluidui.Textarea().Placeholder(".tmp\n.log").BindValue(c.searchExExtProp).Height(fluidui.Px(90)).Fluid(),
			),
		).Gap(12).NoShrink(),
		labeledControl(
			"排除目录（每行一个完整路径）",
			fluidui.Textarea().Placeholder(`C:\Windows`).BindValue(c.searchExFoldersProp).Height(fluidui.Px(110)).Fluid(),
		),
		labeledControl(
			"排除模式（每行一个 Go 正则表达式）",
			fluidui.Textarea().Placeholder(`(?i)\.(tmp|log)$`).BindValue(c.searchExPatternsProp).Height(fluidui.Px(110)).Fluid(),
		),
		fluidui.FlexRow(
			fluidui.Button("保存索引规则").
				Variant(fluidui.Default).
				Small().
				OnClick(c.handleSaveSearchSettings),
		).NoShrink(),
	)

	return fluidui.FlexColumn(statusCard, rulesCard).Gap(14)
}

func (c *controller) handleSaveSearchSettings() {
	folders := splitLines(c.searchExFoldersProp.Get())
	patterns := splitLines(c.searchExPatternsProp.Get())
	incExt := splitLines(c.searchIncExtProp.Get())
	exExt := splitLines(c.searchExExtProp.Get())

	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.Search.FileExcludeFolders = folders
		s.Search.FileExcludePatterns = patterns
		s.Search.FileIncludeExtensions = incExt
		s.Search.FileExcludeExtensions = exExt
	}); ok {
		c.refreshPlatformStatus()
		c.showBanner("搜索索引过滤规则已保存", fluiduiapp.ColorPrimaryInk)
	}
}

func (c *controller) handleRebuildIndex() {
	if c.deps.FileSearch == nil {
		c.showBanner("文件索引服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.idxDetailProp.Set("正在触发后台重新索引...")
	go func() {
		st := c.deps.FileSearch.RebuildIndex()
		c.refreshPlatformStatus()
		if st.LastError != "" {
			c.showBanner("重新索引异常："+st.LastError, fluiduiapp.ColorDanger)
		} else {
			c.showBanner("已启动文件索引重建", fluiduiapp.ColorPrimaryInk)
		}
	}()
}

func (c *controller) handleInstallFileSearchService() {
	if c.deps.Platform == nil {
		c.showBanner("平台服务不可用", fluiduiapp.ColorDanger)
		return
	}
	go func() {
		res := c.deps.Platform.InstallFileSearchService()
		c.refreshPlatformStatus()
		if res.OK {
			c.showBanner(firstNonEmpty(res.Message, "文件索引服务已安装"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "安装索引服务失败"), fluiduiapp.ColorDanger)
		}
	}()
}

// ============================================================================
// Section 7: 数据与存储
// ============================================================================

func (c *controller) buildStorageSection() fluidui.Element {
	historyCard := sectionCard(
		"历史记录与隐私策略",
		"控制剪贴板监听行为、历史保留期限和截图存储上限。",
		toggleRow("启用剪贴板监听", "自动记录复制的文本与图片以支持检索与置顶。", c.histClipEnabledProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.ClipboardEnabled = on }); ok {
				c.showBanner("剪贴板监听开关已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		toggleRow("隐私模式（暂停记录）", "临时暂停记录新的剪贴板内容，适合输入敏感信息时开启。", c.histPrivacyProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.PrivacyMode = on }); ok {
				c.showBanner("隐私模式设置已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		toggleRow("永久保留置顶/收藏项", "超过保留天数或空间上限时，自动跳过已置顶的记录。", c.histKeepFavProp, func(on bool) {
			if c.syncing.Load() {
				return
			}
			if _, ok := c.mutateSettings(func(s *settings.AppSettings) { s.History.KeepFavoritesForever = on }); ok {
				c.showBanner("置顶项保留策略已保存", fluiduiapp.ColorPrimaryInk)
			}
		}),
		fluidui.FlexRow(
			labeledControl("保留天数 (1-3650)", fluidui.Input().Placeholder("30").BindValue(c.histRetainDaysProp).Fluid()),
			labeledControl("最大存储上限 (MB, >=128)", fluidui.Input().Placeholder("1024").BindValue(c.histMaxMBProp).Fluid()),
		).Gap(12).NoShrink(),
		fluidui.FlexRow(
			fluidui.Button("保存保留策略").
				Variant(fluidui.Default).
				Small().
				OnClick(c.handleSaveHistorySettings),
		).NoShrink(),
	)

	storageCard := sectionCard(
		"配置与存储空间占用",
		"检查本地 SQLite 配置读回校验及存储目录状态。",
		fluidui.FlexRow(
			fluiduiapp.StatCard("配置状态", c.storageStateProp),
			fluiduiapp.StatCard("当前占用", c.storageSizeProp),
		).Gap(12).NoShrink(),
		statusLine("存储路径", c.storagePathProp),
		fluidui.Text("").BindText(c.storageDetailProp).FontSize(12).Muted(),
		fluidui.Text("").BindText(c.storageErrProp).BindVisible(c.storageHasErrProp).FontSize(12).Color(fluiduiapp.ColorDanger),
		fluidui.FlexRow(
			fluidui.Button("刷新存储状态").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					c.refreshStorageAndMigrationStatus()
					c.showBanner("存储状态已刷新", fluiduiapp.ColorPrimaryInk)
				}),
			fluidui.Button("复制配置路径").
				Variant(fluidui.Secondary).
				Small().
				OnClick(func() {
					c.copyWithFeedback(c.storagePathProp.Get(), "配置路径已复制")
				}),
		).Gap(8).NoShrink(),
	)

	migrationCard := sectionCard(
		"旧版数据迁移",
		"安全导入旧版 Ariadne / x-tools 配置与本地历史记录，绝不改写或删除旧目录。",
		statusLine("旧版配置", c.migrationConfigProp),
		statusLine("旧版历史", c.migrationDataProp),
		fluidui.Text("").BindText(c.migrationNoteProp).FontSize(12).Muted(),
		fluidui.FlexRow(
			fluidui.Button("导入旧版配置").
				Variant(fluidui.Outline).
				Small().
				BindEnabled(c.migrationCanCfgProp).
				OnClick(c.handleImportLegacyConfig),
			fluidui.Button("迁移旧版历史数据").
				Variant(fluidui.Secondary).
				Small().
				BindEnabled(c.migrationCanDatProp).
				OnClick(c.handleImportLegacyData),
			fluidui.Button("刷新检测").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					c.refreshStorageAndMigrationStatus()
					c.showBanner("旧版数据检测已刷新", fluiduiapp.ColorPrimaryInk)
				}),
		).Gap(8).Wrap(),
	)

	releaseCard := sectionCard(
		"回滚检查点",
		"打包备份 Fancun 本地数据；恢复前会自动创建 pre_restore 保护点。",
		fluidui.FlexRow(
			fluiduiapp.StatCard("检查点数量 / 大小", c.backupSummaryProp),
		).Gap(12).NoShrink(),
		statusLine("备份目录", c.backupDirProp),
		statusLine("最近检查点", c.backupLatestProp),
		fluidui.FlexRow(
			fluidui.Button("创建回滚检查点").
				Variant(fluidui.Secondary).
				Small().
				OnClick(c.handleCreateCheckpoint),
			fluidui.Button("恢复最近检查点").
				ID("settings-backup-restore-btn").
				Variant(fluidui.Outline).
				Small().
				BindText(c.restoreBtnLabelProp).
				BindEnabled(c.backupCanRestProp).
				OnClick(c.handleRestoreCheckpoint),
		).Gap(8).Align(fluidui.AlignCenter).NoShrink(),
	)

	return fluidui.FlexColumn(historyCard, storageCard, migrationCard, releaseCard).Gap(14)
}

func (c *controller) handleSaveHistorySettings() {
	days, err := strconv.Atoi(strings.TrimSpace(c.histRetainDaysProp.Get()))
	if err != nil || days < 1 || days > 3650 {
		c.showBanner("保留天数需为 1 到 3650 的整数", fluiduiapp.ColorDanger)
		return
	}
	maxMB, err := strconv.Atoi(strings.TrimSpace(c.histMaxMBProp.Get()))
	if err != nil || maxMB < 128 {
		c.showBanner("最大存储上限需为不小于 128 的整数 (MB)", fluiduiapp.ColorDanger)
		return
	}
	if _, ok := c.mutateSettings(func(s *settings.AppSettings) {
		s.History.RetentionDays = days
		s.History.MaxStorageMB = maxMB
	}); ok {
		c.showBanner("历史保留与存储上限已保存", fluiduiapp.ColorPrimaryInk)
	}
}

func (c *controller) refreshStorageAndMigrationStatus() {
	if c.deps.Settings != nil {
		st := c.deps.Settings.StorageStatus()
		if st.Exists && st.ReadBackOK && st.LastSaveError == "" && st.ReadBackError == "" {
			c.storageStateProp.Set(fmt.Sprintf("已读回 (v%d)", st.ReadBackVersion))
		} else if st.Exists {
			c.storageStateProp.Set("需检查")
		} else {
			c.storageStateProp.Set("尚未写入")
		}
		c.storageSizeProp.Set(fluiduiapp.FormatBytes(st.Bytes))
		c.storagePathProp.Set(firstNonEmpty(st.Path, "-"))
		detail := fmt.Sprintf("目录文件数 %d · APPDATA %s", len(st.Entries), firstNonEmpty(st.AppDataEnv, "未设置"))
		if st.VirtualizedExists {
			detail += " · 检测到 MSIX 虚拟化路径：" + st.VirtualizedPath
		}
		c.storageDetailProp.Set(detail)
		errText := firstNonEmpty(st.LastSaveError, st.ReadBackError)
		c.storageErrProp.Set(errText)
		c.storageHasErrProp.Set(errText != "")

		legCfg := c.deps.Settings.LegacyConfigStatus()
		c.migrationCanCfgProp.Set(legCfg.Exists)
		if !legCfg.Exists {
			c.migrationConfigProp.Set("未发现旧版配置文件")
		} else if legCfg.NeedsImport {
			c.migrationConfigProp.Set(fmt.Sprintf("发现旧配置，可导入 %d 项：%s", len(legCfg.ImportedKeys), legCfg.Path))
		} else {
			c.migrationConfigProp.Set("旧版配置已与当前设置一致")
		}
	}

	if c.deps.Migration != nil {
		mst := c.deps.Migration.Status()
		c.migrationCanDatProp.Set(mst.Exists && mst.TotalCount > 0)
		if !mst.Exists {
			c.migrationDataProp.Set("未发现旧版历史数据目录")
		} else if mst.TotalCount == 0 {
			c.migrationDataProp.Set("旧版目录存在，但无历史记录")
		} else if !mst.NeedsImport {
			c.migrationDataProp.Set(fmt.Sprintf("已迁移（共 %d 条 / %s）", mst.TotalCount, fluiduiapp.FormatBytes(mst.TotalBytes)))
		} else {
			c.migrationDataProp.Set(fmt.Sprintf("待迁移 %d 条 / %s（%s）", mst.TotalCount, fluiduiapp.FormatBytes(mst.TotalBytes), mst.Root))
		}
		if len(mst.Notes) > 0 {
			c.migrationNoteProp.Set(strings.Join(mst.Notes, " "))
		}
	} else {
		c.migrationCanDatProp.Set(false)
		c.migrationDataProp.Set("数据迁移服务未接入")
	}
}

func (c *controller) handleImportLegacyConfig() {
	if c.deps.Settings == nil {
		c.showBanner("设置服务不可用", fluiduiapp.ColorDanger)
		return
	}
	updated := c.deps.Settings.ImportLegacyConfig()
	c.applySettingsToProps(updated)
	c.refreshStorageAndMigrationStatus()
	c.showBanner("已从旧版配置导入偏好设置", fluiduiapp.ColorPrimaryInk)
}

func (c *controller) handleImportLegacyData() {
	if c.deps.Migration == nil {
		c.showBanner("迁移服务不可用", fluiduiapp.ColorDanger)
		return
	}
	go func() {
		res := c.deps.Migration.ImportLegacyData(migration.LegacyImportRequest{})
		c.refreshStorageAndMigrationStatus()
		if res.OK {
			c.showBanner(firstNonEmpty(res.Message, "旧版历史数据迁移完成"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "迁移存在跳过或失败项"), fluiduiapp.ColorWarning)
		}
	}()
}

func (c *controller) refreshReleaseStatus() {
	if c.deps.Release == nil {
		c.backupSummaryProp.Set("备份服务未接入")
		c.backupDirProp.Set("-")
		c.backupLatestProp.Set("-")
		c.backupCanRestProp.Set(false)
		return
	}
	st := c.deps.Release.Status()
	if st.BackupCount > 0 {
		c.backupSummaryProp.Set(fmt.Sprintf("%d 个 / %s", st.BackupCount, fluiduiapp.FormatBytes(st.BackupBytes)))
	} else {
		c.backupSummaryProp.Set("暂无检查点")
	}
	c.backupDirProp.Set(firstNonEmpty(st.BackupDir, "-"))
	c.backupLatestProp.Set(firstNonEmpty(st.LatestBackup, "暂无最近检查点"))
	c.backupCanRestProp.Set(strings.TrimSpace(st.LatestBackup) != "")
}

func (c *controller) handleCreateCheckpoint() {
	if c.deps.Release == nil {
		c.showBanner("回滚备份服务不可用", fluiduiapp.ColorDanger)
		return
	}
	go func() {
		res := c.deps.Release.CreateRollbackCheckpoint(release.BackupRequest{Reason: "settings_manual"})
		c.refreshReleaseStatus()
		if res.OK {
			c.showBanner(fmt.Sprintf("%s（%d 文件 / %s）", firstNonEmpty(res.Message, "已创建回滚检查点"), res.FileCount, fluiduiapp.FormatBytes(res.Bytes)), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "创建回滚检查点失败"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) handleRestoreCheckpoint() {
	if c.deps.Release == nil {
		c.showBanner("回滚备份服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.mu.Lock()
	if !c.restoreArmed {
		c.restoreArmed = true
		if c.restoreTimer != nil {
			c.restoreTimer.Stop()
		}
		c.restoreTimer = time.AfterFunc(armedWindowDuration, func() {
			c.disarmRestore()
		})
		c.mu.Unlock()
		c.restoreBtnLabelProp.Set("确认恢复最近检查点")
		c.restoreBtnVarProp.Set(fluidui.Destructive)
		c.showBanner("再次点击以确认恢复最近检查点（恢复前会自动备份当前数据）", fluiduiapp.ColorWarning)
		return
	}
	c.restoreArmed = false
	if c.restoreTimer != nil {
		c.restoreTimer.Stop()
		c.restoreTimer = nil
	}
	c.mu.Unlock()

	c.restoreBtnLabelProp.Set("恢复最近检查点")
	c.restoreBtnVarProp.Set(fluidui.Outline)

	go func() {
		res := c.deps.Release.RestoreRollbackCheckpoint(release.RestoreRequest{
			Confirm:                true,
			CreatePreRestoreBackup: true,
		})
		c.refreshReleaseStatus()
		c.syncFromSettings()
		if res.OK {
			c.showBanner(fmt.Sprintf("%s（恢复 %d 文件）", firstNonEmpty(res.Message, "回滚检查点已恢复"), res.FileCount), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "恢复检查点失败"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) disarmRestore() {
	c.mu.Lock()
	c.restoreArmed = false
	c.restoreTimer = nil
	c.mu.Unlock()
	c.restoreBtnLabelProp.Set("恢复最近检查点")
	c.restoreBtnVarProp.Set(fluidui.Outline)
}

// ============================================================================
// Section 8: 平台与诊断
// ============================================================================

func (c *controller) buildDiagnosticsSection() fluidui.Element {
	envCard := sectionCard(
		"运行环境与性能指标",
		"查看 Fancun 运行时环境、能力接入情况、搜索 p95 耗时和日志文件状态。",
		statusLine("运行时环境", c.diagRuntimeProp),
		statusLine("能力接入", c.diagCapsProp),
		statusLine("搜索性能", c.diagPerfProp),
		statusLine("运行日志", c.diagLogsProp),
		statusLine("旧版共存检测", c.diagLegacyProp),
		fluidui.FlexRow(
			fluidui.Button("刷新平台诊断").
				Variant(fluidui.Outline).
				Small().
				OnClick(func() {
					c.refreshPlatformStatus()
					c.showBanner("平台诊断信息已刷新", fluiduiapp.ColorPrimaryInk)
				}),
			fluidui.Button("导出诊断包").
				Variant(fluidui.Secondary).
				Small().
				OnClick(c.handleExportDiagnostics),
			fluidui.Button("交接旧版热键冲突").
				ID("settings-legacy-handoff-btn").
				Variant(fluidui.Outline).
				Small().
				BindText(c.handoffBtnLabelProp).
				BindVisible(c.diagShowHandProp).
				OnClick(c.handleLegacyHandoff),
		).Gap(8).Wrap(),
	)
	return fluidui.FlexColumn(envCard).Gap(14)
}

func (c *controller) handleLegacyHandoff() {
	if c.deps.Platform == nil {
		c.showBanner("平台服务不可用", fluiduiapp.ColorDanger)
		return
	}
	c.mu.Lock()
	if !c.handoffArmed {
		c.handoffArmed = true
		if c.handoffTimer != nil {
			c.handoffTimer.Stop()
		}
		c.handoffTimer = time.AfterFunc(armedWindowDuration, func() {
			c.disarmHandoff()
		})
		c.mu.Unlock()
		c.handoffBtnLabelProp.Set("确认交接旧版冲突")
		c.handoffBtnVarProp.Set(fluidui.Destructive)
		c.showBanner("再次点击以确认关闭旧版进程并重注册快捷键", fluiduiapp.ColorWarning)
		return
	}
	c.handoffArmed = false
	if c.handoffTimer != nil {
		c.handoffTimer.Stop()
		c.handoffTimer = nil
	}
	c.mu.Unlock()

	c.handoffBtnLabelProp.Set("交接旧版热键冲突")
	c.handoffBtnVarProp.Set(fluidui.Outline)

	go func() {
		res := c.deps.Platform.ResolveLegacyConflict(platform.LegacyHandoffRequest{Confirm: true})
		c.refreshPlatformStatus()
		if res.OK {
			c.showBanner(firstNonEmpty(res.Message, "旧版冲突交接完成"), fluiduiapp.ColorPrimaryInk)
		} else {
			c.showBanner(firstNonEmpty(res.Message, "旧版冲突交接未完成"), fluiduiapp.ColorDanger)
		}
	}()
}

func (c *controller) disarmHandoff() {
	c.mu.Lock()
	c.handoffArmed = false
	c.handoffTimer = nil
	c.mu.Unlock()
	c.handoffBtnLabelProp.Set("交接旧版热键冲突")
	c.handoffBtnVarProp.Set(fluidui.Outline)
}

func (c *controller) refreshPlatformStatus() {
	if c.deps.Platform != nil {
		env := c.deps.Platform.Status()
		c.applyShellStatus(env.Shell)
		c.applyFileSearchStatus(env.FileSearch)

		// Diagnostics section
		d := env.Diagnostics
		c.diagRuntimeProp.Set(fmt.Sprintf("%s/%s · %s · PID %d · %s", d.OS, d.Arch, d.GoVersion, d.ProcessID, fluiduiapp.FormatBytes(d.ExecutableBytes)))
		enabledCaps := 0
		for _, capItem := range env.Capabilities {
			if capItem.Enabled {
				enabledCaps++
			}
		}
		c.diagCapsProp.Set(fmt.Sprintf("%d 已启用 / 共 %d 项能力", enabledCaps, len(env.Capabilities)))

		perf := env.SearchPerformance
		if perf.SampleCount > 0 {
			c.diagPerfProp.Set(fmt.Sprintf("p95 %dms（目标 %dms）· 平均 %dms · 样本 %d", perf.P95Ms, perf.TargetP95Ms, perf.AverageMs, perf.SampleCount))
		} else {
			c.diagPerfProp.Set(fmt.Sprintf("暂无查询样本（目标 p95 < %dms）", perf.TargetP95Ms))
		}

		logState := "待写入"
		if env.Logs.Exists {
			logState = fluiduiapp.FormatBytes(env.Logs.Bytes)
		} else if !env.Logs.DirectoryExists {
			logState = "目录未创建"
		}
		c.diagLogsProp.Set(fmt.Sprintf("%s · %s", logState, firstNonEmpty(env.Logs.Path, "-")))

		leg := env.LegacyRuntime
		c.diagShowHandProp.Set(leg.ProcessRunning || leg.HotkeyConflictLikely)
		if leg.HotkeyConflictLikely {
			c.diagLegacyProp.Set("检测到旧版热键冲突：" + strings.Join(leg.Notes, "；"))
		} else if leg.ProcessRunning {
			c.diagLegacyProp.Set(fmt.Sprintf("旧版进程运行中 (%s PID %d)", firstNonEmpty(leg.ProcessName, "x-tools.exe"), leg.ProcessID))
		} else {
			c.diagLegacyProp.Set("未发现旧版运行时冲突")
		}
		return
	}

	// Fallback when Platform is nil but FileSearch is provided directly.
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
	if sh.AutostartEnabled {
		if sh.AutostartCommandValid && sh.AutostartHiddenArgPresent {
			c.silentStartProp.Set("已启用且已校验 --hidden 静默启动：" + sh.AutostartPath)
		} else if len(sh.AutostartNotes) > 0 {
			c.silentStartProp.Set("已启用开机自启（需检查）：" + strings.Join(sh.AutostartNotes, "；"))
		} else {
			c.silentStartProp.Set("已启用开机自启：" + firstNonEmpty(sh.AutostartPath, "默认注册表项"))
		}
	} else if sh.AutostartSupported {
		c.silentStartProp.Set("开机自启默认附加 --hidden 静默托盘启动参数（当前未启用）")
	} else {
		c.silentStartProp.Set("当前运行态未启用开机自启校验（静默启动默认由托盘承载）")
	}

	c.hkToggleStatProp.Set(formatHotkeyStatus(sh.GlobalHotkeyRegistered, firstNonEmpty(sh.GlobalHotkey, c.hkToggleProp.Get())))
	c.hkShotStatProp.Set(formatHotkeyStatus(sh.ScreenshotHotkeyRegistered, firstNonEmpty(sh.ScreenshotHotkey, c.hkScreenshotProp.Get())))
	c.hkPinStatProp.Set(formatHotkeyStatus(sh.PinClipboardHotkeyRegistered, firstNonEmpty(sh.PinClipboardHotkey, c.hkPinClipProp.Get())))
	c.hkErrorProp.Set(sh.LastError)
	c.hkHasErrorProp.Set(strings.TrimSpace(sh.LastError) != "" && (!sh.GlobalHotkeyRegistered || !sh.ScreenshotHotkeyRegistered || !sh.PinClipboardHotkeyRegistered))
}

func formatHotkeyStatus(registered bool, combo string) string {
	if registered {
		return "已注册 · " + combo
	}
	return "未注册 · " + combo
}

func (c *controller) applyFileSearchStatus(fs platform.FileSearchStatus) {
	c.idxCountProp.Set(strconv.Itoa(fs.IndexedCount))
	c.idxVolumesProp.Set(strconv.Itoa(fs.VolumeCount))

	switch {
	case fs.ServiceRunning:
		c.idxServiceProp.Set("运行中")
	case fs.ServiceInstalled:
		c.idxServiceProp.Set("已停止")
	case fs.Ready:
		c.idxServiceProp.Set("内存索引就绪")
	default:
		c.idxServiceProp.Set("未安装")
	}
	c.idxCanInstallProp.Set(!fs.ServiceInstalled && !fs.ServiceRunning)

	detail := firstNonEmpty(fs.CoverageHint, fs.Provider)
	if fs.Indexing {
		detail = "正在后台扫描并建立文件索引..."
	} else if detail == "" {
		detail = fmt.Sprintf("索引已索引 %d 项文件", fs.IndexedCount)
	}
	c.idxDetailProp.Set(detail)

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
	c.idxErrorProp.Set(errMsg)
	c.idxHasErrorProp.Set(errMsg != "")
}
