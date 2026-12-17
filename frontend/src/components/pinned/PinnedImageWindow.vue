<script setup lang="ts">
import '../../styles/views/pinned-image.css'
import { Copy, FileText, Maximize2, Minus, Pin, Plus, ScanLine, X } from '@lucide/vue'
import { Clipboard, Window } from '@wailsio/runtime'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { closePinnedImage, getPinnedImage } from '../../services/pinnedImageApi'
import { createOCRSelection } from '../../lib/ocrSelection'
import type { OCRResult, PinnedImage } from '../../types/fancun'

const OCRImageOverlay = defineAsyncComponent(() => import('../ocr/OCRImageOverlay.vue'))

const props = defineProps<{
  pinId: string
  warm?: boolean
}>()

const activePinId = ref(props.pinId)
const surfaceRef = ref<HTMLElement | null>(null)
const contextMenuRef = ref<HTMLElement | null>(null)
const image = ref<PinnedImage | null>(null)
const zoom = ref(1)
const shadowEnabled = ref(false)
const feedback = ref('')
const ocrResult = ref<OCRResult | null>(null)
const isRecognizingOCR = ref(false)
const isLoading = ref(true)
const contextMenu = ref({ visible: false, x: 0, y: 0 })
const menuExpanded = ref(false)
const ocrSelection = createOCRSelection(ocrResult)
const ocrLines = ocrSelection.ocrLines
const selectedOCRLineCount = ocrSelection.selectedOCRLineCount
const isWarmWindow = computed(() => Boolean(props.warm))
const isZoomed = computed(() => zoom.value > 1)
const imageStyle = computed(() => {
  if (zoom.value > 1) {
    return {
      width: `${Math.round(contentSize.value.width * zoom.value)}px`,
      height: `${Math.round(contentSize.value.height * zoom.value)}px`,
      transform: 'none',
    }
  }
  return {
    transform: `scale(${zoom.value})`,
  }
})

const contentSize = computed(() => {
  const current = image.value
  const windowWidth = Math.max(1, Number(current?.windowWidth || current?.width || 1))
  const windowHeight = Math.max(1, Number(current?.windowHeight || current?.height || 1))
  return {
    width: windowWidth,
    height: windowHeight,
  }
})

const contentStyle = computed(() => ({
  '--pin-content-width': `${contentSize.value.width}px`,
  '--pin-content-height': `${contentSize.value.height}px`,
}))

const ocrMaxHeight = computed(() => Math.max(120, contentSize.value.height))

const ocrStatusText = computed(() => {
  if (!ocrResult.value) return ''
  if (!ocrResult.value.ok) return ocrResult.value.error || 'OCR 不可用'
  if (!ocrLines.value.length) return ocrResult.value.text ? '1 段文字' : '未识别到文字'
  return `${ocrLines.value.length} 行 · 已选 ${selectedOCRLineCount.value}`
})

const copySourceLabel = computed(() => {
  const current = image.value
  if (!current) return '复制'
  if (current.text) return '复制文本'
  if (current.canCopy) return '复制图片'
  if (current.imagePath) return '复制图片路径'
  return '复制'
})

const contextActions = computed(() => {
  const current = image.value
  return [
    {
      id: 'copy-source',
      label: copySourceLabel.value,
      icon: Copy,
      disabled: !current || (!current.canCopy && !current.imagePath),
      run: copySource,
    },
    {
      id: 'ocr',
      label: isRecognizingOCR.value ? 'OCR 中' : 'OCR 文字识别',
      icon: FileText,
      disabled: !current?.canOcr || isRecognizingOCR.value,
      run: recognizeOCR,
    },
    {
      id: 'copy-selected-ocr',
      label: '复制选中 OCR',
      icon: Copy,
      disabled: !selectedOCRLineCount.value,
      run: copySelectedOCRText,
    },
    {
      id: 'copy-full-ocr',
      label: '复制 OCR 全文',
      icon: Copy,
      disabled: !ocrResult.value?.text,
      run: copyFullOCRText,
    },
    {
      id: 'zoom-in',
      label: '放大',
      icon: Plus,
      disabled: zoom.value >= 3,
      run: () => zoomBy(0.1),
    },
    {
      id: 'zoom-out',
      label: '缩小',
      icon: Minus,
      disabled: zoom.value <= 0.25,
      run: () => zoomBy(-0.1),
    },
    {
      id: 'reset-zoom',
      label: '原始比例',
      icon: Maximize2,
      disabled: zoom.value === 1,
      run: resetZoom,
    },
    {
      id: 'shadow',
      label: shadowEnabled.value ? '关闭阴影' : '打开阴影',
      icon: ScanLine,
      disabled: !current,
      run: toggleShadow,
    },
    {
      id: 'close',
      label: '关闭贴图',
      icon: X,
      disabled: false,
      run: closeWindow,
    },
  ]
})

onMounted(async () => {
  document.documentElement.classList.add('pinned-image-document')
  if (isWarmWindow.value) {
    await prepareWarmWindow()
    return
  }
  document.addEventListener('keydown', handleKeyDown, true)
  void prepareWindow()
  try {
    await loadPinnedImage(activePinId.value)
  } finally {
    isLoading.value = false
  }
  focusSurface()
})

onBeforeUnmount(() => {
  document.documentElement.classList.remove('pinned-image-document')
  document.removeEventListener('keydown', handleKeyDown, true)
})

async function loadPinnedImage(pinId: string) {
  isLoading.value = true
  activePinId.value = pinId
  ocrResult.value = null
  ocrSelection.clearOCRLineSelection()
  contextMenu.value = { visible: false, x: 0, y: 0 }
  menuExpanded.value = false
  try {
    image.value = await getPinnedImage(pinId)
    if (image.value?.windowWidth && image.value.windowHeight) {
      try {
        await Window.SetSize(image.value.windowWidth, image.value.windowHeight)
      } catch {
        // Runtime calls are unavailable in browser-only dev mode.
      }
    }
  } catch {
    image.value = null
    showFeedback('贴图加载失败')
  } finally {
    isLoading.value = false
  }
}

async function prepareWindow() {
  try {
    await Promise.all([
      Window.SetFrameless(true),
      Window.SetAlwaysOnTop(true),
      Window.SetBackgroundColour(0, 0, 0, 0),
    ])
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

async function prepareWarmWindow() {
  try {
    await Promise.all([
      Window.SetFrameless(true),
      Window.SetResizable(false),
      Window.SetAlwaysOnTop(false),
      Window.SetSize(1, 1),
      Window.SetBackgroundColour(0, 0, 0, 0),
    ])
    await Window.Hide()
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

async function copySource() {
  const current = image.value
  if (!current) return
  if (current.text) {
    try {
      await Clipboard.SetText(current.text)
      showFeedback('文本已复制')
    } catch {
      showFeedback('复制失败')
    }
    return
  }
  if (current.source === 'clipboard' && current.sourceId) {
    const { copyClipboardImage } = await import('../../services/clipboardApi')
    const result = await copyClipboardImage(current.sourceId)
    showFeedback(result.ok ? '图片已复制' : result.message || '复制失败')
    return
  }
  if (current.imagePath) {
    try {
      await Clipboard.SetText(current.imagePath)
      showFeedback('路径已复制')
    } catch {
      showFeedback('复制失败')
    }
  }
}

async function recognizeOCR() {
  const current = image.value
  if (!current?.canOcr || !current.sourceId || isRecognizingOCR.value) return
  isRecognizingOCR.value = true
  try {
    const { recognizePinnedCaptureOCR, recognizePinnedClipboardImageOCR } = await import('../../services/ocrApi')
    const result =
      current.source === 'capture'
        ? await recognizePinnedCaptureOCR(current.sourceId)
        : current.source === 'clipboard'
          ? await recognizePinnedClipboardImageOCR(current.sourceId)
          : null
    if (!result) {
      showFeedback('当前贴图不支持 OCR')
      return
    }
    ocrResult.value = result
    ocrSelection.clearOCRLineSelection()
    showFeedback(result.ok ? (result.text ? `OCR 已完成 · ${ocrProviderLabel(result.provider)}` : '未识别到文字') : result.error || 'OCR 不可用')
  } catch {
    showFeedback('OCR 识别失败')
  } finally {
    isRecognizingOCR.value = false
  }
}

function ocrProviderLabel(provider?: string) {
  return provider === 'rapidocr_onnxruntime' ? '本地 RapidOCR' : provider || 'OCR 服务'
}

async function copySelectedOCRText() {
  const text = ocrSelection.selectedOCRText.value
  if (!text) {
    showFeedback('先选择 OCR 行')
    return
  }
  try {
    await Clipboard.SetText(text)
    showFeedback('已复制选中文字')
  } catch {
    showFeedback('复制失败')
  }
}

async function copyFullOCRText() {
  const text = ocrResult.value?.text
  if (!text) {
    showFeedback('没有可复制的 OCR 文本')
    return
  }
  try {
    await Clipboard.SetText(text)
    showFeedback('OCR 文本已复制')
  } catch {
    showFeedback('复制失败')
  }
}

function zoomBy(delta: number) {
  zoom.value = clampZoom(zoom.value + delta)
}

function onWheel(event: WheelEvent) {
  event.preventDefault()
  zoom.value = clampZoom(zoom.value + (event.deltaY < 0 ? 0.08 : -0.08))
}

function resetZoom() {
  zoom.value = 1
}

function handleSurfacePointerDown(event: PointerEvent) {
  focusSurface()
  if (contextMenu.value.visible) {
    if (!isContextMenuTarget(event.target)) {
      closeContextMenu()
    }
  }
}

function isContextMenuTarget(target: EventTarget | null) {
  const element = target instanceof HTMLElement ? target : null
  return Boolean(element?.closest('.pinned-image-context-menu'))
}

function toggleShadow() {
  shadowEnabled.value = !shadowEnabled.value
}

function focusSurface() {
  window.setTimeout(() => {
    surfaceRef.value?.focus({ preventScroll: true })
  }, 0)
}

async function closeWindow() {
  await closePinnedImage(activePinId.value)
  try {
    await Window.Close()
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

function handleKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    if (contextMenu.value.visible) {
      closeContextMenu()
      return
    }
    void closeWindow()
    return
  }
  if (event.key === '0' && (event.ctrlKey || event.metaKey)) {
    event.preventDefault()
    resetZoom()
  }
  if ((event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)) && image.value) {
    event.preventDefault()
    void openContextMenuAt(Math.round(contentSize.value.width / 2), Math.round(contentSize.value.height / 2))
  }
}

function openContextMenu(event: MouseEvent) {
  event.preventDefault()
  event.stopPropagation()
  void openContextMenuAt(event.clientX, event.clientY)
}

async function openContextMenuAt(x: number, y: number) {
  const menuWidth = 190
  const menuHeight = Math.min(330, 34 * contextActions.value.length + 12)
  await expandWindowForContextMenu(x, y, menuWidth, menuHeight)
  const viewportWidth = Math.max(window.innerWidth, Math.ceil(x + menuWidth + 8))
  const viewportHeight = Math.max(window.innerHeight, Math.ceil(y + menuHeight + 8))
  contextMenu.value = {
    visible: true,
    x: Math.max(0, Math.min(x, viewportWidth - menuWidth - 4)),
    y: Math.max(0, Math.min(y, viewportHeight - menuHeight - 4)),
  }
  await nextTick()
  const firstEnabled = enabledMenuItems()[0]
  firstEnabled?.focus()
}

function enabledMenuItems(): HTMLButtonElement[] {
  if (!contextMenuRef.value) return []
  return Array.from(contextMenuRef.value.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:not(:disabled)'))
}

function handleContextMenuKeyDown(event: KeyboardEvent) {
  const items = enabledMenuItems()
  if (!items.length) return
  const currentIndex = items.findIndex((item) => item === document.activeElement)
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    event.stopPropagation()
    const nextIndex = currentIndex < 0 ? 0 : (currentIndex + 1) % items.length
    items[nextIndex]?.focus()
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    event.stopPropagation()
    const prevIndex = currentIndex <= 0 ? items.length - 1 : currentIndex - 1
    items[prevIndex]?.focus()
  } else if (event.key === 'Home') {
    event.preventDefault()
    event.stopPropagation()
    items[0]?.focus()
  } else if (event.key === 'End') {
    event.preventDefault()
    event.stopPropagation()
    items[items.length - 1]?.focus()
  } else if (event.key === 'Enter' || event.key === ' ') {
    if (document.activeElement instanceof HTMLButtonElement && items.includes(document.activeElement)) {
      event.preventDefault()
      event.stopPropagation()
      document.activeElement.click()
    }
  } else if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    closeContextMenu()
    focusSurface()
  }
}

async function expandWindowForContextMenu(x: number, y: number, menuWidth: number, menuHeight: number) {
  const current = image.value
  if (!current) return
  const baseWidth = Math.max(1, current.windowWidth || current.width)
  const baseHeight = Math.max(1, current.windowHeight || current.height)
  const nextWidth = Math.max(baseWidth, Math.ceil(x + menuWidth + 8))
  const nextHeight = Math.max(baseHeight, Math.ceil(y + menuHeight + 8))
  if (nextWidth === baseWidth && nextHeight === baseHeight) {
    menuExpanded.value = false
    return
  }
  try {
    await Window.SetSize(nextWidth, nextHeight)
    menuExpanded.value = true
  } catch {
    menuExpanded.value = false
  }
}

function closeContextMenu() {
  contextMenu.value.visible = false
  if (menuExpanded.value) {
    menuExpanded.value = false
    void restoreImageWindowSize()
  }
}

async function restoreImageWindowSize() {
  const current = image.value
  if (!current) return
  const width = Math.max(1, current.windowWidth || current.width)
  const height = Math.max(1, current.windowHeight || current.height)
  try {
    await Window.SetSize(width, height)
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

async function runContextAction(action: { disabled: boolean; run: () => void | Promise<void> }) {
  if (action.disabled) return
  closeContextMenu()
  await action.run()
}

function showFeedback(message: string) {
  feedback.value = message
  window.setTimeout(() => {
    if (feedback.value === message) feedback.value = ''
  }, 1400)
}

function clampZoom(value: number) {
  return Math.min(3, Math.max(0.25, Number(value.toFixed(2))))
}
</script>

<template>
  <main
    v-if="isWarmWindow"
    class="pinned-image-surface is-warm"
    aria-hidden="true"
  />
  <main
    v-else
    ref="surfaceRef"
    class="pinned-image-surface"
    :class="{ 'has-shadow': shadowEnabled, 'is-zoomed': isZoomed }"
    tabindex="-1"
    aria-label="贴图窗口"
    @pointerdown="handleSurfacePointerDown"
    @wheel="onWheel"
    @contextmenu="openContextMenu"
    @dblclick="closeWindow"
  >
    <div v-if="isLoading" class="pinned-image-empty">
      <Pin :size="20" />
      <span>载入贴图</span>
    </div>

    <template v-else-if="image">
      <figure class="pinned-image-stage" :class="{ 'is-zoomed': isZoomed }" :style="contentStyle">
        <div
          class="pinned-image-zoom-layer"
          :style="imageStyle"
        >
          <OCRImageOverlay
            :src="image.dataUrl"
            :width="ocrResult?.width || image.width"
            :height="ocrResult?.height || image.height"
            :lines="ocrLines"
            :is-line-selected="ocrSelection.isOCRLineSelected"
            :max-height="isZoomed ? undefined : ocrMaxHeight"
            @toggle-line="ocrSelection.toggleOCRLine"
          />
        </div>
      </figure>

      <div v-if="ocrResult" class="pinned-image-ocr-strip" @pointerdown.stop @dblclick.stop>
        <span>{{ ocrStatusText }}</span>
        <button v-if="ocrLines.length" type="button" @click.stop="ocrSelection.selectAllOCRLines()">全选</button>
        <button v-if="ocrLines.length" type="button" @click.stop="ocrSelection.clearOCRLineSelection()">清空</button>
        <button
          v-if="ocrLines.length"
          type="button"
          :disabled="!selectedOCRLineCount"
          @click.stop="copySelectedOCRText"
        >
          复制选中
        </button>
        <button v-if="ocrResult.text" type="button" @click.stop="copyFullOCRText">复制全文</button>
      </div>

      <div v-if="feedback || isRecognizingOCR" class="pinned-image-feedback" aria-live="polite">
        {{ isRecognizingOCR ? (feedback || 'OCR 识别中...') : feedback }}
      </div>
      <div
        v-if="contextMenu.visible"
        ref="contextMenuRef"
        class="pinned-image-context-menu"
        :style="{ left: `${contextMenu.x}px`, top: `${contextMenu.y}px` }"
        role="menu"
        aria-label="贴图右键菜单"
        @keydown="handleContextMenuKeyDown"
        @pointerdown.stop
        @dblclick.stop
        @wheel.stop
        @contextmenu.prevent
      >
        <button
          v-for="action in contextActions"
          :key="action.id"
          type="button"
          role="menuitem"
          :disabled="action.disabled"
          @click.stop="runContextAction(action)"
        >
          <component :is="action.icon" :size="13" />
          <span>{{ action.label }}</span>
        </button>
      </div>
    </template>

    <div v-else class="pinned-image-empty">
      <Pin :size="20" />
      <span>贴图已失效</span>
      <button type="button" @click="closeWindow">关闭</button>
    </div>
  </main>
</template>
