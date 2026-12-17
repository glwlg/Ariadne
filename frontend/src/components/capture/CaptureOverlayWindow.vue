<script setup lang="ts">
import '../../styles/views/capture-overlay.css'
import {
  ArrowUpRight,
  Check,
  CircleSlash2,
  Copy,
  Eraser,
  Grid3X3,
  Hash,
  Highlighter,
  Minus,
  Move,
  MousePointer2,
  Pencil,
  Pin,
  QrCode,
  Redo2,
  RotateCcw,
  Save,
  ShieldCheck,
  Square,
  Trash2,
  Type,
  X,
} from '@lucide/vue'
import { Clipboard as WailsClipboard, Dialogs, Window } from '@wailsio/runtime'
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  cancelCaptureOverlay,
  captureOverlaySelection,
  getCaptureOverlaySession,
  prepareCaptureOverlaySelectionRedaction,
} from '../../services/captureOverlayApi'
import {
  mapVisualSelectionToSourcePixels,
} from '../../lib/captureGeometry'
import type {
  CaptureOverlayAnnotationOperation,
  CaptureOverlayResult,
  CaptureOverlaySelectionRequest,
  CaptureOverlaySession,
  ScreenBounds,
} from '../../types/fancun'

const props = defineProps<{
  sessionId: string
}>()

type AnnotationTool = CaptureOverlayAnnotationOperation['kind']
type Point = { x: number; y: number }
type ToolbarPosition = { left: number; top: number }
type TextEditorState = { x: number; y: number; width: number; text: string; index?: number }
type VisualSelectionRect = { left: number; top: number; width: number; height: number; displayWidth: number; displayHeight: number }
type ResizeAnchor = 'tl' | 't' | 'tr' | 'r' | 'br' | 'b' | 'bl' | 'l'

const resizeHandles: Array<{ anchor: ResizeAnchor; label: string }> = [
  { anchor: 'tl', label: '左上调整' },
  { anchor: 't', label: '上边调整' },
  { anchor: 'tr', label: '右上调整' },
  { anchor: 'r', label: '右边调整' },
  { anchor: 'br', label: '右下调整' },
  { anchor: 'b', label: '下边调整' },
  { anchor: 'bl', label: '左下调整' },
  { anchor: 'l', label: '左边调整' },
]

const colorPalette = ['#dc2626', '#f97316', '#facc15', '#0ea5e9', '#6366f1', '#2563eb', '#7c3aed', '#111827', '#ffffff']

const session = ref<CaptureOverlaySession | null>(null)
const feedback = ref('')
const isLoading = ref(true)
const isBusy = ref(false)
const isClosing = ref(false)
const dragStart = ref<{ x: number; y: number } | null>(null)
const dragEnd = ref<{ x: number; y: number } | null>(null)
const selectionPointerId = ref<number | null>(null)
const resizePointerId = ref<number | null>(null)
const resizeAnchor = ref<ResizeAnchor | null>(null)
const resizeOrigin = ref<{ left: number; top: number; width: number; height: number } | null>(null)
let resizeAnnotationSnapshot: CaptureOverlayAnnotationOperation[] = []
const editTool = ref<AnnotationTool>('rect')
const editMode = ref(false)
const annotationColor = ref('#dc2626')
const annotationThickness = ref(3)
const annotationStart = ref<{ x: number; y: number } | null>(null)
const annotationPointerId = ref<number | null>(null)
const annotationOperations = ref<CaptureOverlayAnnotationOperation[]>([])
const redoAnnotationOperations = ref<CaptureOverlayAnnotationOperation[]>([])
const draftAnnotation = ref<CaptureOverlayAnnotationOperation | null>(null)
const selectedAnnotationIndex = ref<number | null>(null)
const hoveredAnnotationIndex = ref<number | null>(null)
const movingAnnotationPointerId = ref<number | null>(null)
const movingAnnotationOrigin = ref<{ point: Point; operations: CaptureOverlayAnnotationOperation[]; moved: boolean } | null>(null)
const textEditor = ref<TextEditorState | null>(null)
const textInputRef = ref<HTMLTextAreaElement | null>(null)
const currentMousePoint = ref<Point>({ x: 0, y: 0 })
const toolbarPosition = ref<ToolbarPosition | null>(null)
const toolbarDragPointerId = ref<number | null>(null)
const toolbarDragOrigin = ref<{ point: Point; position: ToolbarPosition } | null>(null)
const colorFormat = ref<'rgb' | 'hex'>('rgb')
let shiftPressedSolo = false
let sampleCanvas: HTMLCanvasElement | null = null
let sampleContext: CanvasRenderingContext2D | null = null
let sampleImageData: ImageData | null = null
let sampleImageSrc = ''
let cachedSurfaceRect: { left: number; top: number; width: number; height: number } | null = null
let cachedImageRect: { left: number; top: number; width: number; height: number } | null = null
let cachedImageNaturalSize: { width: number; height: number } | null = null
let pointerMoveRaf = 0
let pendingPointerPoint: Point | null = null
let pendingPointerId: number | null = null
let overlayUnmounted = false
let redactionPrepareTimer = 0
let redactionPrepareToken = 0

const selection = computed(() => {
  if (!dragStart.value || !dragEnd.value) return null
  const left = Math.min(dragStart.value.x, dragEnd.value.x)
  const top = Math.min(dragStart.value.y, dragEnd.value.y)
  const width = Math.abs(dragEnd.value.x - dragStart.value.x)
  const height = Math.abs(dragEnd.value.y - dragStart.value.y)
  return { left, top, width, height }
})

const hasSelection = computed(() => {
  const rect = selection.value
  return Boolean(rect && rect.width >= 2 && rect.height >= 2)
})

const isSelecting = computed(() => selectionPointerId.value !== null)
const isResizingSelection = computed(() => resizePointerId.value !== null)
const canShowToolbar = computed(() => hasSelection.value && !isSelecting.value && !isResizingSelection.value)
const canHitAnnotations = computed(() => (
  hasSelection.value
  && annotationOperations.value.length > 0
  && !textEditor.value
  && !isSelecting.value
  && !isResizingSelection.value
))
const canMoveAnnotations = computed(() => canHitAnnotations.value && !editMode.value)

const selectionStyle = computed(() => {
  const rect = selection.value
  if (!rect) return {}
  return {
    left: `${rect.left}px`,
    top: `${rect.top}px`,
    width: `${rect.width}px`,
    height: `${rect.height}px`,
  }
})

const toolbarStyle = computed(() => {
  const rect = selection.value
  if (!rect) return {}
  const viewport = overlayViewport()
  const toolbarWidth = Math.min(740, Math.max(1, viewport.width - 24))
  const position = toolbarPosition.value
    ? clampToolbarPosition(toolbarPosition.value, viewport, toolbarWidth)
    : defaultToolbarPosition(rect, viewport, toolbarWidth)
  return { left: `${position.left}px`, top: `${position.top}px`, maxWidth: `${toolbarWidth}px` }
})

const selectionViewBox = computed(() => {
  const rect = selection.value
  return rect ? `0 0 ${Math.max(1, Math.round(rect.width))} ${Math.max(1, Math.round(rect.height))}` : '0 0 1 1'
})

const annotationPreviewOperations = computed(() => {
  const operations = [...annotationOperations.value]
  if (draftAnnotation.value) operations.push(draftAnnotation.value)
  return operations
})

const arrowMarkerColors = computed(() => {
  const colors = new Set<string>(colorPalette)
  for (const operation of annotationPreviewOperations.value) {
    if (operation.kind === 'arrow') {
      colors.add(operationColor(operation))
    }
  }
  return Array.from(colors)
})

const isTextEditorDarkSurface = computed(() => isHighLuminanceColor(annotationColor.value))

const mosaicPreviewItems = computed(() => annotationPreviewOperations.value
  .map((operation, index) => ({ operation, index }))
  .filter(({ operation }) => operation.kind === 'mosaic' && !operation.points?.length && Number(operation.width ?? 0) > 0 && Number(operation.height ?? 0) > 0))

const pointerColor = computed(() => samplePointerColor())

const pointerColorText = computed(() => {
  const pixel = pointerColor.value
  if (!pixel) return '---'
  return formatPixelColor(pixel, colorFormat.value)
})

const pointerHexText = computed(() => {
  const pixel = pointerColor.value
  return pixel ? formatPixelColor(pixel, 'hex') : '#------'
})

const pointerRgbText = computed(() => {
  const pixel = pointerColor.value
  return pixel ? formatPixelColor(pixel, 'rgb') : 'rgb(-, -, -)'
})

const magnifierStyle = computed(() => {
  const point = currentMousePoint.value
  const size = 132
  const margin = 18
  const viewport = overlayViewport()
  const offsetX = point.x > viewport.width - size - 72 ? -size - 24 : 24
  const offsetY = point.y > viewport.height - size - 92 ? -size - 34 : 24
  const x = Math.round(Math.max(margin, Math.min(viewport.width - size - margin, point.x + offsetX)))
  const y = Math.round(Math.max(margin, Math.min(viewport.height - size - margin, point.y + offsetY)))
  return {
    left: '0px',
    top: '0px',
    transform: `translate3d(${x}px, ${y}px, 0)`,
  }
})

const magnifierImageStyle = computed(() => {
  const current = session.value
  if (!current?.imageUrl) return {}
  const sourceSize = overlaySourceSize(current)
  const sourceX = sourcePointerX()
  const sourceY = sourcePointerY()
  const sampleSize = 24
  const lensSize = 96
  const scale = lensSize / sampleSize
  return {
    width: `${Math.round(sourceSize.width * scale)}px`,
    height: `${Math.round(sourceSize.height * scale)}px`,
    transform: `translate(${Math.round(lensSize / 2 - sourceX * scale)}px, ${Math.round(lensSize / 2 - sourceY * scale)}px)`,
  }
})

onMounted(async () => {
  overlayUnmounted = false
  document.documentElement.classList.add('capture-overlay-document')
  void prepareWindow()
  window.addEventListener('keydown', handleKeyDown)
  window.addEventListener('keyup', handleKeyUp)
  window.addEventListener('resize', invalidateOverlayRects)
  const nextSession = await getCaptureOverlaySession(props.sessionId)
  if (overlayUnmounted) return
  if (nextSession) {
    await preloadOverlayImage(nextSession.imageUrl)
    if (overlayUnmounted) return
    session.value = nextSession
    await nextTick()
    await forceOverlayRepaint()
  } else {
    session.value = null
  }
  isLoading.value = false
})

onBeforeUnmount(() => {
  overlayUnmounted = true
  document.documentElement.classList.remove('capture-overlay-document')
  window.removeEventListener('keydown', handleKeyDown)
  window.removeEventListener('keyup', handleKeyUp)
  window.removeEventListener('resize', invalidateOverlayRects)
  if (pointerMoveRaf) {
    window.cancelAnimationFrame(pointerMoveRaf)
    pointerMoveRaf = 0
  }
  pendingPointerPoint = null
  pendingPointerId = null
  clearRedactionPrepareTimer()
  sampleCanvas = null
  sampleContext = null
  sampleImageData = null
  sampleImageSrc = ''
  invalidateOverlayRects()
})

function invalidateOverlayRects() {
  cachedSurfaceRect = null
  cachedImageRect = null
  cachedImageNaturalSize = null
}

async function prepareWindow() {
  try {
    await Promise.all([
      Window.SetFrameless(true),
      Window.SetAlwaysOnTop(true),
      Window.SetBackgroundColour(244, 244, 245, 255),
    ])
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

async function preloadOverlayImage(src: string) {
  if (!src) return
  const image = new Image()
  image.decoding = 'sync'
  image.loading = 'eager'
  image.setAttribute('fetchpriority', 'high')
  const loaded = await Promise.race([
    new Promise<boolean>((resolve) => {
      image.onload = () => resolve(true)
      image.onerror = () => resolve(false)
      image.src = src
      if (image.complete && image.naturalWidth > 0) resolve(true)
    }),
    delay(5000).then(() => false),
  ])
  if (!loaded) return
  try {
    await Promise.race([image.decode(), delay(1000)])
  } catch {
    // Some WebView2 builds reject decode() after the image has already loaded.
  }
}

function delay(ms: number) {
  return new Promise<void>((resolve) => window.setTimeout(resolve, ms))
}

function handleOverlayImageLoad() {
  sampleCanvas = null
  sampleContext = null
  sampleImageData = null
  sampleImageSrc = ''
  invalidateOverlayRects()
  void forceOverlayRepaint()
}

function forceOverlayRepaint() {
  return new Promise<void>((resolve) => window.requestAnimationFrame(() => {
    const image = document.querySelector<HTMLImageElement>('.capture-overlay-image')
    if (!image) {
      resolve()
      return
    }
    image.style.transform = 'translateZ(0)'
    void image.offsetHeight
    resolve()
  }))
}

function beginSelection(event: PointerEvent) {
  if (event.button !== 0) return
  if (isLoading.value || !session.value) return
  if ((event.target as HTMLElement | null)?.closest('button')) return
  if (editMode.value || textEditor.value) return
  clearRedactionPrepareTimer()
  toolbarPosition.value = null
  const point = boundedPoint(event)
  dragStart.value = point
  dragEnd.value = point
  selectionPointerId.value = event.pointerId
  annotationOperations.value = []
  redoAnnotationOperations.value = []
  draftAnnotation.value = null
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
}

function moveSelection(event: PointerEvent) {
  pendingPointerPoint = boundedPoint(event)
  pendingPointerId = event.pointerId
  if (pointerMoveRaf) return
  pointerMoveRaf = window.requestAnimationFrame(() => {
    pointerMoveRaf = 0
    const point = pendingPointerPoint
    const pointerId = pendingPointerId
    if (!point) return
    currentMousePoint.value = point
    if (selectionPointerId.value === pointerId && dragStart.value && !editMode.value) {
      dragEnd.value = point
    }
  })
}

function endSelection(event: PointerEvent) {
  if (pointerMoveRaf) {
    window.cancelAnimationFrame(pointerMoveRaf)
    pointerMoveRaf = 0
  }
  pendingPointerPoint = null
  pendingPointerId = null
  if (selectionPointerId.value !== event.pointerId || !dragStart.value) return
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // Pointer capture may already be released.
  }
  const point = boundedPoint(event)
  currentMousePoint.value = point
  dragEnd.value = point
  selectionPointerId.value = null
  if (!hasSelection.value) {
    showFeedback('拖拽选择一个区域')
  } else {
    scheduleSelectionRedactionPrepare()
  }
}

function cancelSelectionPointer(event: PointerEvent) {
  if (selectionPointerId.value !== event.pointerId) return
  selectionPointerId.value = null
  if (!hasSelection.value) {
    showFeedback('拖拽选择一个区域')
  }
}

function toolbarPointerPoint(event: PointerEvent): Point {
  const surface = overlaySurfaceRect()
  return { x: event.clientX - surface.left, y: event.clientY - surface.top }
}

function toolbarFits(position: ToolbarPosition, width: number, height: number, viewport: { width: number; height: number }, margin: number) {
  return position.left >= margin
    && position.top >= margin
    && position.left + width <= viewport.width - margin
    && position.top + height <= viewport.height - margin
}

function toolbarOverlapsSelection(position: ToolbarPosition, width: number, height: number, rect: { left: number; top: number; width: number; height: number }, gap: number) {
  return position.left < rect.left + rect.width + gap
    && position.left + width > rect.left - gap
    && position.top < rect.top + rect.height + gap
    && position.top + height > rect.top - gap
}

function clampToolbarPosition(position: ToolbarPosition, viewport: { width: number; height: number }, width: number, height = 78): ToolbarPosition {
  const margin = 12
  return {
    left: clampNumber(position.left, margin, Math.max(margin, viewport.width - width - margin)),
    top: clampNumber(position.top, margin, Math.max(margin, viewport.height - height - margin)),
  }
}

function defaultToolbarPosition(rect: { left: number; top: number; width: number; height: number }, viewport: { width: number; height: number }, width: number): ToolbarPosition {
  const height = 78
  const gap = 12
  const margin = 12
  const candidates: ToolbarPosition[] = [
    { left: rect.left + rect.width / 2 - width / 2, top: rect.top + rect.height + gap },
    { left: rect.left + rect.width / 2 - width / 2, top: rect.top - height - gap },
    { left: rect.left + rect.width + gap, top: rect.top },
    { left: rect.left - width - gap, top: rect.top },
  ]
  const available = candidates.find((candidate) => (
    toolbarFits(candidate, width, height, viewport, margin)
    && !toolbarOverlapsSelection(candidate, width, height, rect, 4)
  ))
  return clampToolbarPosition(available ?? candidates[0], viewport, width, height)
}

function beginToolbarDrag(event: PointerEvent) {
  if (event.button !== 0 || isBusy.value) return
  const handle = event.currentTarget as HTMLElement
  const toolbar = handle.closest<HTMLElement>('.capture-overlay-toolbar')
  const bounds = toolbar?.getBoundingClientRect()
  const surface = overlaySurfaceRect()
  const viewport = overlayViewport()
  const width = bounds?.width ?? Math.min(740, Math.max(1, viewport.width - 24))
  const position = toolbarPosition.value ?? {
    left: (bounds?.left ?? surface.left) - surface.left,
    top: (bounds?.top ?? surface.top) - surface.top,
  }
  const clamped = clampToolbarPosition(position, viewport, width, bounds?.height ?? 78)
  toolbarPosition.value = clamped
  toolbarDragPointerId.value = event.pointerId
  toolbarDragOrigin.value = { point: toolbarPointerPoint(event), position: { ...clamped } }
  event.preventDefault()
  handle.setPointerCapture(event.pointerId)
}

function moveToolbarDrag(event: PointerEvent) {
  if (toolbarDragPointerId.value !== event.pointerId || !toolbarDragOrigin.value) return
  const origin = toolbarDragOrigin.value
  const point = toolbarPointerPoint(event)
  const toolbar = document.querySelector<HTMLElement>('.capture-overlay-toolbar')
  const bounds = toolbar?.getBoundingClientRect()
  const viewport = overlayViewport()
  const width = bounds?.width ?? Math.min(740, Math.max(1, viewport.width - 24))
  const height = bounds?.height ?? 78
  toolbarPosition.value = clampToolbarPosition(
    { left: origin.position.left + point.x - origin.point.x, top: origin.position.top + point.y - origin.point.y },
    viewport,
    width,
    height,
  )
}

function endToolbarDrag(event: PointerEvent) {
  if (toolbarDragPointerId.value !== event.pointerId) return
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // Pointer capture may already be released.
  }
  toolbarDragPointerId.value = null
  toolbarDragOrigin.value = null
}

function cancelToolbarDrag(event: PointerEvent) {
  if (toolbarDragPointerId.value !== event.pointerId) return
  toolbarDragPointerId.value = null
  toolbarDragOrigin.value = null
}

function beginResizeSelection(anchor: ResizeAnchor, event: PointerEvent) {
  if (event.button !== 0 || !selection.value) return
  event.preventDefault()
  toolbarPosition.value = null
  if (textEditor.value) commitTextAnnotation()
  resizeAnnotationSnapshot = annotationOperations.value.map(cloneAnnotationOperation)
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  resizeAnchor.value = anchor
  resizePointerId.value = event.pointerId
  resizeOrigin.value = { ...selection.value }
  editMode.value = false
  annotationPointerId.value = null
  annotationStart.value = null
  draftAnnotation.value = null
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
}

function moveResizeSelection(event: PointerEvent) {
  if (resizePointerId.value !== event.pointerId || !resizeAnchor.value || !resizeOrigin.value) return
  const point = boundedPoint(event)
  const origin = resizeOrigin.value
  let left = origin.left
  let top = origin.top
  let right = origin.left + origin.width
  let bottom = origin.top + origin.height
  if (resizeAnchor.value.includes('l')) left = point.x
  if (resizeAnchor.value.includes('r')) right = point.x
  if (resizeAnchor.value.includes('t')) top = point.y
  if (resizeAnchor.value.includes('b')) bottom = point.y
  applySelectionRect(left, top, right, bottom)
  if (resizeAnnotationSnapshot.length && selection.value) {
    const deltaX = origin.left - selection.value.left
    const deltaY = origin.top - selection.value.top
    annotationOperations.value = resizeAnnotationSnapshot.map((operation) => translateAnnotationOperation(operation, deltaX, deltaY))
  }
}

function endResizeSelection(event: PointerEvent) {
  if (resizePointerId.value !== event.pointerId) return
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // Pointer capture may already be released.
  }
  resizePointerId.value = null
  resizeAnchor.value = null
  resizeOrigin.value = null
  resizeAnnotationSnapshot = []
  if (hasSelection.value) {
    scheduleSelectionRedactionPrepare()
  }
}

function cancelResizeSelection(event: PointerEvent) {
  if (resizePointerId.value !== event.pointerId) return
  resizePointerId.value = null
  resizeAnchor.value = null
  resizeOrigin.value = null
  resizeAnnotationSnapshot = []
}

function handleContextMenu(event: MouseEvent) {
  event.preventDefault()
  if (hasSelection.value || selection.value) {
    resetSelection()
    return
  }
  void closeWindow(true)
}

async function runSelectionAction(action: CaptureOverlaySelectionRequest['action'], savedPath = '') {
  if (isBusy.value || isClosing.value) return
  if (textEditor.value) commitTextAnnotation()
  const current = session.value
  const rect = selection.value
  if (!current || !rect || rect.width < 2 || rect.height < 2) {
    showFeedback('先拖拽选择区域')
    return
  }
  isBusy.value = true
  let scheduledClose = false
  try {
    const operations = annotationOperations.value.map(cloneAnnotationOperation)
    const visualRect = mapSelectionToVisualRect(rect)
    const sourceRect = mapSelectionToSourcePixels(current, visualRect)
    const sessionOperations = scaleAnnotationOperations(
      operations,
      sourceRect.width / Math.max(1, visualRect.width),
      sourceRect.height / Math.max(1, visualRect.height),
    )
    const result = await captureOverlaySelection({
      sessionId: current.id,
      x: visualRect.left,
      y: visualRect.top,
      width: visualRect.width,
      height: visualRect.height,
      coordinateSpace: 'visual',
      displayWidth: visualRect.displayWidth,
      displayHeight: visualRect.displayHeight,
      action,
      savedPath,
      operations: sessionOperations,
      renderedImage: await renderAnnotatedSelectionPNG(sourceRect, sessionOperations),
    })
    scheduledClose = await handleResult(result, action)
  } catch (error) {
    showFeedback(error instanceof Error ? error.message : '截图失败')
  } finally {
    if (!scheduledClose) {
      isBusy.value = false
    }
  }
}

async function runSaveAsAction() {
  if (isBusy.value || isClosing.value) return
  const rect = selection.value
  if (!rect || rect.width < 2 || rect.height < 2) {
    showFeedback('先拖拽选择区域')
    return
  }
  let savedPath = ''
  try {
    savedPath = await Dialogs.SaveFile({
      Title: '另存截图',
      Filename: defaultCaptureFilename(),
      ButtonText: '保存',
      Filters: [
        { DisplayName: 'PNG 图片', Pattern: '*.png' },
        { DisplayName: 'JPEG 图片', Pattern: '*.jpg;*.jpeg' },
      ],
    })
  } catch {
    showFeedback('无法打开保存对话框')
    return
  }
  if (!savedPath) {
    showFeedback('已取消另存')
    return
  }
  await runSelectionAction('save_as', savedPath)
}

function scheduleSelectionRedactionPrepare() {
  clearRedactionPrepareTimer()
  const token = ++redactionPrepareToken
  redactionPrepareTimer = window.setTimeout(() => {
    void prepareSelectionRedaction(token)
  }, 80)
}

function clearRedactionPrepareTimer() {
  if (redactionPrepareTimer) {
    window.clearTimeout(redactionPrepareTimer)
    redactionPrepareTimer = 0
  }
  redactionPrepareToken++
}

async function prepareSelectionRedaction(token: number) {
  const current = session.value
  const rect = selection.value
  if (!current || !rect || rect.width < 2 || rect.height < 2 || token !== redactionPrepareToken) return
  const visualRect = mapSelectionToVisualRect(rect)
  try {
    await prepareCaptureOverlaySelectionRedaction({
      sessionId: current.id,
      x: visualRect.left,
      y: visualRect.top,
      width: visualRect.width,
      height: visualRect.height,
      coordinateSpace: 'visual',
      displayWidth: visualRect.displayWidth,
      displayHeight: visualRect.displayHeight,
      action: 'redact_copy',
    })
  } catch {
    // Redaction prepare is speculative; the explicit action reports any real failure.
  }
}

async function handleResult(result: CaptureOverlayResult, action: CaptureOverlaySelectionRequest['action']): Promise<boolean> {
  if (action === 'qr' && result.qr?.ok && result.qr.text) {
    try {
      await WailsClipboard.SetText(result.qr.text)
      showFeedback(`二维码已复制: ${clip(result.qr.text, 38)}`)
    } catch {
      showFeedback(`已识别二维码: ${clip(result.qr.text, 38)}`)
    }
    isClosing.value = true
    window.setTimeout(() => void closeWindow(false), 500)
    return true
  }
  showFeedback(result.savedPath ? `${result.message}: ${clip(result.savedPath, 44)}` : result.message || (result.ok ? '已保存截图' : '截图失败'))
  if (result.ok) {
    isClosing.value = true
    window.setTimeout(() => void closeWindow(false), 450)
    return true
  }
  return false
}

async function closeWindow(cancel = true) {
  isClosing.value = true
  if (cancel && session.value?.id) {
    await cancelCaptureOverlay(session.value.id)
  }
  try {
    await Window.Close()
  } catch {
    // Runtime calls are unavailable in browser-only dev mode.
  }
}

function resetSelection() {
  clearRedactionPrepareTimer()
  toolbarPosition.value = null
  toolbarDragPointerId.value = null
  toolbarDragOrigin.value = null
  dragStart.value = null
  dragEnd.value = null
  selectionPointerId.value = null
  resizePointerId.value = null
  resizeAnchor.value = null
  resizeOrigin.value = null
  resizeAnnotationSnapshot = []
  editMode.value = false
  annotationStart.value = null
  annotationPointerId.value = null
  annotationOperations.value = []
  redoAnnotationOperations.value = []
  draftAnnotation.value = null
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  textEditor.value = null
  feedback.value = ''
}

function handleTextEditorEnter(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  event.preventDefault()
  event.stopPropagation()
  commitTextAnnotation()
}

function handleKeyUp(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Shift' && shiftPressedSolo) {
    shiftPressedSolo = false
    if (!textEditor.value && !isClosing.value) {
      colorFormat.value = colorFormat.value === 'rgb' ? 'hex' : 'rgb'
      showFeedback(`取色格式: ${colorFormat.value.toUpperCase()}`)
    }
  }
}

function handleKeyDown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Shift') {
    if (!event.repeat && !event.ctrlKey && !event.metaKey && !event.altKey) {
      shiftPressedSolo = true
    }
    return
  }
  shiftPressedSolo = false
  if (textEditor.value) {
    if (event.key === 'Escape') {
      event.preventDefault()
      textEditor.value = null
    }
    return
  }
  if (isBusy.value || isClosing.value) {
    if (event.key === 'Escape' && !isClosing.value) {
      void closeWindow(true)
    }
    return
  }
  const hasPrimaryModifier = event.ctrlKey || event.metaKey
  const hasAnyModifier = hasPrimaryModifier || event.altKey
  const lowerKey = event.key.toLowerCase()
  if (event.key === 'Escape') {
    void closeWindow(true)
  } else if (hasPrimaryModifier && event.shiftKey && lowerKey === 'z') {
    event.preventDefault()
    redoAnnotation()
  } else if (hasPrimaryModifier && !event.shiftKey && lowerKey === 'z') {
    event.preventDefault()
    undoAnnotation()
  } else if (hasPrimaryModifier && lowerKey === 'y') {
    event.preventDefault()
    redoAnnotation()
  } else if (hasPrimaryModifier && lowerKey === 's') {
    event.preventDefault()
    void runSaveAsAction()
  } else if (event.shiftKey && !hasPrimaryModifier && !event.altKey && event.key === 'Enter') {
    event.preventDefault()
    void runSelectionAction('redact_copy')
  } else if (!hasAnyModifier && !event.shiftKey && event.key === 'Enter') {
    event.preventDefault()
    void runSelectionAction('copy')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'p') {
    void runSelectionAction('pin')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'q') {
    void runSelectionAction('qr')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'r') {
    toggleAnnotationTool('rect')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'l') {
    toggleAnnotationTool('line')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'a') {
    toggleAnnotationTool('arrow')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'b') {
    toggleAnnotationTool('pen')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'h') {
    toggleAnnotationTool('highlight')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'm') {
    toggleAnnotationTool('mosaic')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 't') {
    toggleAnnotationTool('text')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'n') {
    toggleAnnotationTool('number')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'e') {
    toggleAnnotationTool('eraser')
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'v') {
    activateAnnotationSelect()
  } else if (!hasAnyModifier && !event.shiftKey && lowerKey === 'c') {
    event.preventDefault()
    void copyPointerColor()
  } else if ((event.key === 'Backspace' || event.key === 'Delete') && selectedAnnotationIndex.value !== null) {
    event.preventDefault()
    deleteSelectedAnnotation()
  } else if (event.key === 'Backspace' && annotationOperations.value.length) {
    undoAnnotation()
  }
}

function toggleAnnotationTool(tool: AnnotationTool) {
  if (!hasSelection.value) {
    showFeedback('先拖拽选择区域')
    return
  }
  if (textEditor.value) commitTextAnnotation()
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  editTool.value = tool
  editMode.value = true
  showFeedback(annotationToolLabel(tool))
}

function activateAnnotationSelect() {
  if (!annotationOperations.value.length) {
    showFeedback('暂无标注可选择')
    return
  }
  if (textEditor.value) commitTextAnnotation()
  editMode.value = false
  annotationStart.value = null
  annotationPointerId.value = null
  draftAnnotation.value = null
  showFeedback('选择并拖动已有标注')
}

function beginAnnotation(event: PointerEvent) {
  if (event.button !== 0) return
  if (!editMode.value || !selection.value) return
  if (beginMoveAnnotation(event)) return
  const point = boundedAnnotationPoint(event)
  if (editTool.value === 'text') {
    startTextEditor(point)
    return
  }
  if (editTool.value === 'number') {
    addNumberAnnotation(point)
    return
  }
  annotationStart.value = point
  annotationPointerId.value = event.pointerId
  draftAnnotation.value = createAnnotation(point, point)
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
}

function moveAnnotation(event: PointerEvent) {
  if (annotationPointerId.value !== event.pointerId || !editMode.value || !annotationStart.value) return
  const point = boundedAnnotationPoint(event)
  if (draftAnnotation.value && isPathTool(editTool.value)) {
    draftAnnotation.value = appendPointToOperation(draftAnnotation.value, point)
    return
  }
  draftAnnotation.value = createAnnotation(annotationStart.value, point)
}

function endAnnotation(event: PointerEvent) {
  if (annotationPointerId.value !== event.pointerId || !editMode.value || !annotationStart.value) return
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // Pointer capture may already be released.
  }
  const operation = draftAnnotation.value && isPathTool(editTool.value)
    ? appendPointToOperation(draftAnnotation.value, boundedAnnotationPoint(event))
    : createAnnotation(annotationStart.value, boundedAnnotationPoint(event))
  annotationStart.value = null
  annotationPointerId.value = null
  draftAnnotation.value = null
  if (!isUsefulAnnotation(operation)) {
    showFeedback('标注区域太小')
    return
  }
  annotationOperations.value = [...annotationOperations.value, operation]
  redoAnnotationOperations.value = []
  selectedAnnotationIndex.value = annotationOperations.value.length - 1
}

function cancelAnnotationPointer(event: PointerEvent) {
  if (annotationPointerId.value !== event.pointerId) return
  annotationPointerId.value = null
  annotationStart.value = null
  draftAnnotation.value = null
}

function moveAnnotationCanvas(event: PointerEvent) {
  if (movingAnnotationPointerId.value !== null) {
    moveSelectedAnnotation(event)
    return
  }
  if (annotationPointerId.value !== null) {
    moveAnnotation(event)
    return
  }
  currentMousePoint.value = boundedPoint(event)
  updateAnnotationHover(event)
}

function endAnnotationCanvas(event: PointerEvent) {
  if (movingAnnotationPointerId.value === event.pointerId) {
    endMoveAnnotation(event)
    return
  }
  endAnnotation(event)
}

function cancelAnnotationCanvas(event: PointerEvent) {
  if (movingAnnotationPointerId.value === event.pointerId) {
    cancelMoveAnnotation(event)
    return
  }
  cancelAnnotationPointer(event)
}

function createAnnotation(start: { x: number; y: number }, end: { x: number; y: number }): CaptureOverlayAnnotationOperation {
  const x = Math.round(start.x)
  const y = Math.round(start.y)
  const endX = Math.round(end.x)
  const endY = Math.round(end.y)
  const color = annotationColor.value
  const strokeWidth = annotationThickness.value
  if (isPathTool(editTool.value)) {
    return {
      kind: editTool.value,
      x,
      y,
      points: [roundPoint(start), roundPoint(end)],
      color,
      strokeWidth,
      pixelSize: Math.max(8, strokeWidth * 4),
    }
  }
  if (editTool.value === 'line') {
    return { kind: 'line', x, y, endX, endY, color, strokeWidth }
  }
  if (editTool.value === 'arrow') {
    return { kind: 'arrow', x, y, endX, endY, color, strokeWidth: Math.max(3, strokeWidth) }
  }
  const left = Math.min(x, endX)
  const top = Math.min(y, endY)
  const width = Math.abs(endX - x)
  const height = Math.abs(endY - y)
  if (editTool.value === 'mosaic') {
    return { kind: 'mosaic', x: left, y: top, width, height, pixelSize: Math.max(8, strokeWidth * 4) }
  }
  return { kind: 'rect', x: left, y: top, width, height, color, strokeWidth }
}

function isUsefulAnnotation(operation: CaptureOverlayAnnotationOperation) {
  if (operation.kind === 'arrow' || operation.kind === 'line') {
    return Math.abs((operation.endX ?? operation.x) - operation.x) + Math.abs((operation.endY ?? operation.y) - operation.y) >= 8
  }
  if (operation.kind === 'pen' || operation.kind === 'highlight' || operation.kind === 'eraser') {
    return pathLength(operation.points ?? []) >= 8
  }
  if (operation.kind === 'text') return Boolean(operation.text?.trim())
  if (operation.kind === 'number') return true
  return Number(operation.width ?? 0) >= 6 && Number(operation.height ?? 0) >= 6
}

function clearAnnotations() {
  annotationOperations.value = []
  redoAnnotationOperations.value = []
  draftAnnotation.value = null
  annotationStart.value = null
  annotationPointerId.value = null
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  showFeedback('已清空标注')
}

function undoAnnotation() {
  if (!annotationOperations.value.length) return
  const nextOperations = annotationOperations.value.slice(0, -1)
  const undone = annotationOperations.value[annotationOperations.value.length - 1]
  annotationOperations.value = nextOperations
  redoAnnotationOperations.value = [undone, ...redoAnnotationOperations.value]
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  showFeedback(annotationOperations.value.length ? '已撤销上一条标注' : '已清空标注')
}

function redoAnnotation() {
  if (!redoAnnotationOperations.value.length) return
  const [operation, ...rest] = redoAnnotationOperations.value
  annotationOperations.value = [...annotationOperations.value, operation]
  redoAnnotationOperations.value = rest
  selectedAnnotationIndex.value = annotationOperations.value.length - 1
  showFeedback('已重做上一条标注')
}

function deleteSelectedAnnotation() {
  const index = selectedAnnotationIndex.value
  if (index === null || !annotationOperations.value[index]) return
  annotationOperations.value = annotationOperations.value.filter((_, operationIndex) => operationIndex !== index)
  redoAnnotationOperations.value = []
  selectedAnnotationIndex.value = null
  hoveredAnnotationIndex.value = null
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  showFeedback('已删除选中标注')
}

function isPathTool(tool: AnnotationTool) {
  return tool === 'pen' || tool === 'highlight' || tool === 'eraser'
}

function appendPointToOperation(operation: CaptureOverlayAnnotationOperation, point: Point): CaptureOverlayAnnotationOperation {
  const points = operation.points ? [...operation.points] : [{ x: operation.x, y: operation.y }]
  const next = roundPoint(point)
  const last = points[points.length - 1]
  if (!last || Math.abs(last.x - next.x) + Math.abs(last.y - next.y) >= 2) {
    points.push(next)
  }
  return { ...operation, points }
}

function addNumberAnnotation(point: Point) {
  const operation: CaptureOverlayAnnotationOperation = {
    kind: 'number',
    x: Math.round(point.x),
    y: Math.round(point.y),
    color: annotationColor.value,
    strokeWidth: annotationThickness.value,
    number: nextNumberValue(),
    fontSize: Math.max(14, 12 + annotationThickness.value * 2),
  }
  annotationOperations.value = [...annotationOperations.value, operation]
  redoAnnotationOperations.value = []
  selectedAnnotationIndex.value = annotationOperations.value.length - 1
  showFeedback(`序号 ${operation.number}`)
}

function startTextEditor(point: Point) {
  if (textEditor.value) commitTextAnnotation()
  const x = Math.round(point.x)
  textEditor.value = { x, y: Math.round(point.y), width: textWrapWidth(x), text: '' }
  void nextTick(() => textInputRef.value?.focus())
}

function startExistingTextEditor(index: number) {
  const operation = annotationOperations.value[index]
  if (!operation || operation.kind !== 'text') return
  if (textEditor.value) commitTextAnnotation()
  selectedAnnotationIndex.value = index
  textEditor.value = {
    x: Math.round(operation.x),
    y: Math.round(operation.y),
    width: Math.round(operation.width ?? textWrapWidth(operation.x)),
    text: operation.text ?? '',
    index,
  }
  void nextTick(() => textInputRef.value?.focus())
}

function commitTextAnnotation() {
  const editor = textEditor.value
  if (!editor) return
  const text = editor.text.trim()
  textEditor.value = null
  if (editor.index !== undefined) {
    if (!text) {
      annotationOperations.value = annotationOperations.value.filter((_, index) => index !== editor.index)
      selectedAnnotationIndex.value = null
      redoAnnotationOperations.value = []
      return
    }
    const nextOperations = [...annotationOperations.value]
    const previous = nextOperations[editor.index]
    if (!previous) return
    nextOperations[editor.index] = {
      ...previous,
      kind: 'text',
      x: editor.x,
      y: editor.y,
      width: editor.width,
      text,
      color: previous.color || annotationColor.value,
      strokeWidth: previous.strokeWidth ?? annotationThickness.value,
      fontSize: previous.fontSize ?? Math.max(16, 12 + annotationThickness.value * 3),
    }
    annotationOperations.value = nextOperations
    redoAnnotationOperations.value = []
    selectedAnnotationIndex.value = editor.index
    editMode.value = false
    return
  }
  if (!text) return
  const operation: CaptureOverlayAnnotationOperation = {
    kind: 'text',
    x: editor.x,
    y: editor.y,
    width: editor.width,
    text,
    color: annotationColor.value,
    strokeWidth: annotationThickness.value,
    fontSize: Math.max(16, 12 + annotationThickness.value * 3),
  }
  annotationOperations.value = [...annotationOperations.value, operation]
  redoAnnotationOperations.value = []
  selectedAnnotationIndex.value = annotationOperations.value.length - 1
}

function beginMoveAnnotation(event: PointerEvent) {
  if (!canHitAnnotations.value) return false
  if (event.button !== 0) return false
  currentMousePoint.value = boundedPoint(event)
  const point = boundedAnnotationPoint(event)
  const index = findAnnotationAtPoint(point)
  if (index === null) {
    selectedAnnotationIndex.value = null
    hoveredAnnotationIndex.value = null
    return false
  }
  if (event.detail >= 2 && annotationOperations.value[index]?.kind === 'text') {
    event.preventDefault()
    startExistingTextEditor(index)
    return true
  }
  event.preventDefault()
  selectedAnnotationIndex.value = index
  hoveredAnnotationIndex.value = index
  movingAnnotationPointerId.value = event.pointerId
  movingAnnotationOrigin.value = {
    point,
    operations: annotationOperations.value.map(cloneAnnotationOperation),
    moved: false,
  }
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  return true
}

function editTextAnnotationAtPoint(event: MouseEvent) {
  if (!canHitAnnotations.value) return
  const point = boundedAnnotationPoint(event)
  const index = findAnnotationAtPoint(point)
  if (index === null || annotationOperations.value[index]?.kind !== 'text') return
  event.preventDefault()
  selectedAnnotationIndex.value = index
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  startExistingTextEditor(index)
}

function moveSelectedAnnotation(event: PointerEvent) {
  currentMousePoint.value = boundedPoint(event)
  const origin = movingAnnotationOrigin.value
  const pointerId = movingAnnotationPointerId.value
  const index = selectedAnnotationIndex.value
  if (!origin || pointerId !== event.pointerId || index === null) {
    updateAnnotationHover(event)
    return
  }
  const point = boundedAnnotationPoint(event)
  const deltaX = point.x - origin.point.x
  const deltaY = point.y - origin.point.y
  if (Math.abs(deltaX) + Math.abs(deltaY) > 1) origin.moved = true
  const baseOperation = origin.operations[index]
  if (!baseOperation) return
  const nextOperations = origin.operations.map(cloneAnnotationOperation)
  nextOperations[index] = translateAnnotationOperation(baseOperation, deltaX, deltaY)
  annotationOperations.value = nextOperations
}

function endMoveAnnotation(event: PointerEvent) {
  if (movingAnnotationPointerId.value !== event.pointerId) return
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // Pointer capture may already be released.
  }
  const moved = movingAnnotationOrigin.value?.moved
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  updateAnnotationHover(event)
  redoAnnotationOperations.value = []
  if (moved) showFeedback('已移动标注')
}

function cancelMoveAnnotation(event: PointerEvent) {
  if (movingAnnotationPointerId.value !== event.pointerId) return
  movingAnnotationPointerId.value = null
  movingAnnotationOrigin.value = null
  hoveredAnnotationIndex.value = null
}

function updateAnnotationHover(event: MouseEvent | PointerEvent) {
  if (!canHitAnnotations.value || movingAnnotationPointerId.value !== null) {
    hoveredAnnotationIndex.value = null
    return
  }
  hoveredAnnotationIndex.value = findAnnotationAtPoint(boundedAnnotationPoint(event))
}

function clearAnnotationHover() {
  if (movingAnnotationPointerId.value !== null) return
  hoveredAnnotationIndex.value = null
}

function translateAnnotationOperation(operation: CaptureOverlayAnnotationOperation, deltaX: number, deltaY: number): CaptureOverlayAnnotationOperation {
  return {
    ...operation,
    x: Math.round(operation.x + deltaX),
    y: Math.round(operation.y + deltaY),
    endX: operation.endX === undefined ? undefined : Math.round(operation.endX + deltaX),
    endY: operation.endY === undefined ? undefined : Math.round(operation.endY + deltaY),
    points: operation.points?.map((point) => ({ x: Math.round(point.x + deltaX), y: Math.round(point.y + deltaY) })),
  }
}

function findAnnotationAtPoint(point: Point) {
  for (let index = annotationOperations.value.length - 1; index >= 0; index -= 1) {
    if (annotationContainsPoint(annotationOperations.value[index], point)) return index
  }
  return null
}

function annotationContainsPoint(operation: CaptureOverlayAnnotationOperation, point: Point) {
  const stroke = Math.max(6, operationStrokeWidth(operation) * 2)
  if (operation.kind === 'rect') {
    return rectangleStrokeContainsPoint(operation, point, stroke)
  }
  if (operation.kind === 'mosaic' && !operation.points?.length) {
    return rectangleFillContainsPoint(operation, point, stroke)
  }
  if (operation.kind === 'line' || operation.kind === 'arrow') {
    return distanceToSegment(point, { x: operation.x, y: operation.y }, { x: operation.endX ?? operation.x, y: operation.endY ?? operation.y }) <= stroke
  }
  if (operation.kind === 'pen' || operation.kind === 'highlight' || operation.kind === 'eraser' || (operation.kind === 'mosaic' && operation.points?.length)) {
    const points = operation.points ?? [{ x: operation.x, y: operation.y }]
    return distanceToPolyline(point, points) <= Math.max(stroke, operation.kind === 'mosaic' ? Number(operation.pixelSize ?? 16) : 0)
  }
  if (operation.kind === 'text') {
    const bounds = textAnnotationBounds(operation)
    return point.x >= operation.x - 4 && point.x <= operation.x + bounds.width + 4 && point.y >= operation.y - 4 && point.y <= operation.y + bounds.height + 4
  }
  if (operation.kind === 'number') {
    return distanceBetween(point, { x: operation.x, y: operation.y }) <= Math.max(14, operationFontSize(operation)) + stroke
  }
  return false
}

function rectangleStrokeContainsPoint(operation: CaptureOverlayAnnotationOperation, point: Point, tolerance: number) {
  const bounds = annotationRectangleBounds(operation)
  const insideOuter = point.x >= bounds.left - tolerance
    && point.x <= bounds.right + tolerance
    && point.y >= bounds.top - tolerance
    && point.y <= bounds.bottom + tolerance
  if (!insideOuter) return false
  const insideInner = point.x > bounds.left + tolerance
    && point.x < bounds.right - tolerance
    && point.y > bounds.top + tolerance
    && point.y < bounds.bottom - tolerance
  return !insideInner
}

function rectangleFillContainsPoint(operation: CaptureOverlayAnnotationOperation, point: Point, tolerance: number) {
  const bounds = annotationRectangleBounds(operation)
  return point.x >= bounds.left - tolerance
    && point.x <= bounds.right + tolerance
    && point.y >= bounds.top - tolerance
    && point.y <= bounds.bottom + tolerance
}

function annotationRectangleBounds(operation: CaptureOverlayAnnotationOperation) {
  return {
    left: Math.min(operation.x, operation.x + Number(operation.width ?? 0)),
    right: Math.max(operation.x, operation.x + Number(operation.width ?? 0)),
    top: Math.min(operation.y, operation.y + Number(operation.height ?? 0)),
    bottom: Math.max(operation.y, operation.y + Number(operation.height ?? 0)),
  }
}

function distanceToPolyline(point: Point, points: Point[]) {
  if (!points.length) return Number.POSITIVE_INFINITY
  let distance = distanceBetween(point, points[0])
  for (let index = 1; index < points.length; index += 1) {
    distance = Math.min(distance, distanceToSegment(point, points[index - 1], points[index]))
  }
  return distance
}

function distanceToSegment(point: Point, start: Point, end: Point) {
  const dx = end.x - start.x
  const dy = end.y - start.y
  if (dx === 0 && dy === 0) return distanceBetween(point, start)
  const ratio = Math.max(0, Math.min(1, ((point.x - start.x) * dx + (point.y - start.y) * dy) / (dx * dx + dy * dy)))
  return distanceBetween(point, { x: start.x + ratio * dx, y: start.y + ratio * dy })
}

function distanceBetween(a: Point, b: Point) {
  return Math.hypot(a.x - b.x, a.y - b.y)
}

function nextNumberValue() {
  return annotationOperations.value.filter((operation) => operation.kind === 'number').length + 1
}

function pathLength(points: Point[]) {
  let length = 0
  for (let index = 1; index < points.length; index += 1) {
    length += Math.abs(points[index].x - points[index - 1].x) + Math.abs(points[index].y - points[index - 1].y)
  }
  return length
}

function roundPoint(point: Point): Point {
  return { x: Math.round(point.x), y: Math.round(point.y) }
}

function boundedAnnotationPoint(event: MouseEvent | PointerEvent) {
  const target = event.currentTarget as HTMLElement
  const bounds = target.getBoundingClientRect()
  return {
    x: Math.max(0, Math.min(bounds.width, event.clientX - bounds.left)),
    y: Math.max(0, Math.min(bounds.height, event.clientY - bounds.top)),
  }
}

function annotationToolLabel(tool: AnnotationTool) {
  if (tool === 'line') return '直线标注'
  if (tool === 'arrow') return '箭头标注'
  if (tool === 'pen') return '画笔'
  if (tool === 'highlight') return '荧光笔'
  if (tool === 'mosaic') return '马赛克'
  if (tool === 'text') return '文字'
  if (tool === 'number') return '序号'
  if (tool === 'eraser') return '橡皮擦'
  return '矩形标注'
}

function applySelectionRect(left: number, top: number, right: number, bottom: number) {
  const bounds = overlayImageBoundsInSurface()
  const x1 = Math.max(bounds.left, Math.min(bounds.left + bounds.width, left))
  const x2 = Math.max(bounds.left, Math.min(bounds.left + bounds.width, right))
  const y1 = Math.max(bounds.top, Math.min(bounds.top + bounds.height, top))
  const y2 = Math.max(bounds.top, Math.min(bounds.top + bounds.height, bottom))
  dragStart.value = { x: Math.min(x1, x2), y: Math.min(y1, y2) }
  dragEnd.value = { x: Math.max(x1, x2), y: Math.max(y1, y2) }
}

function cloneAnnotationOperation(operation: CaptureOverlayAnnotationOperation): CaptureOverlayAnnotationOperation {
  return {
    ...operation,
    points: operation.points?.map((point) => ({ ...point })),
  }
}

function mapSelectionToVisualRect(rect: { left: number; top: number; width: number; height: number }): VisualSelectionRect {
  const imageBounds = overlayImageBoundsInSurface()
  const left = clampNumber(rect.left - imageBounds.left, 0, imageBounds.width)
  const top = clampNumber(rect.top - imageBounds.top, 0, imageBounds.height)
  const right = clampNumber(rect.left + rect.width - imageBounds.left, left, imageBounds.width)
  const bottom = clampNumber(rect.top + rect.height - imageBounds.top, top, imageBounds.height)
  return {
    left: Math.round(left),
    top: Math.round(top),
    width: Math.max(1, Math.round(right - left)),
    height: Math.max(1, Math.round(bottom - top)),
    displayWidth: Math.max(1, Math.round(imageBounds.width)),
    displayHeight: Math.max(1, Math.round(imageBounds.height)),
  }
}

function mapSelectionToSourcePixels(current: CaptureOverlaySession, visualRect: VisualSelectionRect) {
  const sourceSize = overlaySourceSize(current)
  const displayRect = { left: 0, top: 0, width: visualRect.displayWidth, height: visualRect.displayHeight }
  return mapVisualSelectionToSourcePixels(visualRect, sourceSize, displayRect, displayRect)
}

function scaleAnnotationOperations(operations: CaptureOverlayAnnotationOperation[], scaleX: number, scaleY: number) {
  const scaleWidth = Math.max(1, (Math.abs(scaleX) + Math.abs(scaleY)) / 2)
  return operations.map((operation) => ({
    ...operation,
    x: Math.round(operation.x * scaleX),
    y: Math.round(operation.y * scaleY),
    width: operation.width === undefined ? undefined : Math.round(operation.width * scaleX),
    height: operation.height === undefined ? undefined : Math.round(operation.height * scaleY),
    endX: operation.endX === undefined ? undefined : Math.round(operation.endX * scaleX),
    endY: operation.endY === undefined ? undefined : Math.round(operation.endY * scaleY),
    strokeWidth: operation.strokeWidth === undefined ? undefined : Math.max(1, Math.round(operation.strokeWidth * scaleWidth)),
    pixelSize: operation.pixelSize === undefined ? undefined : Math.max(1, Math.round(operation.pixelSize * scaleWidth)),
    fontSize: operation.fontSize === undefined ? undefined : Math.max(1, Math.round(operation.fontSize * scaleWidth)),
    points: operation.points?.map((point) => ({ x: Math.round(point.x * scaleX), y: Math.round(point.y * scaleY) })),
  }))
}

async function renderAnnotatedSelectionPNG(sessionRect: { x: number; y: number; width: number; height: number }, operations: CaptureOverlayAnnotationOperation[]) {
  const current = session.value
  if (!current?.imageUrl || !operations.length) return ''
  const width = Math.max(1, Math.round(sessionRect.width))
  const height = Math.max(1, Math.round(sessionRect.height))
  const image = await loadImage(current.imageUrl)
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const context = canvas.getContext('2d')
  if (!context) return ''
  context.drawImage(
    image,
    Math.round(sessionRect.x),
    Math.round(sessionRect.y),
    width,
    height,
    0,
    0,
    width,
    height,
  )
  const baseCanvas = document.createElement('canvas')
  baseCanvas.width = width
  baseCanvas.height = height
  baseCanvas.getContext('2d')?.drawImage(canvas, 0, 0)
  for (const operation of operations) {
    drawCanvasOperation(context, baseCanvas, operation)
  }
  return canvas.toDataURL('image/png').replace(/^data:image\/png;base64,/, '')
}

function loadImage(src: string) {
  return new Promise<HTMLImageElement>((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve(image)
    image.onerror = () => reject(new Error('截图背景载入失败'))
    image.src = src
  })
}

function drawCanvasOperation(context: CanvasRenderingContext2D, baseCanvas: HTMLCanvasElement, operation: CaptureOverlayAnnotationOperation) {
  const strokeWidth = Math.max(1, Number(operation.strokeWidth ?? annotationThickness.value))
  const color = operation.color || annotationColor.value
  context.save()
  context.lineCap = 'round'
  context.lineJoin = 'round'
  context.strokeStyle = color
  context.fillStyle = color
  context.lineWidth = strokeWidth
  if (operation.kind === 'rect') {
    context.strokeRect(
      Math.round(operation.x) + 0.5,
      Math.round(operation.y) + 0.5,
      Math.round(operation.width ?? 0),
      Math.round(operation.height ?? 0),
    )
  } else if (operation.kind === 'line') {
    drawCanvasLine(context, operation.x, operation.y, operation.endX ?? operation.x, operation.endY ?? operation.y)
  } else if (operation.kind === 'arrow') {
    drawCanvasArrow(context, operation.x, operation.y, operation.endX ?? operation.x, operation.endY ?? operation.y, strokeWidth)
  } else if (operation.kind === 'pen') {
    drawCanvasPath(context, operation.points ?? [{ x: operation.x, y: operation.y }])
  } else if (operation.kind === 'highlight') {
    context.globalAlpha = 0.42
    context.lineWidth = Math.max(10, strokeWidth * 4)
    drawCanvasPath(context, operation.points ?? [{ x: operation.x, y: operation.y }])
  } else if (operation.kind === 'mosaic') {
    applyCanvasMosaic(context, operation)
  } else if (operation.kind === 'eraser') {
    applyCanvasEraser(context, baseCanvas, operation, strokeWidth)
  } else if (operation.kind === 'text') {
    drawCanvasText(context, operation)
  } else if (operation.kind === 'number') {
    drawCanvasNumber(context, operation)
  }
  context.restore()
}

function drawCanvasLine(context: CanvasRenderingContext2D, x1: number, y1: number, x2: number, y2: number) {
  context.beginPath()
  context.moveTo(x1, y1)
  context.lineTo(x2, y2)
  context.stroke()
}

function drawCanvasArrow(context: CanvasRenderingContext2D, x1: number, y1: number, x2: number, y2: number, strokeWidth: number) {
  drawCanvasLine(context, x1, y1, x2, y2)
  const angle = Math.atan2(y2 - y1, x2 - x1)
  const headLength = Math.max(12, strokeWidth * 4)
  context.beginPath()
  context.moveTo(x2, y2)
  context.lineTo(x2 - Math.cos(angle - Math.PI / 6) * headLength, y2 - Math.sin(angle - Math.PI / 6) * headLength)
  context.moveTo(x2, y2)
  context.lineTo(x2 - Math.cos(angle + Math.PI / 6) * headLength, y2 - Math.sin(angle + Math.PI / 6) * headLength)
  context.stroke()
}

function drawCanvasPath(context: CanvasRenderingContext2D, points: Point[]) {
  if (!points.length) return
  context.beginPath()
  context.moveTo(points[0].x, points[0].y)
  for (const point of points.slice(1)) {
    context.lineTo(point.x, point.y)
  }
  context.stroke()
}

function applyCanvasMosaic(context: CanvasRenderingContext2D, operation: CaptureOverlayAnnotationOperation) {
  const points = operation.points ?? []
  const pixelSize = Math.max(6, Number(operation.pixelSize ?? annotationThickness.value * 4))
  if (points.length > 1) {
    forEachPathSample(points, Math.max(4, pixelSize / 2), (point) => {
      mosaicRect(context, point.x - pixelSize, point.y - pixelSize, pixelSize * 2, pixelSize * 2, pixelSize)
    })
    return
  }
  mosaicRect(context, operation.x, operation.y, operation.width ?? pixelSize * 2, operation.height ?? pixelSize * 2, pixelSize)
}

function mosaicRect(context: CanvasRenderingContext2D, x: number, y: number, width: number, height: number, pixelSize: number) {
  const left = Math.max(0, Math.floor(x))
  const top = Math.max(0, Math.floor(y))
  const right = Math.min(context.canvas.width, Math.ceil(x + width))
  const bottom = Math.min(context.canvas.height, Math.ceil(y + height))
  for (let blockY = top; blockY < bottom; blockY += pixelSize) {
    for (let blockX = left; blockX < right; blockX += pixelSize) {
      const blockWidth = Math.min(pixelSize, right - blockX)
      const blockHeight = Math.min(pixelSize, bottom - blockY)
      const color = averageCanvasColor(context, blockX, blockY, blockWidth, blockHeight)
      context.fillStyle = color
      context.fillRect(blockX, blockY, blockWidth, blockHeight)
    }
  }
}

function averageCanvasColor(context: CanvasRenderingContext2D, x: number, y: number, width: number, height: number) {
  const data = context.getImageData(x, y, Math.max(1, width), Math.max(1, height)).data
  let red = 0
  let green = 0
  let blue = 0
  const count = data.length / 4
  for (let index = 0; index < data.length; index += 4) {
    red += data[index]
    green += data[index + 1]
    blue += data[index + 2]
  }
  return `rgb(${Math.round(red / count)}, ${Math.round(green / count)}, ${Math.round(blue / count)})`
}

function applyCanvasEraser(
  context: CanvasRenderingContext2D,
  baseCanvas: HTMLCanvasElement,
  operation: CaptureOverlayAnnotationOperation,
  strokeWidth: number,
) {
  const points = operation.points ?? [{ x: operation.x, y: operation.y }]
  const radius = Math.max(4, strokeWidth * 2)
  forEachPathSample(points, Math.max(2, radius / 2), (point) => {
    context.save()
    context.beginPath()
    context.arc(point.x, point.y, radius, 0, Math.PI * 2)
    context.clip()
    context.drawImage(baseCanvas, 0, 0)
    context.restore()
  })
}

function forEachPathSample(points: Point[], step: number, callback: (point: Point) => void) {
  if (!points.length) return
  callback(points[0])
  for (let index = 1; index < points.length; index += 1) {
    const start = points[index - 1]
    const end = points[index]
    const distance = Math.max(Math.abs(end.x - start.x), Math.abs(end.y - start.y), 1)
    const samples = Math.max(1, Math.ceil(distance / step))
    for (let sample = 1; sample <= samples; sample += 1) {
      callback({
        x: start.x + ((end.x - start.x) * sample) / samples,
        y: start.y + ((end.y - start.y) * sample) / samples,
      })
    }
  }
}

function drawCanvasText(context: CanvasRenderingContext2D, operation: CaptureOverlayAnnotationOperation) {
  const fontSize = Math.max(12, Number(operation.fontSize ?? 20))
  context.font = `${fontSize}px "Microsoft YaHei", "Segoe UI", sans-serif`
  context.textBaseline = 'top'
  const lines = wrapTextToLines(operation.text ?? '', operationTextMaxWidth(operation), fontSize, (value) => context.measureText(value).width)
  const lineHeight = textLineHeight(operation)
  lines.forEach((line, index) => {
    context.fillText(line, operation.x, operation.y + index * lineHeight)
  })
}

function drawCanvasNumber(context: CanvasRenderingContext2D, operation: CaptureOverlayAnnotationOperation) {
  const radius = Math.max(10, Number(operation.fontSize ?? 18))
  const label = String(operation.number ?? 1)
  context.beginPath()
  context.arc(operation.x, operation.y, radius, 0, Math.PI * 2)
  context.fillStyle = 'rgba(255, 255, 255, 0.92)'
  context.fill()
  context.stroke()
  context.font = `bold ${Math.max(12, radius)}px "Segoe UI", sans-serif`
  context.textAlign = 'center'
  context.textBaseline = 'middle'
  context.fillStyle = operation.color || annotationColor.value
  context.fillText(label, operation.x, operation.y + 0.5)
  context.textAlign = 'start'
}

async function copyPointerColor() {
  try {
    const pixel = samplePointerColor()
    if (!pixel) {
      showFeedback('取色失败')
      return
    }
    const text = formatPixelColor(pixel, colorFormat.value)
    await WailsClipboard.SetText(text)
    showFeedback(`颜色已复制: ${text}`)
  } catch {
    showFeedback('取色失败')
  }
}

function samplePointerColor() {
  const imageData = ensureSampleImageData()
  const current = session.value
  if (!imageData || !current) return null
  const x = Math.max(0, Math.min(imageData.width - 1, Math.round(sourcePointerX())))
  const y = Math.max(0, Math.min(imageData.height - 1, Math.round(sourcePointerY())))
  const offset = (y * imageData.width + x) * 4
  const data = imageData.data
  return { red: data[offset]!, green: data[offset + 1]!, blue: data[offset + 2]! }
}

function ensureSampleImageData() {
  const current = session.value
  if (!current?.imageUrl) return null
  if (sampleImageData && sampleImageSrc === current.imageUrl) return sampleImageData
  const imageElement = document.querySelector<HTMLImageElement>('.capture-overlay-image')
  if (!imageElement?.complete || !imageElement.naturalWidth || !imageElement.naturalHeight) return null
  sampleCanvas = document.createElement('canvas')
  sampleCanvas.width = imageElement.naturalWidth
  sampleCanvas.height = imageElement.naturalHeight
  sampleContext = sampleCanvas.getContext('2d', { willReadFrequently: true })
  sampleImageSrc = current.imageUrl
  if (!sampleContext) return null
  sampleContext.drawImage(imageElement, 0, 0)
  sampleImageData = sampleContext.getImageData(0, 0, sampleCanvas.width, sampleCanvas.height)
  // Release temporary backing canvas now that pixels are in typed-array memory.
  sampleCanvas = null
  sampleContext = null
  return sampleImageData
}

function sourcePointerX() {
  const current = session.value
  if (!current) return currentMousePoint.value.x
  const bounds = overlayImageBoundsInSurface()
  const sourceSize = overlaySourceSize(current)
  const scaleX = sourceSize.width / Math.max(1, bounds.width)
  return (currentMousePoint.value.x - bounds.left) * scaleX
}

function sourcePointerY() {
  const current = session.value
  if (!current) return currentMousePoint.value.y
  const bounds = overlayImageBoundsInSurface()
  const sourceSize = overlaySourceSize(current)
  const scaleY = sourceSize.height / Math.max(1, bounds.height)
  return (currentMousePoint.value.y - bounds.top) * scaleY
}

function formatPixelColor(pixel: { red: number; green: number; blue: number }, format: 'hex' | 'rgb') {
  if (format === 'hex') {
    return `#${[pixel.red, pixel.green, pixel.blue].map((value) => value.toString(16).padStart(2, '0')).join('').toUpperCase()}`
  }
  return `rgb(${pixel.red}, ${pixel.green}, ${pixel.blue})`
}

function handleWheel(event: WheelEvent) {
  if (!editMode.value || !hasSelection.value) return
  event.preventDefault()
  annotationThickness.value = Math.max(1, Math.min(24, annotationThickness.value + (event.deltaY < 0 ? 1 : -1)))
  showFeedback(`粗细 ${annotationThickness.value}`)
}

function svgPoints(points?: Point[]) {
  return (points ?? []).map((point) => `${point.x},${point.y}`).join(' ')
}

function operationColor(operation: CaptureOverlayAnnotationOperation) {
  return operation.color || annotationColor.value
}

function arrowMarkerId(color: string) {
  const normalized = color.replace(/[^a-zA-Z0-9]/g, '').toLowerCase() || 'default'
  return `capture-arrow-head-${normalized}`
}

function isHighLuminanceColor(color: string) {
  const match = /^#([0-9a-f]{6})$/i.exec(color.trim())
  if (!match) return false
  const hex = match[1]!
  const r = Number.parseInt(hex.slice(0, 2), 16) / 255
  const g = Number.parseInt(hex.slice(2, 4), 16) / 255
  const b = Number.parseInt(hex.slice(4, 6), 16) / 255
  const luminance = 0.2126 * r + 0.7152 * g + 0.0722 * b
  return luminance > 0.65
}

function operationStrokeWidth(operation: CaptureOverlayAnnotationOperation) {
  return Math.max(1, Number(operation.strokeWidth ?? annotationThickness.value))
}

function operationFontSize(operation: CaptureOverlayAnnotationOperation) {
  return Math.max(12, Number(operation.fontSize ?? 20))
}

function textWrapWidth(x: number) {
  const rect = selection.value
  if (!rect) return 260
  const available = Math.max(32, rect.width - x - 8)
  return Math.round(Math.min(360, available))
}

function operationTextMaxWidth(operation: CaptureOverlayAnnotationOperation) {
  const explicitWidth = Number(operation.width ?? 0)
  if (explicitWidth > 0) return Math.max(48, explicitWidth)
  return textWrapWidth(operation.x)
}

function textLineHeight(operation: CaptureOverlayAnnotationOperation) {
  return Math.round(operationFontSize(operation) * 1.25)
}

function wrappedTextLines(operation: CaptureOverlayAnnotationOperation) {
  return wrapTextToLines(operation.text ?? '', operationTextMaxWidth(operation), operationFontSize(operation))
}

function textAnnotationBounds(operation: CaptureOverlayAnnotationOperation) {
  const lines = wrappedTextLines(operation)
  const fontSize = operationFontSize(operation)
  const width = Math.min(
    operationTextMaxWidth(operation),
    Math.max(24, ...lines.map((line) => estimatedTextWidth(line, fontSize))),
  )
  return {
    width,
    height: Math.max(textLineHeight(operation), lines.length * textLineHeight(operation)),
  }
}

function textEditorStyle(editor: TextEditorState) {
  const fontSize = Math.max(16, 12 + annotationThickness.value * 3)
  return {
    left: `${editor.x}px`,
    top: `${editor.y}px`,
    width: `${editor.width}px`,
    color: annotationColor.value,
    fontSize: `${fontSize}px`,
    lineHeight: `${Math.round(fontSize * 1.25)}px`,
  }
}

function mosaicPreviewStyle(operation: CaptureOverlayAnnotationOperation) {
  return {
    left: `${Math.round(operation.x)}px`,
    top: `${Math.round(operation.y)}px`,
    width: `${Math.max(1, Math.round(operation.width ?? 1))}px`,
    height: `${Math.max(1, Math.round(operation.height ?? 1))}px`,
  }
}

function mosaicPreviewImageStyle(operation: CaptureOverlayAnnotationOperation) {
  const rect = selection.value
  const pixelSize = Math.max(4, Number(operation.pixelSize ?? annotationThickness.value * 4))
  if (!rect) return {}
  const imageBounds = overlayImageBoundsInSurface()
  const sourceX = rect.left - imageBounds.left + Number(operation.x ?? 0)
  const sourceY = rect.top - imageBounds.top + Number(operation.y ?? 0)
  return {
    left: `${-sourceX}px`,
    top: `${-sourceY}px`,
    width: `${Math.max(1, imageBounds.width / pixelSize)}px`,
    height: `${Math.max(1, imageBounds.height / pixelSize)}px`,
    transform: `scale(${pixelSize})`,
  }
}

function wrapTextToLines(text: string, maxWidth: number, fontSize: number, measure: (value: string) => number = (value) => estimatedTextWidth(value, fontSize)) {
  const paragraphs = text.replace(/\r\n?/g, '\n').split('\n')
  const lines: string[] = []
  for (const paragraph of paragraphs) {
    if (!paragraph) {
      lines.push('')
      continue
    }
    let line = ''
    for (const char of Array.from(paragraph)) {
      if (!line && !char.trim()) continue
      const candidate = `${line}${char}`
      if (line && measure(candidate) > maxWidth) {
        lines.push(line.trimEnd())
        line = char.trim() ? char : ''
      } else {
        line = candidate
      }
    }
    if (line) lines.push(line.trimEnd())
  }
  return lines.length ? lines : ['']
}

function estimatedTextWidth(value: string, fontSize: number) {
  return Array.from(value).reduce((width, char) => width + (char.charCodeAt(0) <= 0xff ? fontSize * 0.58 : fontSize), 0)
}

function defaultCaptureFilename() {
  const now = new Date()
  const stamp = [
    now.getFullYear(),
    String(now.getMonth() + 1).padStart(2, '0'),
    String(now.getDate()).padStart(2, '0'),
    String(now.getHours()).padStart(2, '0'),
    String(now.getMinutes()).padStart(2, '0'),
    String(now.getSeconds()).padStart(2, '0'),
  ].join('')
  return `fancun-capture-${stamp}.png`
}

function boundedPoint(event: PointerEvent) {
  const surface = overlaySurfaceRect()
  const bounds = overlayImageBoundsInSurface()
  const x = event.clientX - surface.left
  const y = event.clientY - surface.top
  return {
    x: Math.max(bounds.left, Math.min(bounds.left + bounds.width, x)),
    y: Math.max(bounds.top, Math.min(bounds.top + bounds.height, y)),
  }
}

function overlayViewport() {
  const bounds = overlaySurfaceRect()
  return {
    width: bounds.width || window.innerWidth || 1,
    height: bounds.height || window.innerHeight || 1,
  }
}

function overlaySourceSize(current: CaptureOverlaySession) {
  if (cachedImageNaturalSize) return cachedImageNaturalSize
  const image = document.querySelector<HTMLImageElement>('.capture-overlay-image')
  if (image?.naturalWidth && image.naturalHeight) {
    cachedImageNaturalSize = {
      width: image.naturalWidth,
      height: image.naturalHeight,
    }
    return cachedImageNaturalSize
  }
  const nativeBounds = sessionNativeBounds(current)
  return {
    width: Math.max(1, nativeBounds.width),
    height: Math.max(1, nativeBounds.height),
  }
}

function overlayImageRect() {
  if (cachedImageRect) return cachedImageRect
  const image = document.querySelector<HTMLImageElement>('.capture-overlay-image')
  const bounds = image?.getBoundingClientRect()
  if (bounds?.width && bounds.height) {
    cachedImageRect = { left: bounds.left, top: bounds.top, width: bounds.width, height: bounds.height }
    return cachedImageRect
  }
  return overlaySurfaceRect()
}

function overlayImageBoundsInSurface() {
  const image = overlayImageRect()
  const surface = overlaySurfaceRect()
  return {
    left: image.left - surface.left,
    top: image.top - surface.top,
    width: image.width || surface.width || window.innerWidth || 1,
    height: image.height || surface.height || window.innerHeight || 1,
  }
}

function overlaySurfaceRect() {
  if (cachedSurfaceRect) return cachedSurfaceRect
  const bounds = document.querySelector<HTMLElement>('.capture-overlay-surface')?.getBoundingClientRect()
  if (bounds?.width && bounds.height) {
    cachedSurfaceRect = { left: bounds.left, top: bounds.top, width: bounds.width, height: bounds.height }
    return cachedSurfaceRect
  }
  return {
    left: 0,
    top: 0,
    width: window.innerWidth || 1,
    height: window.innerHeight || 1,
  }
}

function sessionNativeBounds(current: CaptureOverlaySession): ScreenBounds {
  const bounds = current.nativeBounds
  if (bounds && bounds.width > 0 && bounds.height > 0) return bounds
  return current.bounds
}

function showFeedback(message: string) {
  feedback.value = message
  window.setTimeout(() => {
    if (feedback.value === message) feedback.value = ''
  }, 1800)
}

function clip(value: string, limit: number) {
  const text = value.trim().replace(/\s+/g, ' ')
  return text.length > limit ? `${text.slice(0, limit - 3)}...` : text
}

function clampNumber(value: number, min: number, max: number) {
  const lower = Math.min(min, max)
  const upper = Math.max(min, max)
  return Math.max(lower, Math.min(upper, value))
}
</script>

<template>
  <main
    class="capture-overlay-surface"
    aria-label="截图覆盖层"
    @pointerdown="beginSelection"
    @pointermove="moveSelection"
    @pointerup="endSelection"
    @pointercancel="endSelection"
    @lostpointercapture="cancelSelectionPointer"
    @contextmenu="handleContextMenu"
    @wheel="handleWheel"
  >
    <img
      v-if="session?.imageUrl"
      class="capture-overlay-image"
      :src="session.imageUrl"
      alt=""
      draggable="false"
      loading="eager"
      decoding="sync"
      fetchpriority="high"
      @load="handleOverlayImageLoad"
    />
    <div class="capture-overlay-dim" />
    <div v-if="session?.imageUrl" class="capture-magnifier" :style="magnifierStyle" aria-hidden="true">
      <div class="capture-magnifier-lens">
        <img class="capture-magnifier-image" :src="session.imageUrl" alt="" :style="magnifierImageStyle" draggable="false" />
        <span class="capture-magnifier-crosshair is-horizontal" />
        <span class="capture-magnifier-crosshair is-vertical" />
      </div>
      <div class="capture-magnifier-meta">
        <span class="capture-magnifier-swatch" :style="{ background: pointerHexText }" />
        <strong>{{ pointerColorText }}</strong>
        <small>{{ colorFormat.toUpperCase() }} · C 复制 · Shift 切换</small>
      </div>
    </div>

    <div v-if="isLoading" class="capture-overlay-toast">载入屏幕快照</div>
    <div v-else-if="!session" class="capture-overlay-toast">
      截图会话已失效
      <button type="button" @click.stop="closeWindow(false)">关闭</button>
    </div>

    <div
      v-if="selection"
      class="capture-selection"
      :class="{ 'is-ready': hasSelection, 'is-editing': editMode, 'is-drawing': isSelecting, 'is-resizing': isResizingSelection, 'has-editable-annotations': canMoveAnnotations }"
      :style="selectionStyle"
    >
      <span v-if="hasSelection" class="capture-selection-size">
        {{ Math.round(selection.width) }} x {{ Math.round(selection.height) }}
        <template v-if="annotationOperations.length"> · {{ annotationOperations.length }} 标注</template>
      </span>
      <div v-if="mosaicPreviewItems.length && session?.imageUrl" class="capture-mosaic-preview-layer" aria-hidden="true">
        <div
          v-for="{ operation, index } in mosaicPreviewItems"
          :key="`mosaic-preview-${index}`"
          :class="['capture-mosaic-preview', { 'is-selected': selectedAnnotationIndex === index }]"
          :style="mosaicPreviewStyle(operation)"
        >
          <img
            class="capture-mosaic-preview-image"
            :src="session.imageUrl"
            alt=""
            draggable="false"
            :style="mosaicPreviewImageStyle(operation)"
          />
        </div>
      </div>
      <svg
        v-if="annotationPreviewOperations.length"
        class="capture-annotation-layer"
        :viewBox="selectionViewBox"
        preserveAspectRatio="none"
      >
        <defs>
          <marker id="capture-arrow-head" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto" markerUnits="strokeWidth">
            <path d="M 0 0 L 8 4 L 0 8 z" fill="context-stroke" />
          </marker>
          <marker
            v-for="color in arrowMarkerColors"
            :key="color"
            :id="arrowMarkerId(color)"
            markerWidth="8"
            markerHeight="8"
            refX="7"
            refY="4"
            orient="auto"
            markerUnits="strokeWidth"
          >
            <path d="M 0 0 L 8 4 L 0 8 z" :fill="color" />
          </marker>
        </defs>
        <template v-for="(operation, index) in annotationPreviewOperations" :key="`${operation.kind}-${index}`">
          <rect
            v-if="operation.kind === 'rect'"
            :class="['capture-annotation-rect', { 'is-selected': selectedAnnotationIndex === index }]"
            :x="operation.x"
            :y="operation.y"
            :width="operation.width"
            :height="operation.height"
            :stroke="operationColor(operation)"
            :stroke-width="operationStrokeWidth(operation)"
          />
          <line
            v-else-if="operation.kind === 'line'"
            :class="['capture-annotation-line', { 'is-selected': selectedAnnotationIndex === index }]"
            :x1="operation.x"
            :y1="operation.y"
            :x2="operation.endX"
            :y2="operation.endY"
            :stroke="operationColor(operation)"
            :stroke-width="operationStrokeWidth(operation)"
          />
          <line
            v-else-if="operation.kind === 'arrow'"
            :class="['capture-annotation-arrow', { 'is-selected': selectedAnnotationIndex === index }]"
            :x1="operation.x"
            :y1="operation.y"
            :x2="operation.endX"
            :y2="operation.endY"
            :stroke="operationColor(operation)"
            :stroke-width="operationStrokeWidth(operation)"
            :marker-end="`url(#${arrowMarkerId(operationColor(operation))})`"
            :style="{ markerEnd: `url(#${arrowMarkerId(operationColor(operation))})` }"
          />
          <polyline
            v-else-if="operation.kind === 'pen'"
            :class="['capture-annotation-pen', { 'is-selected': selectedAnnotationIndex === index }]"
            :points="svgPoints(operation.points)"
            :stroke="operationColor(operation)"
            :stroke-width="operationStrokeWidth(operation)"
          />
          <polyline
            v-else-if="operation.kind === 'highlight'"
            :class="['capture-annotation-highlight', { 'is-selected': selectedAnnotationIndex === index }]"
            :points="svgPoints(operation.points)"
            :stroke="operationColor(operation)"
            :stroke-width="Math.max(10, operationStrokeWidth(operation) * 4)"
          />
          <polyline
            v-else-if="operation.kind === 'mosaic' && operation.points?.length"
            :class="['capture-annotation-mosaic-path', { 'is-selected': selectedAnnotationIndex === index }]"
            :points="svgPoints(operation.points)"
            :stroke-width="Math.max(10, operationStrokeWidth(operation) * 4)"
          />
          <polyline
            v-else-if="operation.kind === 'eraser'"
            :class="['capture-annotation-eraser', { 'is-selected': selectedAnnotationIndex === index }]"
            :points="svgPoints(operation.points)"
            :stroke-width="Math.max(8, operationStrokeWidth(operation) * 4)"
          />
          <text
            v-else-if="operation.kind === 'text'"
            :class="['capture-annotation-text', { 'is-selected': selectedAnnotationIndex === index }]"
            :x="operation.x"
            :y="operation.y"
            :fill="operationColor(operation)"
            :font-size="operationFontSize(operation)"
            dominant-baseline="text-before-edge"
          >
            <tspan
              v-for="(line, lineIndex) in wrappedTextLines(operation)"
              :key="`${index}-line-${lineIndex}`"
              :x="operation.x"
              :dy="lineIndex === 0 ? 0 : textLineHeight(operation)"
            >
              {{ line }}
            </tspan>
          </text>
          <g v-else-if="operation.kind === 'number'" :class="['capture-annotation-number', { 'is-selected': selectedAnnotationIndex === index }]">
            <circle
              :cx="operation.x"
              :cy="operation.y"
              :r="Math.max(12, operationFontSize(operation))"
              fill="rgba(255, 255, 255, 0.92)"
              :stroke="operationColor(operation)"
              :stroke-width="operationStrokeWidth(operation)"
            />
            <text
              :x="operation.x"
              :y="operation.y"
              :fill="operationColor(operation)"
              :font-size="operationFontSize(operation)"
              text-anchor="middle"
              dominant-baseline="central"
              font-weight="700"
            >
              {{ operation.number }}
            </text>
          </g>
        </template>
      </svg>
      <button
        v-for="handle in resizeHandles"
        :key="handle.anchor"
        class="capture-selection-handle"
        :class="`is-${handle.anchor}`"
        type="button"
        :title="handle.label"
        :aria-label="handle.label"
        @pointerdown.stop.prevent="beginResizeSelection(handle.anchor, $event)"
        @pointermove.stop.prevent="moveResizeSelection"
        @pointerup.stop.prevent="endResizeSelection"
        @pointercancel.stop.prevent="endResizeSelection"
        @lostpointercapture.stop.prevent="cancelResizeSelection"
      />
      <button
        v-if="canMoveAnnotations"
        class="capture-annotation-interaction-canvas"
        :class="{ 'is-hovering-annotation': hoveredAnnotationIndex !== null, 'is-moving-annotation': movingAnnotationPointerId !== null }"
        type="button"
        title="选择并拖动已有标注，双击文字可编辑"
        aria-label="选择并拖动已有标注"
        @pointerenter.stop="updateAnnotationHover"
        @pointerdown.stop="beginMoveAnnotation"
        @pointermove.stop="moveSelectedAnnotation"
        @pointerup.stop="endMoveAnnotation"
        @pointercancel.stop="endMoveAnnotation"
        @lostpointercapture.stop="cancelMoveAnnotation"
        @pointerleave.stop="clearAnnotationHover"
        @dblclick.stop.prevent="editTextAnnotationAtPoint"
      />
      <button
        v-if="editMode"
        class="capture-annotation-canvas"
        :class="{ 'is-hovering-annotation': hoveredAnnotationIndex !== null, 'is-moving-annotation': movingAnnotationPointerId !== null }"
        type="button"
        :title="annotationToolLabel(editTool)"
        :aria-label="annotationToolLabel(editTool)"
        @pointerdown.stop.prevent="beginAnnotation"
        @pointermove.stop="moveAnnotationCanvas"
        @pointerup.stop="endAnnotationCanvas"
        @pointercancel.stop="endAnnotationCanvas"
        @lostpointercapture.stop="cancelAnnotationCanvas"
        @pointerleave.stop="clearAnnotationHover"
      />
      <textarea
        v-if="textEditor"
        ref="textInputRef"
        v-model="textEditor.text"
        class="capture-text-editor"
        :class="{ 'is-dark-surface': isTextEditorDarkSurface }"
        :style="textEditorStyle(textEditor)"
        rows="2"
        @pointerdown.stop
        @keydown.enter.exact="handleTextEditorEnter"
        @keydown.escape.prevent.stop="textEditor = null"
        @blur="commitTextAnnotation"
      />
    </div>

    <div
      v-if="canShowToolbar"
      class="capture-overlay-toolbar"
      :class="{ 'is-dragging': toolbarDragPointerId !== null }"
      :style="toolbarStyle"
      @pointerdown.stop
    >
      <div class="capture-overlay-toolbar-row is-primary">
        <button
          class="capture-toolbar-drag-handle"
          type="button"
          title="拖动工具栏"
          aria-label="拖动工具栏"
          @pointerdown.stop.prevent="beginToolbarDrag"
          @pointermove.stop="moveToolbarDrag"
          @pointerup.stop.prevent="endToolbarDrag"
          @pointercancel.stop.prevent="endToolbarDrag"
          @lostpointercapture.stop.prevent="cancelToolbarDrag"
        >
          <Move :size="14" />
        </button>
        <div class="capture-overlay-tool-group">
          <button type="button" :disabled="isBusy" title="识别二维码" aria-label="识别二维码" @click="runSelectionAction('qr')">
            <QrCode :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'rect' }"
            :disabled="isBusy"
            title="矩形标注"
            aria-label="矩形标注"
            @click="toggleAnnotationTool('rect')"
          >
            <Square :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'arrow' }"
            :disabled="isBusy"
            title="箭头标注"
            aria-label="箭头标注"
            @click="toggleAnnotationTool('arrow')"
          >
            <ArrowUpRight :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'line' }"
            :disabled="isBusy"
            title="直线"
            aria-label="直线"
            @click="toggleAnnotationTool('line')"
          >
            <Minus :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'pen' }"
            :disabled="isBusy"
            title="画笔"
            aria-label="画笔"
            @click="toggleAnnotationTool('pen')"
          >
            <Pencil :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'highlight' }"
            :disabled="isBusy"
            title="荧光笔"
            aria-label="荧光笔"
            @click="toggleAnnotationTool('highlight')"
          >
            <Highlighter :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'mosaic' }"
            :disabled="isBusy"
            title="马赛克"
            aria-label="马赛克"
            @click="toggleAnnotationTool('mosaic')"
          >
            <Grid3X3 :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'text' }"
            :disabled="isBusy"
            title="文字"
            aria-label="文字"
            @click="toggleAnnotationTool('text')"
          >
            <Type :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'number' }"
            :disabled="isBusy"
            title="序号"
            aria-label="序号"
            @click="toggleAnnotationTool('number')"
          >
            <Hash :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': editMode && editTool === 'eraser' }"
            :disabled="isBusy"
            title="橡皮擦"
            aria-label="橡皮擦"
            @click="toggleAnnotationTool('eraser')"
          >
            <Eraser :size="14" />
          </button>
          <button
            type="button"
            :class="{ 'is-active': !editMode && selectedAnnotationIndex !== null }"
            :disabled="isBusy || !annotationOperations.length"
            title="选择/移动已有标注"
            aria-label="选择/移动已有标注"
            @click="activateAnnotationSelect"
          >
            <MousePointer2 :size="14" />
          </button>
          <button type="button" :disabled="isBusy" title="保存到截图历史" aria-label="保存到截图历史" @click="runSelectionAction('capture')">
            <Check :size="14" />
          </button>
          <button type="button" :disabled="isBusy" title="另存为" aria-label="另存为" @click="runSaveAsAction">
            <Save :size="14" />
          </button>
          <button type="button" :disabled="isBusy || !annotationOperations.length" title="撤销标注" aria-label="撤销标注" @click="undoAnnotation">
            <RotateCcw :size="14" />
          </button>
          <button type="button" :disabled="isBusy || !redoAnnotationOperations.length" title="重做标注" aria-label="重做标注" @click="redoAnnotation">
            <Redo2 :size="14" />
          </button>
          <button type="button" :disabled="isBusy || !annotationOperations.length" title="清空标注" aria-label="清空标注" @click="clearAnnotations">
            <CircleSlash2 :size="14" />
          </button>
          <button type="button" :disabled="isBusy || selectedAnnotationIndex === null" title="删除选中标注" aria-label="删除选中标注" @click="deleteSelectedAnnotation">
            <Trash2 :size="14" />
          </button>
          <button type="button" :disabled="isBusy" title="重新选择" aria-label="重新选择" @click="resetSelection">
            <X :size="14" />
          </button>
        </div>
        <div class="capture-overlay-action-group">
          <button type="button" :disabled="isBusy" title="复制到剪贴板 (Enter)" aria-label="复制到剪贴板" @click="runSelectionAction('copy')">
            <Copy :size="14" />
          </button>
          <button type="button" :disabled="isBusy" title="打码并复制 (Shift+Enter)" aria-label="打码并复制" @click="runSelectionAction('redact_copy')">
            <ShieldCheck :size="14" />
          </button>
          <button type="button" :disabled="isBusy" title="贴图 (P)" aria-label="贴图" @click="runSelectionAction('pin')">
            <Pin :size="14" />
          </button>
        </div>
      </div>
      <div class="capture-overlay-toolbar-row is-secondary">
        <div class="capture-color-strip" role="group" aria-label="标注颜色">
          <button
            v-for="color in colorPalette"
            :key="color"
            class="capture-color-swatch"
            :class="{ 'is-active': annotationColor === color }"
            type="button"
            :title="color"
            :style="{ '--swatch-color': color }"
            @click="annotationColor = color"
          />
        </div>
        <label class="capture-thickness-control" title="鼠标滚轮也可调节粗细">
          <span>粗细</span>
          <input v-model.number="annotationThickness" type="range" min="1" max="24" step="1" />
          <strong>{{ annotationThickness }}</strong>
        </label>
      </div>
    </div>

    <button class="capture-overlay-close" type="button" title="退出" aria-label="退出" @click.stop="closeWindow(true)">
      <X :size="16" />
    </button>

    <div class="capture-overlay-hint">
      <span>拖拽选择区域</span>
      <kbd>Enter</kbd>
      <span>复制</span>
      <kbd>P</kbd>
      <span>贴图</span>
      <kbd>Q</kbd>
      <span>扫码</span>
      <kbd>R/A/L</kbd>
      <span>框/箭头/线</span>
      <kbd>B/H/M</kbd>
      <span>画笔/荧光/马赛克</span>
      <kbd>T/N/E</kbd>
      <span>文字/序号/橡皮</span>
      <kbd>V</kbd>
      <span>选标注</span>
      <kbd>Del</kbd>
      <span>删标注</span>
      <kbd>C</kbd>
      <span>取色</span>
      <kbd>Shift</kbd>
      <span>{{ pointerRgbText }} / {{ pointerHexText }}</span>
      <kbd>Ctrl+S</kbd>
      <span>另存</span>
      <kbd>Esc</kbd>
      <span>退出</span>
    </div>

    <div v-if="feedback" class="capture-overlay-feedback">{{ feedback }}</div>
  </main>
</template>
