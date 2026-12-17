import { computed, ref, toRaw } from 'vue'
import { defineStore } from 'pinia'
import { checkForAppUpdates, downloadAndLaunchAppUpdate, getAppUpdateStatus } from '../services/appUpdateApi'
import { exportDiagnosticsBundle, getPlatformStatus, installFileSearchService, resolveLegacyConflict } from '../services/platformApi'
import { createLauncherDraft, getLauncherStatus, removeLauncher, upsertLauncher } from '../services/launchersApi'
import { getLegacyDataStatus, importLegacyData } from '../services/migrationApi'
import { applyTheme, publishTheme } from '../lib/theme'
import { listPlugins } from '../services/pluginsApi'
import { createRollbackCheckpoint as createReleaseRollbackCheckpoint, getReleaseBackupStatus, restoreRollbackCheckpoint as restoreReleaseRollbackCheckpoint } from '../services/releaseApi'
import { clearSearchUsage, getSearchUsageStatus } from '../services/searchUsageApi'
import { clearSecret as clearStoredSecret, getSecretStatus, saveSecret as saveStoredSecret } from '../services/secretsApi'
import {
  getLegacyConfigStatus,
  getSettingsStorageStatus,
  getSettings,
  importLegacyConfig,
  resetSettings,
  updateSettings,
} from '../services/settingsApi'
import type {
  AppUpdateResult,
  AppUpdateStatus,
  AppSettings,
  ActionResult,
  DiagnosticsExportResult,
  HotkeySettings,
  Launcher,
  LauncherStatus,
  LegacyConfigStatus,
  LegacyDataStatus,
  LegacyHandoffResult,
  LegacyImportResult,
  PlatformStatus,
  PluginManifest,
  ReleaseBackupResult,
  ReleaseBackupStatus,
  ReleaseRestoreResult,
  SearchUsageClearResult,
  SearchUsageStatus,
  SecretActionResult,
  SecretStatus,
  SettingsStorageStatus,
} from '../types/fancun'


const ARMED_TIMEOUT_MS = 5000

export const useSettingsStore = defineStore('settings', () => {
  const settings = ref<AppSettings | null>(null)
  const legacyStatus = ref<LegacyConfigStatus | null>(null)
  const legacyDataStatus = ref<LegacyDataStatus | null>(null)
  const legacyImportResult = ref<LegacyImportResult | null>(null)
  const releaseBackupStatus = ref<ReleaseBackupStatus | null>(null)
  const releaseBackupResult = ref<ReleaseBackupResult | null>(null)
  const releaseRestoreResult = ref<ReleaseRestoreResult | null>(null)
  const appUpdateStatus = ref<AppUpdateStatus | null>(null)
  const appUpdateResult = ref<AppUpdateResult | null>(null)
  const diagnosticsExportResult = ref<DiagnosticsExportResult | null>(null)
  const legacyHandoffResult = ref<LegacyHandoffResult | null>(null)
  const storageStatus = ref<SettingsStorageStatus | null>(null)
  const platformStatus = ref<PlatformStatus | null>(null)
  const fileSearchServiceActionResult = ref<ActionResult | null>(null)
  const searchUsageStatus = ref<SearchUsageStatus | null>(null)
  const searchUsageClearResult = ref<SearchUsageClearResult | null>(null)
  const secretStatus = ref<SecretStatus | null>(null)
  const secretActionResult = ref<SecretActionResult | null>(null)
  const pluginManifests = ref<PluginManifest[]>([])
  const secretInputs = ref<Record<string, string>>({
    ai_api_key: '',
  })
  const launcherStatus = ref<LauncherStatus | null>(null)
  const launcherDraft = ref<Launcher>(createLauncherDraft())
  const launcherDeleteArmedId = ref('')
  const searchUsageClearArmed = ref(false)
  const secretClearArmedKind = ref('')
  const resetArmed = ref(false)
  const searchExcludeFoldersDraft = ref('')
  const searchExcludePatternsDraft = ref('')
  const searchIncludeExtensionsDraft = ref('')
  const searchExcludeExtensionsDraft = ref('')
  const screenshotRedactKeywordsDraft = ref('')
  const feedback = ref('')
  const feedbackTone = ref<'success' | 'danger'>('success')
  const loadError = ref('')
  const isLoading = ref(false)
  const isSaving = ref(false)
  const isMigrating = ref(false)
  const isCreatingRollbackCheckpoint = ref(false)
  const isRestoringRollbackCheckpoint = ref(false)
  const isCheckingUpdate = ref(false)
  const isInstallingUpdate = ref(false)
  const isExportingDiagnostics = ref(false)
  const isResolvingLegacyConflict = ref(false)
  const isInstallingSearchService = ref(false)
  const legacyHandoffMode = ref<'graceful' | 'force' | ''>('')
  const rollbackRestoreArmed = ref(false)
  let feedbackTimer: number | undefined
  const armedTimers = new Map<string, number>()
  const loadedSections = new Set<string>()
  const inFlightSections = new Map<string, Promise<void>>()

  const hasSettings = computed(() => Boolean(settings.value))
  const visiblePluginManifests = computed(() => pluginManifests.value)
  const enabledPluginCount = computed(() => visiblePluginManifests.value.filter((plugin) => pluginEnabled(plugin.id)).length)

  function setArmedTimer(key: string, onExpire: () => void) {
    clearArmedTimer(key)
    const timer = window.setTimeout(() => {
      armedTimers.delete(key)
      onExpire()
    }, ARMED_TIMEOUT_MS)
    armedTimers.set(key, timer)
  }

  function clearArmedTimer(key: string) {
    const timer = armedTimers.get(key)
    if (timer !== undefined) {
      window.clearTimeout(timer)
      armedTimers.delete(key)
    }
  }

  function loadResourceOnce(key: string, fetcher: () => Promise<void>) {
    if (loadedSections.has(key)) return Promise.resolve()
    const pending = inFlightSections.get(key)
    if (pending) return pending
    const task = fetcher()
      .then(() => {
        loadedSections.add(key)
      })
      .catch(() => {
        // Non-critical diagnostic/auxiliary sections fail gracefully without blocking settings.
      })
      .finally(() => {
        inFlightSections.delete(key)
      })
    inFlightSections.set(key, task)
    return task
  }

  async function ensureSectionLoaded(section: string) {
    const tasks: Array<Promise<void>> = []
    if (section === 'general' || section === 'hotkeys' || section === 'search' || section === 'advanced' || section === 'data') {
      tasks.push(loadResourceOnce('platform', async () => { platformStatus.value = await getPlatformStatus() }))
    }
    if (section === 'general' || section === 'data' || section === 'advanced') {
      tasks.push(loadResourceOnce('appUpdate', async () => { appUpdateStatus.value = await getAppUpdateStatus() }))
      tasks.push(loadResourceOnce('legacyConfig', async () => { legacyStatus.value = await getLegacyConfigStatus() }))
      tasks.push(loadResourceOnce('legacyData', async () => { legacyDataStatus.value = await getLegacyDataStatus() }))
    }
    if (section === 'plugins') {
      tasks.push(loadResourceOnce('plugins', async () => { pluginManifests.value = await listPlugins() }))
    }
    if (section === 'launchers') {
      tasks.push(loadResourceOnce('launchers', async () => {
        const nextLaunchers = await getLauncherStatus()
        launcherStatus.value = nextLaunchers
        if (!launcherDraft.value.name && nextLaunchers.items[0]) {
          editLauncher(nextLaunchers.items[0])
        }
      }))
    }
    if (section === 'ocr') {
      tasks.push(loadResourceOnce('secrets', async () => { secretStatus.value = await getSecretStatus() }))
    }
    if (section === 'search') {
      tasks.push(loadResourceOnce('searchUsage', async () => { searchUsageStatus.value = await getSearchUsageStatus() }))
    }
    if (section === 'data' || section === 'advanced') {
      tasks.push(loadResourceOnce('storage', async () => { storageStatus.value = await getSettingsStorageStatus() }))
      tasks.push(loadResourceOnce('releaseBackup', async () => { releaseBackupStatus.value = await getReleaseBackupStatus() }))
    }
    if (tasks.length) {
      await Promise.all(tasks)
    }
  }

  async function load(activeSection = 'general') {
    isLoading.value = true
    loadError.value = ''
    loadedSections.clear()
    try {
      const nextSettings = await getSettings()
      settings.value = nextSettings
      applyTheme(nextSettings.general.theme)
      syncTextDraftsFromSettings()
      isLoading.value = false
      // Load auxiliary status panels asynchronously after settings render immediately.
      void ensureSectionLoaded(activeSection)
    } catch (error) {
      loadError.value = formatError(error, '设置加载失败')
      showFeedback(`设置加载失败: ${shortError(loadError.value)}`, 'danger')
      isLoading.value = false
    }
  }

  async function save() {
    if (!settings.value) return
    const hotkeyValidation = validateHotkeys(settings.value.hotkeys)
    if (hotkeyValidation) {
      showFeedback(hotkeyValidation, 'danger')
      return
    }
    syncSearchDraftsToSettings()
    isSaving.value = true
    try {
      settings.value = await updateSettings(settings.value)
      syncTextDraftsFromSettings()
      publishTheme(settings.value.general.theme)
      storageStatus.value = await getSettingsStorageStatus()
      await refreshPlatformStatus()
      showFeedback(isStorageHealthy(storageStatus.value) ? '设置已保存' : '设置保存失败', isStorageHealthy(storageStatus.value) ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`设置保存失败: ${shortError(formatError(error, '设置保存失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function saveSearchSettings() {
    if (!settings.value) return
    syncSearchDraftsToSettings()
    isSaving.value = true
    try {
      settings.value = await updateSettings(settings.value)
      syncTextDraftsFromSettings()
      storageStatus.value = await getSettingsStorageStatus()
      await refreshPlatformStatus()
      showFeedback(isStorageHealthy(storageStatus.value) ? '搜索排除规则已保存' : '搜索排除规则保存失败', isStorageHealthy(storageStatus.value) ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`搜索排除规则保存失败: ${shortError(formatError(error, '保存失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function applyHotkeys() {
    if (!settings.value) return
    const validation = validateHotkeys(settings.value.hotkeys)
    if (validation) {
      showFeedback(validation, 'danger')
      return
    }
    normalizeAllHotkeys(settings.value.hotkeys)

    isSaving.value = true
    try {
      settings.value = await updateSettings(settings.value)
      syncTextDraftsFromSettings()
      publishTheme(settings.value.general.theme)
      storageStatus.value = await getSettingsStorageStatus()
      await refreshPlatformStatus()
      const shell = platformStatus.value?.shell
      if (shell?.lastError) {
        showFeedback(`快捷键已保存，注册失败: ${shortError(shell.lastError)}`, 'danger')
        return
      }
      showFeedback(isStorageHealthy(storageStatus.value) ? '快捷键已应用' : '快捷键保存失败', isStorageHealthy(storageStatus.value) ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`快捷键保存失败: ${shortError(formatError(error, '快捷键保存失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function reset() {
    clearArmedTimer('reset')
    resetArmed.value = false
    isSaving.value = true
    try {
      settings.value = await resetSettings()
      syncTextDraftsFromSettings()
      publishTheme(settings.value.general.theme)
      storageStatus.value = await getSettingsStorageStatus()
      await refreshPlatformStatus()
      showFeedback(isStorageHealthy(storageStatus.value) ? '已恢复默认设置' : '恢复默认失败', isStorageHealthy(storageStatus.value) ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`恢复默认失败: ${shortError(formatError(error, '恢复默认失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function confirmReset() {
    if (!resetArmed.value) {
      resetArmed.value = true
      setArmedTimer('reset', () => {
        resetArmed.value = false
      })
      showFeedback('再次点击确认恢复默认设置', 'danger')
      return
    }
    await reset()
  }

  async function importLegacy() {
    isSaving.value = true
    try {
      settings.value = await importLegacyConfig()
      syncTextDraftsFromSettings()
      publishTheme(settings.value.general.theme)
      legacyStatus.value = await getLegacyConfigStatus()
      storageStatus.value = await getSettingsStorageStatus()
      await refreshPlatformStatus()
      showFeedback(isStorageHealthy(storageStatus.value) ? '旧版配置已导入' : '旧版配置导入失败', isStorageHealthy(storageStatus.value) ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`旧版配置导入失败: ${shortError(formatError(error, '导入失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function refreshLegacyDataStatus() {
    try {
      legacyDataStatus.value = await getLegacyDataStatus()
      showFeedback(legacyDataStatus.value.exists ? '旧历史状态已刷新' : '未发现旧历史数据', 'success')
    } catch (error) {
      showFeedback(`旧历史状态刷新失败: ${shortError(formatError(error, '刷新失败'))}`, 'danger')
    }
  }

  async function importLegacyHistoryData() {
    isMigrating.value = true
    try {
      legacyImportResult.value = await importLegacyData({ limit: 5000 })
      legacyDataStatus.value = await getLegacyDataStatus()
      const imported = legacyImportResult.value.sources.reduce((total, source) => total + source.imported, 0)
      if (legacyImportResult.value.ok) {
        showFeedback(imported > 0 ? `旧历史已迁移 ${imported} 条` : '旧历史已检查，无新增记录', 'success')
      } else {
        showFeedback('旧历史迁移完成，但有失败项', 'danger')
      }
    } catch (error) {
      showFeedback(`旧历史迁移失败: ${shortError(formatError(error, '迁移失败'))}`, 'danger')
    } finally {
      isMigrating.value = false
    }
  }

  async function createRollbackCheckpoint() {
    isCreatingRollbackCheckpoint.value = true
    try {
      releaseBackupResult.value = await createReleaseRollbackCheckpoint({ reason: 'manual_settings_checkpoint' })
      releaseBackupStatus.value = await getReleaseBackupStatus()
      showFeedback(
        releaseBackupResult.value.ok ? releaseBackupResult.value.message : `检查点失败: ${shortError(releaseBackupResult.value.message)}`,
        releaseBackupResult.value.ok ? 'success' : 'danger',
      )
    } catch (error) {
      showFeedback(`回滚检查点创建失败: ${shortError(formatError(error, '创建失败'))}`, 'danger')
    } finally {
      isCreatingRollbackCheckpoint.value = false
    }
  }

  async function restoreLatestRollbackCheckpoint() {
    if (!rollbackRestoreArmed.value) {
      rollbackRestoreArmed.value = true
      setArmedTimer('rollbackRestore', () => {
        rollbackRestoreArmed.value = false
      })
      showFeedback('再次点击确认恢复最近检查点', 'danger')
      return
    }
    clearArmedTimer('rollbackRestore')
    isRestoringRollbackCheckpoint.value = true
    try {
      releaseRestoreResult.value = await restoreReleaseRollbackCheckpoint({
        path: releaseBackupStatus.value?.latestBackup,
        confirm: true,
        createPreRestoreBackup: true,
      })
      releaseBackupStatus.value = await getReleaseBackupStatus()
      showFeedback(releaseRestoreResult.value.message, releaseRestoreResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`回滚恢复失败: ${shortError(formatError(error, '恢复失败'))}`, 'danger')
    } finally {
      rollbackRestoreArmed.value = false
      isRestoringRollbackCheckpoint.value = false
    }
  }

  async function checkForUpdates() {
    isCheckingUpdate.value = true
    try {
      appUpdateResult.value = await checkForAppUpdates()
      appUpdateStatus.value = appUpdateResult.value.status
      showFeedback(appUpdateResult.value.message, appUpdateResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`检查应用更新失败: ${shortError(formatError(error, '检查失败'))}`, 'danger')
    } finally {
      isCheckingUpdate.value = false
    }
  }

  async function installAvailableUpdate() {
    isInstallingUpdate.value = true
    try {
      appUpdateResult.value = await downloadAndLaunchAppUpdate()
      appUpdateStatus.value = appUpdateResult.value.status
      showFeedback(appUpdateResult.value.message, appUpdateResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`下载或启动更新安装器失败: ${shortError(formatError(error, '安装失败'))}`, 'danger')
    } finally {
      isInstallingUpdate.value = false
    }
  }

  async function exportDiagnostics() {
    isExportingDiagnostics.value = true
    try {
      diagnosticsExportResult.value = await exportDiagnosticsBundle()
      platformStatus.value = await getPlatformStatus()
      showFeedback(
        diagnosticsExportResult.value.ok ? diagnosticsExportResult.value.message : `诊断导出失败: ${shortError(diagnosticsExportResult.value.message)}`,
        diagnosticsExportResult.value.ok ? 'success' : 'danger',
      )
    } catch (error) {
      showFeedback(`诊断导出失败: ${shortError(formatError(error, '导出失败'))}`, 'danger')
    } finally {
      isExportingDiagnostics.value = false
    }
  }

  async function resolveLegacyHandoff(force = false) {
    const mode = force ? 'force' : 'graceful'
    if (legacyHandoffMode.value !== mode) {
      legacyHandoffMode.value = mode
      setArmedTimer('legacyHandoff', () => {
        legacyHandoffMode.value = ''
      })
      showFeedback(force ? '再次点击确认强制结束旧版 x-tools' : '再次点击确认关闭旧版 x-tools 并重试 Alt+Q', 'danger')
      return
    }
    clearArmedTimer('legacyHandoff')
    isResolvingLegacyConflict.value = true
    try {
      legacyHandoffResult.value = await resolveLegacyConflict({ confirm: true, force, timeoutMs: force ? 1500 : 3000 })
      platformStatus.value = await getPlatformStatus()
      showFeedback(legacyHandoffResult.value.message, legacyHandoffResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`旧版交接失败: ${shortError(formatError(error, '交接失败'))}`, 'danger')
    } finally {
      legacyHandoffMode.value = ''
      isResolvingLegacyConflict.value = false
    }
  }




  function setScreenshotRedactKeywords(value: string) {
    if (!settings.value) return
    screenshotRedactKeywordsDraft.value = value
    settings.value.screenshot.redactKeywords = linesToList(value)
  }

  function screenshotRedactKeywordsText() {
    return screenshotRedactKeywordsDraft.value
  }

  function setSearchExcludeFolders(value: string) {
    if (!settings.value) return
    searchExcludeFoldersDraft.value = value
    ensureSearchSettings()
    settings.value.search.fileExcludeFolders = multilineToList(value)
  }

  function searchExcludeFoldersText() {
    return searchExcludeFoldersDraft.value
  }

  function setSearchExcludePatterns(value: string) {
    if (!settings.value) return
    searchExcludePatternsDraft.value = value
    ensureSearchSettings()
    settings.value.search.fileExcludePatterns = multilineToList(value)
  }

  function searchExcludePatternsText() {
    return searchExcludePatternsDraft.value
  }

  function setSearchIncludeExtensions(value: string) {
    if (!settings.value) return
    searchIncludeExtensionsDraft.value = value
    ensureSearchSettings()
    settings.value.search.fileIncludeExtensions = multilineToList(value)
  }

  function searchIncludeExtensionsText() {
    return searchIncludeExtensionsDraft.value
  }

  function setSearchExcludeExtensions(value: string) {
    if (!settings.value) return
    searchExcludeExtensionsDraft.value = value
    ensureSearchSettings()
    settings.value.search.fileExcludeExtensions = multilineToList(value)
  }

  function searchExcludeExtensionsText() {
    return searchExcludeExtensionsDraft.value
  }

  function syncTextDraftsFromSettings() {
    screenshotRedactKeywordsDraft.value = settings.value?.screenshot.redactKeywords.join('\n') ?? ''
    ensureSearchSettings()
    searchExcludeFoldersDraft.value = settings.value?.search.fileExcludeFolders.join('\n') ?? ''
    searchExcludePatternsDraft.value = settings.value?.search.fileExcludePatterns.join('\n') ?? ''
    searchIncludeExtensionsDraft.value = settings.value?.search.fileIncludeExtensions.join('\n') ?? ''
    searchExcludeExtensionsDraft.value = settings.value?.search.fileExcludeExtensions.join('\n') ?? ''
  }

  function syncSearchDraftsToSettings() {
    if (!settings.value) return
    ensureSearchSettings()
    settings.value.search.fileExcludeFolders = multilineToList(searchExcludeFoldersDraft.value)
    settings.value.search.fileExcludePatterns = multilineToList(searchExcludePatternsDraft.value)
    settings.value.search.fileIncludeExtensions = multilineToList(searchIncludeExtensionsDraft.value)
    settings.value.search.fileExcludeExtensions = multilineToList(searchExcludeExtensionsDraft.value)
  }

  function ensureSearchSettings() {
    if (!settings.value) return
    if (!settings.value.search) {
      settings.value.search = {
        fileExcludeFolders: [],
        fileExcludePatterns: [],
        fileIncludeExtensions: [],
        fileExcludeExtensions: [],
      }
    }
    settings.value.search.fileExcludeFolders ??= []
    settings.value.search.fileExcludePatterns ??= []
    settings.value.search.fileIncludeExtensions ??= []
    settings.value.search.fileExcludeExtensions ??= []
  }


  function pluginEnabled(id: string) {
    return settings.value?.plugins.enabled[id] !== false
  }

  function setPluginEnabled(id: string, enabled: boolean) {
    if (!settings.value) return
    if (!settings.value.plugins.enabled) {
      settings.value.plugins.enabled = {}
    }
    settings.value.plugins.enabled[id] = enabled
  }

  function setHotkey(key: keyof HotkeySettings, value: string) {
    if (!settings.value) return
    settings.value.hotkeys[key] = value
  }

  function stageHotkey(key: keyof HotkeySettings, value: string) {
    if (!settings.value) return
    const normalized = normalizeHotkeyValue(value)
    settings.value.hotkeys[key] = normalized.value || value.trim().toLowerCase()
    showFeedback('快捷键已暂存，点击应用快捷键生效')
  }

  function normalizeHotkey(key: keyof HotkeySettings) {
    if (!settings.value) return
    const current = settings.value.hotkeys[key]
    const normalized = normalizeHotkeyValue(current)
    settings.value.hotkeys[key] = normalized.value || current.trim().toLowerCase()
  }

  function editLauncher(launcher: Launcher) {
    launcherDraft.value = cloneLauncher(launcher)
    clearArmedTimer('launcherDelete')
    launcherDeleteArmedId.value = ''
  }

  function newLauncher() {
    launcherDraft.value = createLauncherDraft()
    clearArmedTimer('launcherDelete')
    launcherDeleteArmedId.value = ''
  }

  async function saveLauncher() {
    const draft = cloneLauncher(launcherDraft.value)
    if (!draft.name || !draft.target) {
      showFeedback('启动项需要名称和目标', 'danger')
      return
    }
    isSaving.value = true
    try {
      launcherStatus.value = await upsertLauncher(draft)
      if (launcherStatus.value.lastSaveError) {
        showFeedback(`启动项保存失败: ${shortError(launcherStatus.value.lastSaveError)}`, 'danger')
        return
      }
      const saved = launcherStatus.value.items.find((item) => item.id === draft.id) ?? launcherStatus.value.items.find((item) => item.name === draft.name && item.target === draft.target)
      if (saved) {
        editLauncher(saved)
      }
      showFeedback('启动项已保存', 'success')
    } catch (error) {
      showFeedback(`启动项保存失败: ${shortError(formatError(error, '保存失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function deleteLauncher() {
    if (!launcherDraft.value.id) {
      newLauncher()
      return
    }
    if (launcherDeleteArmedId.value !== launcherDraft.value.id) {
      const armedId = launcherDraft.value.id
      launcherDeleteArmedId.value = armedId
      setArmedTimer('launcherDelete', () => {
        if (launcherDeleteArmedId.value === armedId) launcherDeleteArmedId.value = ''
      })
      showFeedback('再次点击确认删除启动项', 'danger')
      return
    }
    clearArmedTimer('launcherDelete')
    isSaving.value = true
    try {
      launcherStatus.value = await removeLauncher(launcherDraft.value.id)
      if (launcherStatus.value.lastSaveError) {
        showFeedback(`启动项删除失败: ${shortError(launcherStatus.value.lastSaveError)}`, 'danger')
        return
      }
      if (launcherStatus.value.items[0]) {
        editLauncher(launcherStatus.value.items[0])
      } else {
        newLauncher()
      }
      launcherDeleteArmedId.value = ''
      showFeedback('启动项已删除', 'success')
    } catch (error) {
      showFeedback(`启动项删除失败: ${shortError(formatError(error, '删除失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function clearSearchUsageState() {
    if (!searchUsageClearArmed.value) {
      searchUsageClearArmed.value = true
      setArmedTimer('searchUsageClear', () => {
        searchUsageClearArmed.value = false
      })
      showFeedback('再次点击确认清理搜索收藏和最近使用', 'danger')
      return
    }
    clearArmedTimer('searchUsageClear')
    isSaving.value = true
    try {
      searchUsageClearResult.value = await clearSearchUsage()
      searchUsageStatus.value = searchUsageClearResult.value.status
      showFeedback(searchUsageClearResult.value.message, searchUsageClearResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`搜索收藏和最近使用清理失败: ${shortError(formatError(error, '清理失败'))}`, 'danger')
    } finally {
      searchUsageClearArmed.value = false
      isSaving.value = false
    }
  }

  async function installSearchService() {
    isInstallingSearchService.value = true
    try {
      fileSearchServiceActionResult.value = await installFileSearchService()
      await refreshPlatformStatus()
      showFeedback(fileSearchServiceActionResult.value.message, fileSearchServiceActionResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      fileSearchServiceActionResult.value = {
        ok: false,
        message: formatError(error, '搜索服务安装失败'),
      }
      showFeedback(fileSearchServiceActionResult.value.message, 'danger')
    } finally {
      isInstallingSearchService.value = false
    }
  }

  async function saveSecret(kind: string) {
    const value = secretInputs.value[kind]?.trim() ?? ''
    if (!value) {
      showFeedback('请输入密钥后再保存', 'danger')
      return
    }
    clearArmedTimer('secretClear')
    secretClearArmedKind.value = ''
    isSaving.value = true
    try {
      secretActionResult.value = await saveStoredSecret(kind, value)
      secretStatus.value = secretActionResult.value.status
      if (secretActionResult.value.ok) {
        secretInputs.value[kind] = ''
      }
      showFeedback(secretActionResult.value.message, secretActionResult.value.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(`密钥保存失败: ${shortError(formatError(error, '保存失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  async function clearSecret(kind: string) {
    const confirm = secretClearArmedKind.value === kind
    isSaving.value = true
    try {
      secretActionResult.value = await clearStoredSecret(kind, confirm)
      secretStatus.value = secretActionResult.value.status
      if (secretActionResult.value.requiresConfirmation) {
        secretClearArmedKind.value = kind
        setArmedTimer('secretClear', () => {
          if (secretClearArmedKind.value === kind) secretClearArmedKind.value = ''
        })
      } else {
        clearArmedTimer('secretClear')
        secretClearArmedKind.value = ''
      }
      showFeedback(
        secretActionResult.value.message,
        secretActionResult.value.ok ? 'success' : 'danger',
      )
    } catch (error) {
      showFeedback(`密钥清除失败: ${shortError(formatError(error, '清除失败'))}`, 'danger')
    } finally {
      isSaving.value = false
    }
  }

  function launcherListText(path: 'keywords' | 'tags') {
    return launcherDraft.value[path]?.join('\n') ?? ''
  }

  function setLauncherList(path: 'keywords' | 'tags', value: string) {
    launcherDraft.value[path] = linesToList(value)
  }

  function showFeedback(message: string, tone: 'success' | 'danger' = 'success') {
    if (feedbackTimer !== undefined) {
      window.clearTimeout(feedbackTimer)
      feedbackTimer = undefined
    }
    feedback.value = message
    feedbackTone.value = tone
    const duration = tone === 'danger' ? 5000 : 2000
    feedbackTimer = window.setTimeout(() => {
      feedbackTimer = undefined
      if (feedback.value === message) {
        feedback.value = ''
      }
    }, duration)
  }

  async function refreshPlatformStatus() {
    try {
      platformStatus.value = await getPlatformStatus()
    } catch {
      platformStatus.value = null
    }
  }

  return {
    settings,
    legacyStatus,
    legacyDataStatus,
    legacyImportResult,
    releaseBackupStatus,
    releaseBackupResult,
    releaseRestoreResult,
    appUpdateStatus,
    appUpdateResult,
    diagnosticsExportResult,
    legacyHandoffResult,
    storageStatus,
    platformStatus,
    fileSearchServiceActionResult,
    searchUsageStatus,
    searchUsageClearResult,
    secretStatus,
    secretActionResult,
    pluginManifests,
    secretInputs,
    searchExcludeFoldersDraft,
    searchExcludePatternsDraft,
    searchIncludeExtensionsDraft,
    searchExcludeExtensionsDraft,
    launcherStatus,
    launcherDraft,
    launcherDeleteArmedId,
    searchUsageClearArmed,
    secretClearArmedKind,
    resetArmed,
    feedback,
    feedbackTone,
    loadError,
    isLoading,
    isSaving,
    isMigrating,
    isCreatingRollbackCheckpoint,
    isRestoringRollbackCheckpoint,
    isCheckingUpdate,
    isInstallingUpdate,
    isExportingDiagnostics,
    isResolvingLegacyConflict,
    isInstallingSearchService,
    legacyHandoffMode,
    rollbackRestoreArmed,
    hasSettings,
    visiblePluginManifests,
    enabledPluginCount,
    load,
    ensureSectionLoaded,
    save,
    saveSearchSettings,
    reset,
    confirmReset,
    applyHotkeys,
    importLegacy,
    refreshLegacyDataStatus,
    importLegacyHistoryData,
    refreshPlatformStatus,
    createRollbackCheckpoint,
    restoreLatestRollbackCheckpoint,
    checkForUpdates,
    installAvailableUpdate,
    exportDiagnostics,
    resolveLegacyHandoff,
    setScreenshotRedactKeywords,
    screenshotRedactKeywordsText,
    setSearchExcludeFolders,
    searchExcludeFoldersText,
    setSearchExcludePatterns,
    searchExcludePatternsText,
    setSearchIncludeExtensions,
    searchIncludeExtensionsText,
    setSearchExcludeExtensions,
    searchExcludeExtensionsText,
    pluginEnabled,
    setPluginEnabled,
    setHotkey,
    stageHotkey,
    normalizeHotkey,
    editLauncher,
    newLauncher,
    saveLauncher,
    deleteLauncher,
    clearSearchUsageState,
    installSearchService,
    saveSecret,
    clearSecret,
    launcherListText,
    setLauncherList,
    showFeedback,
  }
})

function formatError(error: unknown, fallback: string) {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  if (typeof error === 'string' && error.trim()) return error.trim()
  return fallback
}

const hotkeyLabels: Record<keyof HotkeySettings, string> = {
  toggleWindow: '主窗口',
  screenshot: '截图',
  pinClipboard: '贴图',
}

const hotkeyModifierAliases: Record<string, 'ctrl' | 'alt' | 'shift' | 'win'> = {
  ctrl: 'ctrl',
  control: 'ctrl',
  alt: 'alt',
  option: 'alt',
  shift: 'shift',
  win: 'win',
  windows: 'win',
  meta: 'win',
  cmd: 'win',
  command: 'win',
}

const hotkeyKeyAliases: Record<string, string> = {
  spacebar: 'space',
  return: 'enter',
  esc: 'escape',
  del: 'delete',
}

function validateHotkeys(hotkeys: HotkeySettings) {
  for (const key of Object.keys(hotkeyLabels) as Array<keyof HotkeySettings>) {
    const normalized = normalizeHotkeyValue(hotkeys[key])
    if (!normalized.value) {
      return `${hotkeyLabels[key]}快捷键无效: ${normalized.error}`
    }
    hotkeys[key] = normalized.value
  }

  const seen = new Map<string, string>()
  for (const key of Object.keys(hotkeyLabels) as Array<keyof HotkeySettings>) {
    const existing = seen.get(hotkeys[key])
    if (existing) {
      return `${existing}和${hotkeyLabels[key]}快捷键不能相同`
    }
    seen.set(hotkeys[key], hotkeyLabels[key])
  }
  return ''
}

function normalizeAllHotkeys(hotkeys: HotkeySettings) {
  for (const key of Object.keys(hotkeyLabels) as Array<keyof HotkeySettings>) {
    const normalized = normalizeHotkeyValue(hotkeys[key])
    if (normalized.value) {
      hotkeys[key] = normalized.value
    }
  }
}

function normalizeHotkeyValue(value: string) {
  const raw = value.trim().toLowerCase()
  if (!raw) return { value: '', error: '不能为空' }

  const tokens = raw.split(/[+\s]+/).map((token) => token.trim()).filter(Boolean)
  const modifiers = new Set<'ctrl' | 'alt' | 'shift' | 'win'>()
  let keyName = ''

  for (const token of tokens) {
    const modifier = hotkeyModifierAliases[token]
    if (modifier) {
      modifiers.add(modifier)
      continue
    }
    if (keyName) {
      return { value: '', error: '只能包含一个主键' }
    }
    const normalizedKey = normalizeHotkeyMainKey(token)
    if (!normalizedKey) {
      return { value: '', error: `不支持 ${token}` }
    }
    keyName = normalizedKey
  }

  if (!keyName) return { value: '', error: '缺少主键' }
  if (!modifiers.size && !isBareFunctionHotkey(keyName)) return { value: '', error: '裸快捷键只支持 F1-F24，其他按键需要 ctrl / alt / shift / win 修饰键' }

  const parts: string[] = []
  for (const modifier of ['ctrl', 'alt', 'shift', 'win'] as const) {
    if (modifiers.has(modifier)) parts.push(modifier)
  }
  parts.push(keyName)
  return { value: parts.join('+'), error: '' }
}

function normalizeHotkeyMainKey(token: string) {
  const aliased = hotkeyKeyAliases[token] ?? token
  if (/^[a-z0-9]$/.test(aliased)) return aliased
  if (/^f([1-9]|1[0-9]|2[0-4])$/.test(aliased)) return aliased
  if (['space', 'tab', 'enter', 'escape', 'backspace', 'delete'].includes(aliased)) return aliased
  return ''
}

function isBareFunctionHotkey(key: string) {
  return /^f([1-9]|1[0-9]|2[0-4])$/.test(key)
}

function cloneLauncher(launcher: Launcher): Launcher {
  return {
    ...structuredClone(toRaw(launcher)),
    keywords: [...(launcher.keywords ?? [])],
    tags: [...(launcher.tags ?? [])],
  }
}

function linesToList(value: string) {
  const seen = new Set<string>()
  return value
    .split(/\r?\n|,/)
    .map((item) => item.trim())
    .filter((item) => {
      if (!item) return false
      const key = item.toLowerCase()
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
}

function multilineToList(value: string) {
  const seen = new Set<string>()
  return value
    .split(/\r?\n/)
    .map((item) => item.trim())
    .filter((item) => {
      if (!item) return false
      const key = item.toLowerCase()
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
}

function isStorageHealthy(status: SettingsStorageStatus) {
  return status.exists && status.readBackOk && !status.lastSaveError && !status.readBackError
}

function shortError(message: string) {
  const text = message.trim()
  return text.length > 72 ? `${text.slice(0, 69)}...` : text
}
