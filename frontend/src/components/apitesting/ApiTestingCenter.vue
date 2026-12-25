<script setup lang="ts">
import '../../styles/views/api-testing.css'
import { Columns2, Eye, Globe2, MoreHorizontal, Play, Rows2, Save, Send, Settings2, TestTube2, X } from '@lucide/vue'
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref } from 'vue'
import FancunButton from '../ui/FancunButton.vue'
import { useAPITestingStore } from '../../stores/apiTesting'
import { useAppShellStore } from '../../stores/appShell'
import ApiRequestEditor from './ApiRequestEditor.vue'
import ApiRequestList from './ApiRequestList.vue'
import ApiRequestTabs from './ApiRequestTabs.vue'
import ApiResponsePanel from './ApiResponsePanel.vue'
import ApiContextMenu from './ApiContextMenu.vue'

const ApiEnvironmentPanel = defineAsyncComponent(() => import('./ApiEnvironmentPanel.vue'))
const ApiGitPanel = defineAsyncComponent(() => import('./ApiGitPanel.vue'))
const ApiRunnerModal = defineAsyncComponent(() => import('./ApiRunnerModal.vue'))
const ApiCodeModal = defineAsyncComponent(() => import('./ApiCodeModal.vue'))

const STORAGE_SIDEBAR_W = 'fancun:api:sidebarWidth'
const STORAGE_SPLIT_RATIO = 'fancun:api:splitRatio'
const STORAGE_SPLIT_DIR = 'fancun:api:splitDir'

const appShell = useAppShellStore()
const apiTesting = useAPITestingStore()
const gitPanelOpen = ref(false)
const varPeekOpen = ref(false)
const splitDir = ref<'horizontal' | 'vertical'>(readStorage(STORAGE_SPLIT_DIR) === 'vertical' ? 'vertical' : 'horizontal')
const sidebarWidth = ref(clampNumber(Number(readStorage(STORAGE_SIDEBAR_W)) || 256, 200, 420))
const splitRatio = ref(clampNumber(Number(readStorage(STORAGE_SPLIT_RATIO)) || 53, 30, 72))
const gridRef = ref<HTMLElement | null>(null)
const workspaceRef = ref<HTMLElement | null>(null)
const draggingKind = ref<'' | 'sidebar' | 'split'>('')

const commandMenu = ref({ open: false, x: 0, y: 0 })
const commandItems = computed(() => [
  { id: 'runner', label: '批量运行集合', disabled: !apiTesting.draftCollection },
  { id: 'environment', label: '环境管理' },
  { id: 'export', label: '导出集合 JSON', disabled: !apiTesting.draftCollection },
  { id: 'git', label: 'Git 同步' },
  { id: 'save', label: apiTesting.isSaving ? '保存中' : '保存集合', disabled: !apiTesting.draftCollection || apiTesting.isSaving },
  { id: 'launcher', label: '返回启动器' },
])

const effectiveVarsList = computed(() => {
  const rows: Array<{ name: string; value: string; source: '环境' | '集合'; secret?: boolean; overridden?: boolean }> = []
  const envNames = new Set((apiTesting.selectedEnvironment?.variables ?? []).filter((v) => v.enabled && v.name.trim()).map((v) => v.name.trim()))
  for (const v of apiTesting.selectedEnvironment?.variables ?? []) {
    if (!v.enabled || !v.name.trim()) continue
    rows.push({ name: v.name.trim(), value: v.value, source: '环境', secret: v.secret })
  }
  for (const v of apiTesting.draftCollection?.variables ?? []) {
    if (!v.enabled || !v.name.trim()) continue
    rows.push({ name: v.name.trim(), value: v.value, source: '集合', secret: v.secret, overridden: envNames.has(v.name.trim()) })
  }
  return rows
})

const workspaceStyle = computed(() => ({
  gridTemplateColumns: `${sidebarWidth.value}px 1px minmax(0, 1fr)`,
}))

const editorGridStyle = computed(() =>
  splitDir.value === 'vertical'
    ? { gridTemplateRows: `minmax(180px, ${splitRatio.value}fr) 1px minmax(180px, ${100 - splitRatio.value}fr)`, gridTemplateColumns: '1fr' }
    : { gridTemplateColumns: `minmax(340px, ${splitRatio.value}fr) 1px minmax(320px, ${100 - splitRatio.value}fr)`, gridTemplateRows: '1fr' },
)

function readStorage(key: string): string {
  try {
    return window.localStorage?.getItem(key) || ''
  } catch {
    return ''
  }
}

function writeStorage(key: string, val: string) {
  try {
    window.localStorage?.setItem(key, val)
  } catch {
    // ignore storage errors
  }
}

function clampNumber(val: number, min: number, max: number) {
  return Math.max(min, Math.min(max, val))
}

function toggleSplitDir() {
  splitDir.value = splitDir.value === 'horizontal' ? 'vertical' : 'horizontal'
  writeStorage(STORAGE_SPLIT_DIR, splitDir.value)
}

function startResize(kind: 'sidebar' | 'split', event: PointerEvent) {
  event.preventDefault()
  draggingKind.value = kind
  window.addEventListener('pointermove', onPointerMove)
  window.addEventListener('pointerup', stopResize)
}

function onPointerMove(event: PointerEvent) {
  if (draggingKind.value === 'sidebar' && workspaceRef.value) {
    const rect = workspaceRef.value.getBoundingClientRect()
    const next = clampNumber(Math.round(event.clientX - rect.left), 200, 420)
    sidebarWidth.value = next
    writeStorage(STORAGE_SIDEBAR_W, String(next))
  } else if (draggingKind.value === 'split' && gridRef.value) {
    const rect = gridRef.value.getBoundingClientRect()
    const ratio =
      splitDir.value === 'vertical'
        ? ((event.clientY - rect.top) / Math.max(1, rect.height)) * 100
        : ((event.clientX - rect.left) / Math.max(1, rect.width)) * 100
    const next = clampNumber(Math.round(ratio), 30, 72)
    splitRatio.value = next
    writeStorage(STORAGE_SPLIT_RATIO, String(next))
  }
}

function stopResize() {
  draggingKind.value = ''
  window.removeEventListener('pointermove', onPointerMove)
  window.removeEventListener('pointerup', stopResize)
}

onMounted(() => {
  if (!apiTesting.status) {
    void apiTesting.load()
  }
  window.addEventListener('keydown', onWindowKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown)
  stopResize()
})

function onWindowKeydown(event: KeyboardEvent) {
  if (
    apiTesting.isEnvironmentPanelOpen
    || apiTesting.isRunnerOpen
    || apiTesting.isCodeModalOpen
    || gitPanelOpen.value
    || (typeof document !== 'undefined' && Boolean(document.querySelector('[role="dialog"][aria-modal="true"]')))
  ) {
    return
  }
  const mod = event.ctrlKey || event.metaKey
  if (!mod) {
    if (event.key === 'Escape' && varPeekOpen.value) {
      varPeekOpen.value = false
    }
    return
  }
  const key = event.key.toLowerCase()
  if (key === 's') {
    event.preventDefault()
    void apiTesting.saveCollection()
    return
  }
  if (event.key === 'Enter') {
    event.preventDefault()
    void apiTesting.runSelectedRequest()
    return
  }
  if (key === 'k') {
    event.preventDefault()
    const el = document.querySelector<HTMLInputElement>('[data-api-sidebar-search]')
    el?.focus()
    el?.select()
    return
  }
  if (key === 'l') {
    event.preventDefault()
    const el = document.querySelector<HTMLInputElement>('[data-api-url-input]')
    el?.focus()
    el?.select()
    return
  }
  if (key === 'w' && apiTesting.selectedRequestId) {
    event.preventDefault()
    apiTesting.closeRequestTab(apiTesting.selectedRequestId)
  }
}

function openCommandMenu(event: MouseEvent) {
  commandMenu.value = {
    open: true,
    x: Math.min(event.clientX, window.innerWidth - 210),
    y: Math.min(event.clientY, window.innerHeight - 240),
  }
}

function selectCommand(action: string) {
  commandMenu.value.open = false
  if (action === 'runner') apiTesting.openRunner('')
  if (action === 'environment') apiTesting.openEnvironmentPanel()
  if (action === 'export') void apiTesting.exportCurrentCollection()
  if (action === 'git') gitPanelOpen.value = true
  if (action === 'save') void apiTesting.saveCollection()
  if (action === 'launcher') appShell.openLauncher()
}
</script>

<template>
  <main class="min-h-screen bg-[var(--background)] text-[var(--foreground)]">
    <div class="app-frame">
      <section class="launcher-shell api-testing-shell" :class="{ 'is-dragging': Boolean(draggingKind), 'is-dragging-row': draggingKind === 'split' && splitDir === 'vertical' }" aria-label="API 测试">
        <header class="api-workbench-header">
          <div class="api-brand-lockup">
            <div class="brand-mark" aria-hidden="true"><Send :size="15" /></div>
            <span class="api-brand-title">API 测试</span>
            <span class="api-header-divider" />
            <select
              v-if="apiTesting.collections.length"
              class="api-header-col-select"
              aria-label="切换集合"
              :value="apiTesting.selectedCollectionId"
              @change="apiTesting.selectCollection(($event.target as HTMLSelectElement).value)"
            >
              <option v-for="col in apiTesting.collections" :key="col.id" :value="col.id">{{ col.name }}</option>
            </select>
          </div>

          <div class="api-header-controls">
            <div class="api-env-group">
              <div class="api-joined-pill">
                <label class="api-env-selector">
                  <Globe2 :size="13" />
                  <select :value="apiTesting.selectedEnvironmentId" @change="apiTesting.selectEnvironment(($event.target as HTMLSelectElement).value)">
                    <option v-for="environment in apiTesting.draftCollection?.environments ?? []" :key="environment.id" :value="environment.id">
                      {{ environment.name }}
                    </option>
                  </select>
                </label>
                <button
                  type="button"
                  class="api-joined-btn"
                  :class="{ 'is-active': varPeekOpen }"
                  title="速览与快速编辑当前变量"
                  aria-label="速览环境变量"
                  @click="varPeekOpen = !varPeekOpen"
                >
                  <Eye :size="14" />
                </button>
              </div>

              <div v-if="varPeekOpen" class="api-peek-backdrop" @click="varPeekOpen = false" />
              <div v-if="varPeekOpen" class="api-var-peek" role="region" aria-label="当前变量速览">
                <header class="api-var-peek-head">
                  <div>
                    <strong>变量速览</strong>
                    <small>{{ apiTesting.selectedEnvironment?.name || '集合变量' }} · {{ effectiveVarsList.length }} 项</small>
                  </div>
                  <div class="flex items-center gap-1">
                    <FancunButton size="sm" variant="ghost" @click="varPeekOpen = false; apiTesting.openEnvironmentPanel()">
                      <Settings2 :size="13" />
                      管理
                    </FancunButton>
                    <FancunButton size="icon" variant="ghost" aria-label="关闭速览" @click="varPeekOpen = false">
                      <X :size="14" />
                    </FancunButton>
                  </div>
                </header>
                <div class="api-var-peek-list">
                  <div v-for="row in effectiveVarsList" :key="`${row.source}:${row.name}`" class="api-var-peek-row" :class="{ 'is-overridden': row.overridden }">
                    <div class="api-var-peek-name">
                      <code>{{ row.name }}</code>
                      <small>{{ row.source }}</small>
                    </div>
                    <input
                      class="api-cell-input"
                      :type="row.secret ? 'password' : 'text'"
                      :value="row.value"
                      :disabled="row.overridden"
                      @change="apiTesting.setInlineVariable(row.name, ($event.target as HTMLInputElement).value, row.source === '集合' ? 'collection' : 'environment')"
                    />
                  </div>
                  <div v-if="!effectiveVarsList.length" class="api-empty-row">当前环境暂无变量</div>
                </div>
              </div>
            </div>

            <button
              type="button"
              class="api-toolbar-btn"
              :disabled="!apiTesting.draftCollection"
              title="顺序执行集合并串联后置变量"
              @click="apiTesting.openRunner('')"
            >
              <Play :size="12" />
              <span>运行集合</span>
            </button>

            <button
              type="button"
              class="api-toolbar-btn"
              :class="{ 'is-accent': apiTesting.isDirty }"
              :disabled="!apiTesting.draftCollection || apiTesting.isSaving || !apiTesting.isDirty"
              title="保存集合 (Ctrl+S)"
              @click="apiTesting.saveCollection()"
            >
              <Save :size="12" />
              <span>{{ apiTesting.isSaving ? '保存中' : apiTesting.isDirty ? '保存' : '已保存' }}</span>
            </button>

            <button
              type="button"
              class="api-toolbar-icon"
              :title="splitDir === 'horizontal' ? '切换为上下分栏' : '切换为左右分栏'"
              aria-label="切换分栏方向"
              @click="toggleSplitDir"
            >
              <Rows2 v-if="splitDir === 'horizontal'" :size="14" />
              <Columns2 v-else :size="14" />
            </button>

            <button type="button" class="api-toolbar-icon" aria-label="更多命令" @click="openCommandMenu">
              <MoreHorizontal :size="15" />
            </button>
          </div>
        </header>

        <div ref="workspaceRef" class="api-testing-workspace" :style="workspaceStyle">
          <ApiRequestList />
          <div class="api-splitter is-vertical-bar" title="拖动调整侧栏宽度" @pointerdown="startResize('sidebar', $event)" />
          <section class="api-main-workbench" aria-label="请求工作台">
            <ApiRequestTabs />
            <div ref="gridRef" class="api-editor-response-grid" :class="`is-${splitDir}`" :style="editorGridStyle">
              <ApiRequestEditor />
              <div
                class="api-splitter"
                :class="splitDir === 'vertical' ? 'is-horizontal-bar' : 'is-vertical-bar'"
                title="拖动调整比例"
                @pointerdown="startResize('split', $event)"
              />
              <ApiResponsePanel />
            </div>
          </section>
        </div>

        <footer class="status-strip">
          <span>
            <TestTube2 :size="13" />
            {{ apiTesting.enabledAssertionCount }} 条断言
          </span>
          <span
            v-if="apiTesting.feedback"
            class="inline-feedback"
            :class="{ 'is-danger': apiTesting.feedbackTone === 'danger' }"
          >{{ apiTesting.feedback }}</span>
          <span v-else-if="apiTesting.isSaving">正在保存...</span>
          <span v-else-if="apiTesting.isDirty" class="api-status-dirty">● 有未保存修改</span>
          <span v-else class="api-status-muted">就绪</span>
          <span class="api-status-hints">Ctrl+Enter 发送 · Ctrl+S 保存 · Ctrl+K 搜接口 · Ctrl+L 改地址</span>
          <span v-if="apiTesting.status?.path" class="api-status-file" :title="apiTesting.status.path">{{ apiTesting.status.path.split(/[\\/]/).pop() }}</span>
        </footer>

        <ApiContextMenu
          :open="commandMenu.open"
          :x="commandMenu.x"
          :y="commandMenu.y"
          :items="commandItems"
          @close="commandMenu.open = false"
          @select="selectCommand"
        />
        <ApiEnvironmentPanel v-if="apiTesting.isEnvironmentPanelOpen" />
        <ApiRunnerModal v-if="apiTesting.isRunnerOpen" />
        <ApiCodeModal v-if="apiTesting.isCodeModalOpen" />
        <ApiGitPanel v-if="gitPanelOpen" :open="gitPanelOpen" @close="gitPanelOpen = false" />
      </section>
    </div>
  </main>
</template>
