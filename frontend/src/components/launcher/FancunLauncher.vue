<script setup lang="ts">
import '../../styles/views/launcher.css'
import {
  AppWindow,
  CalendarDays,
  Camera,
  Clipboard,
  Code2,
  CornerDownLeft,
  Copy,
  Database,
  ExternalLink,
  FileText,
  FolderOpen,
  HardDrive,
  ListChecks,
  MoreHorizontal,
  Pin,
  Play,
  Search,
  Settings,
  TerminalSquare,
  Workflow,
} from '@lucide/vue'
import { Window } from '@wailsio/runtime'
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import FancunButton from '../ui/FancunButton.vue'
import { applyLauncherWindowGeometry } from '../../lib/launcherGeometry'
import { useLauncherStore } from '../../stores/launcher'
import { isComposingKeyboardEvent, resolveLauncherKeyAction } from './launcherKeyGuard'
import type { CommandParam, CommandSchema, PreviewAction, SearchResult, SearchResultType } from '../../types/fancun'

const launcher = useLauncherStore()
const searchInput = ref<HTMLInputElement | null>(null)
const resultsPaneRef = ref<HTMLElement | null>(null)
const commandParamDrafts = ref<Record<string, string>>({})
const extraMenuOpen = ref(false)
const extraMenuWrapRef = ref<HTMLElement | null>(null)
const extraMenuRef = ref<HTMLElement | null>(null)
const failedIconAssets = ref<Set<string>>(new Set())
const previewImageUrl = ref('')
const previewImageLoading = ref(false)
let previewImageSeq = 0

const iconMap = {
  app: AppWindow,
  capture: Camera,
  clipboard: Clipboard,
  command: TerminalSquare,
  file: FileText,
  folder: FolderOpen,
  open: ExternalLink,
  pin: Pin,
  plugin: Code2,
  plugin_result: Code2,
  plugin_trigger: Code2,
  settings: Settings,
  workflow: Workflow,
}

const actionIconMap = {
  copy: Copy,
  folder: FolderOpen,
  open: ExternalLink,
  pin: Pin,
  plugin: Code2,
  run: Play,
  settings: Settings,
  workflow: Workflow,
}

const selected = computed(() => launcher.selectedResult)
const preview = computed(() => selected.value?.preview ?? null)
const primaryActions = computed(() => selected.value?.actions.slice(0, 2) ?? [])
const extraActions = computed(() => selected.value?.actions.slice(2) ?? [])
const pluginCommand = computed(() => commandPayload(selected.value))
const pluginCommandExamples = computed(() => pluginCommand.value?.schema.examples?.slice(0, 3) ?? [])
const pluginCommandParams = computed(() => pluginCommand.value?.schema.params ?? [])
const pluginCommandDraft = computed(() => {
  const command = pluginCommand.value
  if (!command) return ''
  const parts = [command.keyword]
  for (const param of command.schema.params ?? []) {
    const value = commandParamDrafts.value[param.name]?.trim()
    if (value) {
      parts.push(value)
    }
  }
  return parts.join(' ')
})
const pluginCommandReady = computed(() => {
  const command = pluginCommand.value
  if (!command) return false
  return (command.schema.params ?? []).every((param) => !param.required || Boolean(commandParamDrafts.value[param.name]?.trim()))
})

async function resizePalette(expanded: boolean) {
  await applyLauncherWindowGeometry(expanded)
}

function resultIcon(type: SearchResultType, icon: string) {
  return iconMap[icon as keyof typeof iconMap] ?? iconMap[type] ?? FileText
}

function actionIcon(action: PreviewAction) {
  return actionIconMap[action.icon as keyof typeof actionIconMap] ?? MoreHorizontal
}

function usableIconAsset(result: SearchResult | null) {
  const asset = result?.iconAsset
  return asset?.kind === 'windows-shell' && asset.url.startsWith('/fancun-file-icons/') && !failedIconAssets.value.has(asset.cacheKey)
    ? asset
    : null
}

function markIconAssetFailed(cacheKey: string) {
  failedIconAssets.value = new Set(failedIconAssets.value).add(cacheKey)
}

function metaIcon(label: string) {
  if (label.includes('时间') || label.includes('日期')) return CalendarDays
  if (label.includes('大小') || label.includes('容量')) return HardDrive
  return FileText
}

function commandPayload(result: SearchResult | null) {
  if (!result || result.type !== 'plugin_trigger' || !isRecord(result.payload)) {
    return null
  }
  const schema = result.payload.commandSchema
  if (!isCommandSchema(schema)) {
    return null
  }
  const keyword = typeof result.payload.keyword === 'string' && result.payload.keyword.trim()
    ? result.payload.keyword.trim()
    : firstUsageToken(schema.usage)
  if (!keyword) {
    return null
  }
  return { keyword, schema }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function isCommandSchema(value: unknown): value is CommandSchema {
  if (!isRecord(value) || typeof value.usage !== 'string') {
    return false
  }
  if (value.params !== undefined && !Array.isArray(value.params)) {
    return false
  }
  if (value.examples !== undefined && !Array.isArray(value.examples)) {
    return false
  }
  return true
}

function firstUsageToken(usage: string) {
  return usage.trim().split(/\s+/)[0]?.replace(/[<>\[\]]/g, '') ?? ''
}

function paramValue(param: CommandParam) {
  return commandParamDrafts.value[param.name] ?? ''
}

function updateParam(param: CommandParam, value: string) {
  commandParamDrafts.value = { ...commandParamDrafts.value, [param.name]: value }
}

async function applyCommandSuggestion(value: string) {
  await launcher.applyCommandSuggestion(value)
  await nextTick()
  searchInput.value?.focus()
  const end = searchInput.value?.value.length ?? 0
  searchInput.value?.setSelectionRange(end, end)
}

function applyCurrentCommand() {
  const command = pluginCommand.value
  if (!command) return
  const draft = pluginCommandDraft.value.trim()
  void applyCommandSuggestion(pluginCommandReady.value && draft ? draft : `${command.keyword} `)
}

function sourceTone(type: SearchResult['type']) {
  if (type === 'clipboard') return 'text-[var(--warning)]'
  if (type === 'workflow') return 'text-[var(--success)]'
  if (type === 'file') return 'text-[var(--info)]'
  return 'text-[var(--muted)]'
}

function onCommandParamEnter(event: KeyboardEvent) {
  if (isComposingKeyboardEvent(event)) return
  event.preventDefault()
  applyCurrentCommand()
}

function triggerResultAction(result: SearchResult, action?: PreviewAction) {
  if (!action) return
  launcher.select(result.id)
  void launcher.triggerAction(action)
}

async function hideLauncher() {
  launcher.clearTransientState()
  try {
    await Window.SetAlwaysOnTop(false)
    await Window.Hide()
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

function onKeydown(event: KeyboardEvent) {
  const action = resolveLauncherKeyAction(
    event,
    searchInput.value,
    (selector) => document.querySelector(selector),
  )
  if (action === 'ignore') {
    return
  }
  if (action === 'escape') {
    event.preventDefault()
    void hideLauncher()
    return
  }
  if (action === 'down') {
    event.preventDefault()
    launcher.moveSelection(1)
  } else if (action === 'up') {
    event.preventDefault()
    launcher.moveSelection(-1)
  } else if (action === 'enter') {
    event.preventDefault()
    if (pluginCommand.value) {
      applyCurrentCommand()
    } else {
      launcher.runPrimaryAction()
    }
  }
}

function onVisibilityChange() {
  if (document.hidden) {
    launcher.clearTransientState()
  }
}

async function loadSelectedPreviewImage(result: SearchResult | null) {
  const seq = ++previewImageSeq
  previewImageUrl.value = ''
  previewImageLoading.value = false
  if (!result || result.preview.kind !== 'image') {
    return
  }
  const payload = isRecord(result.payload) ? result.payload : null
  const qrText = typeof payload?.qrText === 'string' ? payload.qrText : ''
  if (qrText) {
    const { qrTextToDataUrl } = await import('./qrPreview')
    if (seq !== previewImageSeq || selected.value?.id !== result.id) {
      return
    }
    previewImageUrl.value = qrTextToDataUrl(qrText)
    return
  }
  const captureId = typeof payload?.captureId === 'string'
    ? payload.captureId
    : payload?.source === 'capture_history' && typeof payload?.sourceId === 'string'
      ? payload.sourceId
      : ''
  const clipboardId = typeof payload?.clipboardId === 'string'
    ? payload.clipboardId
    : payload?.source === 'clipboard_history' && typeof payload?.sourceId === 'string'
      ? payload.sourceId
      : ''
  if (!captureId && !clipboardId) {
    return
  }
  previewImageLoading.value = true
  try {
    const dataUrl = captureId
      ? await (await import('../../services/captureApi')).getCaptureThumbnailDataURL(captureId)
      : await (await import('../../services/clipboardApi')).getClipboardThumbnailDataURL(clipboardId)
    if (seq !== previewImageSeq || selected.value?.id !== result.id) {
      return
    }
    previewImageUrl.value = dataUrl
  } catch {
    if (seq === previewImageSeq) {
      previewImageUrl.value = ''
    }
  } finally {
    if (seq === previewImageSeq) {
      previewImageLoading.value = false
    }
  }
}

function focusLauncher(event?: Event) {
  if (event instanceof CustomEvent && event.detail?.reset) {
    launcher.reset()
  } else {
    launcher.clearTransientState()
  }
  void resizePalette(launcher.isExpanded)
  searchInput.value?.focus()
  if (!event || !(event instanceof CustomEvent) || event.detail?.selectAll !== false) {
    searchInput.value?.select()
  }
}

function closeExtraMenu(restoreFocus = false) {
  if (!extraMenuOpen.value) return
  extraMenuOpen.value = false
  if (restoreFocus) {
    extraMenuWrapRef.value?.querySelector<HTMLButtonElement>('button')?.focus()
  }
}

function toggleExtraMenu() {
  if (extraMenuOpen.value) {
    closeExtraMenu(true)
    return
  }
  extraMenuOpen.value = true
  void nextTick(() => {
    const first = extraMenuRef.value?.querySelector<HTMLElement>('[role="menuitem"]')
    first?.focus()
  })
}

function handleExtraMenuKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    closeExtraMenu(true)
    return
  }
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    const items = Array.from(extraMenuRef.value?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])
    if (items.length === 0) return
    const currentIndex = items.findIndex((el) => el === document.activeElement)
    const delta = event.key === 'ArrowDown' ? 1 : -1
    const nextIndex = currentIndex < 0 ? 0 : (currentIndex + delta + items.length) % items.length
    items[nextIndex]?.focus()
  }
}

function handleExtraMenuPointerDown(event: PointerEvent) {
  if (!extraMenuOpen.value) return
  const target = event.target as Node | null
  if (target && extraMenuWrapRef.value?.contains(target)) {
    return
  }
  closeExtraMenu(false)
}

function selectExtraAction(action: PreviewAction) {
  closeExtraMenu(false)
  void launcher.triggerAction(action)
}

onMounted(() => {
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('pointerdown', handleExtraMenuPointerDown)
  window.addEventListener('fancun:focus-launcher', focusLauncher)
  document.addEventListener('visibilitychange', onVisibilityChange)
  focusLauncher()
})
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('pointerdown', handleExtraMenuPointerDown)
  window.removeEventListener('fancun:focus-launcher', focusLauncher)
  document.removeEventListener('visibilitychange', onVisibilityChange)
})

watch(
  () => launcher.isExpanded,
  (expanded) => {
    void resizePalette(expanded)
  },
)

watch(
  () => launcher.selectedId,
  () => {
    void nextTick(() => {
      const container = resultsPaneRef.value
      const activeRow = container?.querySelector('.result-row.is-selected')
      if (activeRow && typeof (activeRow as HTMLElement).scrollIntoView === 'function') {
        ;(activeRow as HTMLElement).scrollIntoView({ block: 'nearest' })
      }
    })
  },
)

watch(
  () => selected.value?.id,
  () => {
    commandParamDrafts.value = {}
    extraMenuOpen.value = false
    void loadSelectedPreviewImage(selected.value)
  },
  { immediate: true },
)
</script>

<template>
  <main class="launcher-surface min-h-screen text-[var(--foreground)]">
    <div class="app-frame">
      <section
        class="launcher-shell palette-shell"
        :class="{ 'is-collapsed': !launcher.isExpanded }"
        aria-label="Fancun launcher"
      >
        <div class="search-row">
          <Search :size="19" class="text-[var(--muted)]" />
          <input
            ref="searchInput"
            :value="launcher.query"
            class="search-input"
            spellcheck="false"
            placeholder="搜索，或输入命令：jsondiff / hosts / clip token / wf ..."
            @input="launcher.setQuery(($event.target as HTMLInputElement).value)"
          />
          <kbd>Alt Q</kbd>
        </div>

        <div v-if="launcher.isExpanded" class="palette-results" aria-label="搜索结果">
          <section ref="resultsPaneRef" class="results-pane">
            <div class="pane-title">
              <span>搜索结果</span>
              <small class="result-count-pill">{{ launcher.isSearching ? '搜索中...' : launcher.results.length }}</small>
            </div>

            <div
              v-for="result in launcher.results"
              :key="result.id"
              class="result-row"
              :class="{ 'is-selected': result.id === launcher.selectedId }"
              role="button"
              tabindex="-1"
              @click="launcher.select(result.id)"
              @dblclick="triggerResultAction(result, result.actions[0])"
              @keydown.enter.stop.prevent="triggerResultAction(result, result.actions[0])"
            >
              <span class="result-icon" :class="sourceTone(result.type)">
                <img
                  v-if="usableIconAsset(result)"
                  class="shell-file-icon"
                  :src="usableIconAsset(result)!.url"
                  alt=""
                  @error="markIconAssetFailed(usableIconAsset(result)!.cacheKey)"
                />
                <component v-else :is="resultIcon(result.type, result.icon)" :size="18" />
              </span>
              <span class="result-main">
                <span class="result-title">{{ result.title }}</span>
                <span class="result-subtitle">{{ result.subtitle }}</span>
              </span>
            </div>

            <div v-if="!launcher.results.length && launcher.isSearching" class="tool-loading-state">
              <Search :size="20" />
              <span>正在搜索线索...</span>
            </div>
            <div v-else-if="!launcher.results.length" class="empty-state">
              <Database :size="22" />
              <span>没有找到匹配线索</span>
            </div>
          </section>

          <aside
            v-if="selected && preview"
            class="preview-pane palette-preview"
            :class="{ 'is-file-preview': selected.type === 'file', 'is-command-preview': Boolean(pluginCommand) }"
            aria-label="结果预览"
          >
            <section class="preview-summary" aria-label="结果摘要">
              <header class="preview-header">
                <span class="preview-file-icon" :class="sourceTone(selected.type)">
                  <img
                    v-if="usableIconAsset(selected)"
                    class="shell-file-icon is-preview"
                    :src="usableIconAsset(selected)!.url"
                    alt=""
                    @error="markIconAssetFailed(usableIconAsset(selected)!.cacheKey)"
                  />
                  <component v-else :is="resultIcon(selected.type, selected.icon)" :size="selected.type === 'file' ? 30 : 24" />
                </span>
                <div class="preview-heading">
                  <h1>{{ preview.title || selected.title }}</h1>
                  <p
                    v-if="selected.type !== 'file' && (preview.subtitle || selected.subtitle)"
                    class="preview-sub"
                  >
                    {{ preview.subtitle || selected.subtitle }}
                  </p>
                  <p v-if="selected.type === 'file' && preview.text" class="preview-path" :title="preview.text">
                    {{ preview.text }}
                  </p>
                </div>
              </header>
            </section>

            <section class="preview-details" aria-label="结果属性">
              <div v-if="preview.kind === 'image'" class="preview-image">
                <img
                  v-if="previewImageUrl"
                  class="max-h-[92px] max-w-full rounded object-contain"
                  :src="previewImageUrl"
                  :alt="preview.title || selected.title"
                />
                <span v-else-if="previewImageLoading">正在加载预览图...</span>
                <template v-else>
                  <Database :size="24" />
                  <span>{{ preview.imageHint || '图片预览' }}</span>
                </template>
              </div>

              <pre
                v-if="selected.type !== 'file' && preview.kind !== 'image' && preview.text"
                class="preview-text"
              >{{ preview.text }}</pre>

              <div v-if="pluginCommand" class="command-builder" aria-label="插件命令参数">
                <div class="command-builder-head">
                  <span>
                    <ListChecks :size="15" />
                    <code>{{ pluginCommand.schema.usage }}</code>
                  </span>
                  <FancunButton size="sm" :variant="pluginCommandReady ? 'primary' : 'secondary'" @click="applyCurrentCommand">
                    <CornerDownLeft :size="14" />
                    {{ pluginCommandReady ? '填入命令' : '填入前缀' }}
                  </FancunButton>
                </div>

                <div v-if="pluginCommandParams.length" class="command-param-list">
                  <label v-for="param in pluginCommandParams" :key="param.name" class="command-param">
                    <span>
                      {{ param.label || param.name }}
                      <em>{{ param.required ? '必填' : '可选' }}</em>
                    </span>
                    <input
                      :value="paramValue(param)"
                      :data-command-param="param.name"
                      :placeholder="param.placeholder"
                      spellcheck="false"
                      @input="updateParam(param, ($event.target as HTMLInputElement).value)"
                      @keydown.enter="onCommandParamEnter"
                    />
                  </label>
                </div>

                <div class="command-preview" data-command-preview :title="pluginCommandDraft || pluginCommand.keyword">
                  <span>命令</span>
                  <code>{{ pluginCommandDraft || pluginCommand.keyword }}</code>
                </div>

                <div v-if="pluginCommandExamples.length" class="command-examples">
                  <button
                    v-for="example in pluginCommandExamples"
                    :key="example"
                    type="button"
                    @click="applyCommandSuggestion(example)"
                  >
                    <CornerDownLeft :size="13" />
                    <code>{{ example }}</code>
                  </button>
                </div>
              </div>

              <div v-if="preview.meta?.length" class="meta-grid palette-meta">
                <div v-for="item in preview.meta.slice(0, 3)" :key="`${item.label}-${item.value}`" class="meta-item">
                  <component :is="metaIcon(item.label)" :size="18" aria-hidden="true" />
                  <span>{{ item.label }}</span>
                  <strong>{{ item.value }}</strong>
                </div>
              </div>

              <div v-if="preview.evidence?.length" class="evidence-list palette-evidence">
                <div v-for="item in preview.evidence.slice(0, 2)" :key="`${item.label}-${item.value}`" class="evidence-item">
                  <FileText :size="14" />
                  <span>{{ item.label }}</span>
                  <strong>{{ item.value }}</strong>
                </div>
              </div>
            </section>
          </aside>

          <aside v-else class="preview-pane palette-preview" aria-label="结果预览">
            <div class="tool-empty-state">
              <Search :size="22" />
              <span>{{ launcher.isSearching ? '正在检索结果...' : '输入关键词或选择左侧结果查看预览' }}</span>
              <small v-if="!launcher.isSearching">支持文件、应用、剪贴板、截图、工作流与内置命令</small>
            </div>
          </aside>
        </div>

        <footer v-if="launcher.isExpanded || launcher.lastAction" class="status-strip palette-status-strip">
          <div class="palette-status-left">
            <span>搜索耗时 {{ launcher.elapsedMs }} 毫秒</span>
            <span v-if="selected && !launcher.lastAction" class="status-sep">|</span>
            <span v-if="selected && !launcher.lastAction">按 Enter {{ selected.actions[0]?.label ?? '打开' }}</span>
            <span
              v-if="launcher.lastAction"
              class="inline-feedback"
              :class="{
                'is-confirmation': launcher.lastAction.requiresConfirmation,
                'is-danger': !launcher.lastAction.ok && !launcher.lastAction.requiresConfirmation,
              }"
            >
              {{ launcher.lastAction.message }}
            </span>
          </div>
          <div v-if="selected && (!launcher.lastAction || launcher.lastAction.requiresConfirmation)" class="palette-action-row">
            <template v-for="action in primaryActions.slice(1)" :key="action.id">
              <FancunButton variant="secondary" size="sm" @click="launcher.triggerAction(action)">
                {{ action.label }}
              </FancunButton>
            </template>
            <FancunButton
              v-if="primaryActions[0]"
              variant="primary"
              size="sm"
              @click="launcher.triggerAction(primaryActions[0])"
            >
              {{ primaryActions[0].label }}
            </FancunButton>
            <div v-if="extraActions.length" ref="extraMenuWrapRef" class="action-menu-anchor">
              <FancunButton
                size="sm"
                variant="secondary"
                aria-label="更多操作"
                title="更多操作"
                :aria-expanded="extraMenuOpen"
                aria-haspopup="menu"
                @click="toggleExtraMenu"
              >
                <MoreHorizontal :size="15" />
              </FancunButton>
              <div
                v-if="extraMenuOpen"
                ref="extraMenuRef"
                class="action-menu action-menu-popover"
                role="menu"
                data-state="open"
                @keydown="handleExtraMenuKeydown"
              >
                <button
                  v-for="action in extraActions"
                  :key="action.id"
                  type="button"
                  role="menuitem"
                  class="action-menu-item"
                  @click="selectExtraAction(action)"
                >
                  <component :is="actionIcon(action)" :size="15" />
                  <span>{{ action.label }}</span>
                </button>
              </div>
            </div>
          </div>
        </footer>
      </section>
    </div>
  </main>
</template>
