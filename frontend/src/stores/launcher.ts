import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import { Clipboard } from '@wailsio/runtime'
import {
  createFancunSearchRequest,
  executeFancunAction,
  isSearchCancelled,
  recordResultUse,
  setResultFavorite,
  type FancunSearchRequest,
} from '../services/fancunApi'
import { useAppShellStore } from './appShell'
import { toolViewForCommand } from '../lib/toolWindows'
import type { ActionResult, PreviewAction, SearchResponse, SearchResult } from '../types/fancun'

const SEARCH_DEBOUNCE_MS = 90

export const useLauncherStore = defineStore('launcher', () => {
  const query = ref('')
  const results = shallowRef<SearchResult[]>([])
  const selectedId = ref('')
  const lastAction = ref<ActionResult | null>(null)
  const elapsedMs = ref(0)
  const totalResults = ref(0)
  const isSearching = ref(false)
  const pendingConfirmationKey = ref('')
  let activeSearchRequest: FancunSearchRequest | null = null
  let searchRequestSerial = 0
  let selectionRevision = 0
  let pendingConfirmationTimer: number | undefined
  let lastActionTimer: number | undefined
  let searchDebounceTimer: number | undefined
  const isExpanded = computed(() => query.value.trim().length > 0 || results.value.length > 0 || Boolean(lastAction.value))
  const feedbackTone = computed<'success' | 'confirmation' | 'danger'>(() => {
    if (!lastAction.value) return 'success'
    if (lastAction.value.requiresConfirmation) return 'confirmation'
    return lastAction.value.ok ? 'success' : 'danger'
  })

  const selectedResult = computed(() => {
    return results.value.find((result) => result.id === selectedId.value) ?? results.value[0] ?? null
  })
  const resultCountLabel = computed(() => {
    const shown = results.value.length
    const total = Math.max(totalResults.value, shown)
    return total > shown ? `显示 ${shown} / ${total} 项` : `${shown} 项`
  })

  function select(id: string) {
    selectionRevision++
    selectedId.value = id
  }

  function moveSelection(delta: number) {
    selectionRevision++
    if (!results.value.length) {
      selectedId.value = ''
      return
    }

    const index = Math.max(
      0,
      results.value.findIndex((result) => result.id === selectedId.value),
    )
    const next = (index + delta + results.value.length) % results.value.length
    selectedId.value = results.value[next].id
  }

  function setLastAction(result: ActionResult, durationMs = 1400) {
    clearLastActionTimer()
    lastAction.value = result
    const effectiveDuration = result.requiresConfirmation
      ? Math.max(durationMs, 5000)
      : result.ok
        ? durationMs
        : Math.max(durationMs, 5000)
    lastActionTimer = window.setTimeout(() => {
      lastActionTimer = undefined
      if (lastAction.value === result) {
        lastAction.value = null
      }
    }, effectiveDuration)
  }

  function clearLastActionTimer() {
    if (lastActionTimer !== undefined) {
      window.clearTimeout(lastActionTimer)
      lastActionTimer = undefined
    }
  }

  function clearLastAction() {
    clearLastActionTimer()
    lastAction.value = null
  }

  function clearSearchDebounceTimer() {
    if (searchDebounceTimer !== undefined) {
      window.clearTimeout(searchDebounceTimer)
      searchDebounceTimer = undefined
    }
  }

  async function triggerAction(action: PreviewAction) {
    const activeResult = selectedResult.value
    const resultId = String(action.payload?.targetId ?? activeResult?.id ?? '')
    const command = String(action.payload?.command ?? '')
    const confirmationKey = actionConfirmationKey(action, activeResult)

    try {
      if (action.id === 'prepare_command' || (action.kind === 'run' && activeResult?.type === 'plugin_trigger')) {
        if (command) {
          await applyCommandSuggestion(command.endsWith(' ') ? command : `${command} `)
          return
        }
      }

      if (action.id === 'open_tool' || action.id === 'open_mini' || action.id === 'open_center') {
        const appShell = useAppShellStore()
        let opened = false
        if (command === 'open_capture_overlay') {
          const { openCaptureOverlay } = await import('../services/captureOverlayApi')
          const response = await openCaptureOverlay()
          setLastAction(
            { ok: response.ok, message: response.message || (response.ok ? '已打开截图覆盖层' : '打开截图覆盖层失败') },
            action.feedback?.durationMs ?? 1400,
          )
          return
        }
        const view = toolViewForCommand(command)
        if (view) opened = await appShell.openView(view)
        setLastAction(
          opened
            ? { ok: true, message: action.feedback?.successLabel ?? `${action.label} 已打开` }
            : { ok: false, message: `${action.label} 打开失败：工具窗口服务不可用` },
          action.feedback?.durationMs ?? 1400,
        )
        return
      }

      if ((action.id === 'capture_pin' || action.id === 'capture_unpin') && action.payload?.captureId) {
        const captureId = String(action.payload.captureId)
        const { toggleCapturePin } = await import('../services/captureApi')
        const nextStatus = await toggleCapturePin(captureId)
        const saveErr = nextStatus?.lastSaveError
        setLastAction(
          saveErr
            ? { ok: false, message: `置顶操作失败：${saveErr}` }
            : { ok: true, message: action.feedback?.successLabel ?? (action.id === 'capture_pin' ? '已置顶' : '已取消置顶') },
          action.feedback?.durationMs ?? 1400,
        )
        await refreshResults()
        return
      }

      if (action.id === 'pin_capture_image' && action.payload?.captureId) {
        const captureId = String(action.payload.captureId)
        const { openPinnedCapture } = await import('../services/pinnedImageApi')
        const response = await openPinnedCapture(captureId)
        setLastAction(
          { ok: response.ok, message: response.message || (response.ok ? '已创建贴图' : '创建贴图失败') },
          action.feedback?.durationMs ?? 1400,
        )
        if (response.ok && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        return
      }

      if (action.id === 'recognize_qr' && action.payload?.captureId) {
        const captureId = String(action.payload.captureId)
        const { decodeCaptureQRCode } = await import('../services/qrScanApi')
        const result = await decodeCaptureQRCode(captureId)
        if (result.ok && result.text) {
          const copied = await writeClipboardText(result.text)
          setLastAction(
            {
              ok: copied,
              message: copied ? `已识别并复制二维码: ${clip(result.text, 42)}` : `已识别二维码: ${clip(result.text, 42)}`,
            },
            action.feedback?.durationMs ?? 1800,
          )
        } else {
          setLastAction({ ok: false, message: result.error || '未识别到二维码' }, action.feedback?.durationMs ?? 1800)
        }
        return
      }

      if (action.id === 'pin_qr' && action.payload?.text) {
        const { openPinnedQRText } = await import('../services/pinnedImageApi')
        const response = await openPinnedQRText(String(action.payload.text))
        setLastAction(
          { ok: response.ok, message: response.message || (response.ok ? '已创建贴图' : '创建贴图失败') },
          action.feedback?.durationMs ?? 1400,
        )
        if (response.ok && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        return
      }

      if (action.id === 'image_index_recent') {
        const limit = Number(action.payload?.limit ?? 30)
        const { indexRecentImages } = await import('../services/imageIndexApi')
        const response = await indexRecentImages({ limit })
        setLastAction(
          {
            ok: response.ok,
            message: response.ok
              ? `已索引 ${response.indexed} 张，跳过 ${response.skipped} 张`
              : `图片索引失败 ${response.failed} 张${response.lastError ? `：${response.lastError}` : ''}`,
          },
          action.feedback?.durationMs ?? 1800,
        )
        if (response.ok && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        await refreshResults()
        return
      }

      if ((action.id === 'favorite' || action.id === 'unfavorite') && resultId) {
        const favorite = Boolean(action.payload?.favorite)
        const saved = await setResultFavorite(resultId, favorite)
        setLastAction(
          {
            ok: saved,
            message: saved ? (action.feedback?.successLabel ?? (favorite ? '已收藏' : '已取消收藏')) : '收藏失败',
          },
          action.feedback?.durationMs ?? 1400,
        )
        await refreshResults()
        return
      }

      if ((action.id === 'clipboard_pin' || action.id === 'clipboard_unpin') && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        const { toggleClipboardPin } = await import('../services/clipboardApi')
        const nextStatus = await toggleClipboardPin(clipboardId)
        const saveErr = nextStatus?.lastSaveError
        setLastAction(
          saveErr
            ? { ok: false, message: `置顶操作失败：${saveErr}` }
            : { ok: true, message: action.feedback?.successLabel ?? (action.id === 'clipboard_pin' ? '已置顶' : '已取消置顶') },
          action.feedback?.durationMs ?? 1400,
        )
        await refreshResults()
        return
      }

      if (action.id === 'clipboard_delete' && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        if (pendingConfirmationKey.value !== confirmationKey) {
          setPendingConfirmation(confirmationKey, action)
          setLastAction(
            { ok: false, message: '再次点击确认：删除剪贴板记录', requiresConfirmation: true },
            confirmationTimeoutMs(action),
          )
          return
        }
        clearPendingConfirmation()
        const { deleteClipboardEntry } = await import('../services/clipboardApi')
        const nextStatus = await deleteClipboardEntry(clipboardId)
        const saveErr = nextStatus?.lastSaveError
        setLastAction(
          saveErr
            ? { ok: false, message: `删除失败：${saveErr}` }
            : { ok: true, message: action.feedback?.successLabel ?? '已删除' },
          action.feedback?.durationMs ?? 1400,
        )
        await refreshResults()
        return
      }

      if (action.id === 'clear_unpinned') {
        if (pendingConfirmationKey.value !== confirmationKey) {
          setPendingConfirmation(confirmationKey, action)
          const label = command.startsWith('capture:') ? '清空未置顶捕获历史' : '清空未置顶剪贴板历史'
          setLastAction(
            { ok: false, message: `再次点击确认：${label}`, requiresConfirmation: true },
            confirmationTimeoutMs(action),
          )
          return
        }
        clearPendingConfirmation()
        if (command === 'clipboard:clear_unpinned') {
          const { clearUnpinnedClipboardEntries } = await import('../services/clipboardApi')
          const nextStatus = await clearUnpinnedClipboardEntries()
          const saveErr = nextStatus?.lastSaveError
          setLastAction(
            saveErr
              ? { ok: false, message: `清理失败：${saveErr}` }
              : { ok: true, message: action.feedback?.successLabel ?? '已清空未置顶剪贴板历史' },
            action.feedback?.durationMs ?? 1400,
          )
          await refreshResults()
          return
        }
        if (command === 'capture:clear_unpinned') {
          const { clearUnpinnedCaptureEntries } = await import('../services/captureApi')
          const nextStatus = await clearUnpinnedCaptureEntries()
          const saveErr = nextStatus?.lastSaveError
          setLastAction(
            saveErr
              ? { ok: false, message: `清理失败：${saveErr}` }
              : { ok: true, message: action.feedback?.successLabel ?? '已清空未置顶捕获历史' },
            action.feedback?.durationMs ?? 1400,
          )
          await refreshResults()
          return
        }
        setLastAction({ ok: false, message: '不支持的清理命令' }, 1800)
        return
      }

      if (action.id === 'recognize_clipboard_qr' && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        const { decodeClipboardImageQRCode } = await import('../services/clipboardApi')
        const result = await decodeClipboardImageQRCode(clipboardId)
        if (result.ok && result.text) {
          const copied = await writeClipboardText(result.text)
          setLastAction(
            {
              ok: copied,
              message: copied ? `已识别并复制二维码: ${clip(result.text, 42)}` : `已识别二维码: ${clip(result.text, 42)}`,
            },
            action.feedback?.durationMs ?? 1800,
          )
          if (activeResult?.id) {
            void recordResultUse(activeResult.id)
          }
        } else {
          setLastAction({ ok: false, message: result.error || '未识别到二维码' }, action.feedback?.durationMs ?? 1800)
        }
        return
      }

      if (action.id === 'clipboard_image_to_capture' && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        const { addClipboardImageToCapture } = await import('../services/clipboardApi')
        const nextStatus = await addClipboardImageToCapture(clipboardId)
        const err = nextStatus?.lastCaptureError || nextStatus?.lastSaveError
        setLastAction(
          err
            ? { ok: false, message: `加入截图历史失败：${err}` }
            : { ok: true, message: action.feedback?.successLabel ?? '已加入截图历史' },
          action.feedback?.durationMs ?? 1400,
        )
        if (!err && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        return
      }

      if (action.id === 'pin_clipboard_image' && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        const { openPinnedClipboardImage } = await import('../services/pinnedImageApi')
        const response = await openPinnedClipboardImage(clipboardId)
        setLastAction(
          { ok: response.ok, message: response.message || (response.ok ? '已创建贴图' : '创建贴图失败') },
          action.feedback?.durationMs ?? 1400,
        )
        if (response.ok && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        return
      }

      if (action.id === 'copy_clipboard_image' && action.payload?.clipboardId) {
        const clipboardId = String(action.payload.clipboardId)
        const { copyClipboardImage } = await import('../services/clipboardApi')
        const response = await copyClipboardImage(clipboardId)
        setLastAction(response, action.feedback?.durationMs ?? 1400)
        if (response.ok && activeResult?.id) {
          void recordResultUse(activeResult.id)
        }
        return
      }

      if (action.id === 'run_workflow' && action.payload?.workflowId) {
        const workflowId = String(action.payload.workflowId)
        const input = String(action.payload.input ?? '')
        const confirmed = pendingConfirmationKey.value === confirmationKey
        let clipboardText = ''
        try {
          clipboardText = await Clipboard.Text()
        } catch {
          clipboardText = ''
        }
        const { runWorkflow } = await import('../services/workflowApi')
        const result = await runWorkflow({ workflowId, input, clipboardText, confirmed })
        if (result.ok && result.output) {
          const copied = await writeClipboardText(result.output)
          setLastAction(
            {
              ok: copied,
              message: copied ? `${result.message}，结果已复制` : `${result.message}，复制失败`,
            },
            action.feedback?.durationMs ?? 1800,
          )
          if (copied) {
            const outputText = result.output
            void import('../services/clipboardApi').then(({ addClipboardText }) => addClipboardText(outputText, 'workflow'))
            if (activeResult?.id) {
              void recordResultUse(activeResult.id)
            }
          }
        } else {
          setLastAction(
            {
              ok: false,
              message: result.message,
              requiresConfirmation: result.requiresConfirmation,
              riskReasons: result.riskReasons,
            },
            result.requiresConfirmation ? confirmationTimeoutMs(action) : (action.feedback?.durationMs ?? 1800),
          )
        }
        if (result.requiresConfirmation) {
          setPendingConfirmation(confirmationKey, action)
        } else {
          clearPendingConfirmation()
        }
        return
      }

      if (action.kind === 'copy') {
        const text = String(action.payload?.text ?? activeResult?.detail ?? activeResult?.title ?? '')
        const copied = await writeClipboardText(text)
        const response = await executeFancunAction(action)
        setLastAction(
          copied ? response : { ok: false, message: '复制失败' },
          action.feedback?.durationMs ?? 1400,
        )
        if (copied && activeResult?.id) {
          void recordResultUse(activeResult.id)
          void import('../services/clipboardApi').then(({ addClipboardText }) => addClipboardText(text, 'action'))
        }
        return
      }

      const actionToExecute = pendingConfirmationKey.value === confirmationKey
        ? { ...action, payload: { ...(action.payload ?? {}), confirmed: true, confirm: true } }
        : action
      const response = await executeFancunAction(actionToExecute)
      setLastAction(
        response,
        response.requiresConfirmation ? confirmationTimeoutMs(action) : (action.feedback?.durationMs ?? 1400),
      )
      if (response.requiresConfirmation) {
        setPendingConfirmation(confirmationKey, action)
      } else {
        clearPendingConfirmation()
      }
      if (response.ok && activeResult?.id) {
        void recordResultUse(activeResult.id)
      }
    } catch (error) {
      setLastAction({
        ok: false,
        message: error instanceof Error && error.message.trim() ? error.message.trim() : `${action.label} 执行失败`,
      })
    }
  }

  async function writeClipboardText(text: string) {
    try {
      await Clipboard.SetText(text)
      return true
    } catch {
      try {
        if (navigator.clipboard?.writeText) {
          await navigator.clipboard.writeText(text)
          return true
        }
      } catch {
        return false
      }
    }
    return false
  }

  function runPrimaryAction() {
    const primary = selectedResult.value?.actions[0]
    if (primary) {
      void triggerAction(primary)
    }
  }

  async function refreshResults(value = query.value) {
    clearSearchDebounceTimer()
    const requestSerial = ++searchRequestSerial
    activeSearchRequest?.cancel('superseded')
    activeSearchRequest = null
    clearPendingConfirmation()
    query.value = value
    if (!value.trim()) {
      results.value = []
      selectedId.value = ''
      elapsedMs.value = 0
      totalResults.value = 0
      isSearching.value = false
      return
    }

    isSearching.value = true
    const initialSelectionRevision = selectionRevision
    const applyResponse = (response: SearchResponse) => {
      if (requestSerial !== searchRequestSerial || query.value !== value) return
      const selection = selectionRevision !== initialSelectionRevision ? selectedId.value : ''
      results.value = response.results
      elapsedMs.value = response.elapsedMs
      totalResults.value = response.totalResults ?? response.results.length
      selectedId.value = results.value.some((result) => result.id === selection) ? selection : (results.value[0]?.id ?? '')
    }
    const request = createFancunSearchRequest(value, applyResponse)
    activeSearchRequest = request
    let response: SearchResponse
    try {
      response = await request.promise
    } catch (error) {
      if (isSearchCancelled(error)) {
        return
      }
      if (requestSerial === searchRequestSerial) {
        results.value = []
        selectedId.value = ''
        elapsedMs.value = 0
        totalResults.value = 0
      }
      return
    } finally {
      if (requestSerial === searchRequestSerial) {
        activeSearchRequest = null
        isSearching.value = false
      }
    }

    applyResponse(response)
  }

  function setQuery(value: string) {
    clearSearchDebounceTimer()
    query.value = value
    if (!value.trim()) {
      void refreshResults(value)
      return
    }
    isSearching.value = true
    searchDebounceTimer = window.setTimeout(() => {
      searchDebounceTimer = undefined
      void refreshResults(value)
    }, SEARCH_DEBOUNCE_MS)
  }

  async function applyCommandSuggestion(value: string) {
    clearLastAction()
    clearPendingConfirmation()
    await refreshResults(value)
  }

  function setPendingConfirmation(key: string, action: PreviewAction) {
    clearPendingConfirmation()
    pendingConfirmationKey.value = key
    pendingConfirmationTimer = window.setTimeout(() => {
      if (pendingConfirmationKey.value === key) {
        pendingConfirmationKey.value = ''
      }
    }, confirmationTimeoutMs(action))
  }

  function clearPendingConfirmation() {
    pendingConfirmationKey.value = ''
    if (pendingConfirmationTimer !== undefined) {
      window.clearTimeout(pendingConfirmationTimer)
      pendingConfirmationTimer = undefined
    }
  }

  function clearTransientState() {
    clearPendingConfirmation()
    clearLastAction()
  }

  function reset() {
    clearSearchDebounceTimer()
    searchRequestSerial++
    activeSearchRequest?.cancel('reset')
    activeSearchRequest = null
    clearPendingConfirmation()
    clearLastAction()
    query.value = ''
    results.value = []
    selectedId.value = ''
    elapsedMs.value = 0
    totalResults.value = 0
    isSearching.value = false
  }

  return {
    query,
    selectedId,
    selectedResult,
    results,
    totalResults,
    resultCountLabel,
    isExpanded,
    isSearching,
    lastAction,
    feedbackTone,
    elapsedMs,
    setQuery,
    applyCommandSuggestion,
    clearTransientState,
    reset,
    clearLastAction,
    select,
    moveSelection,
    runPrimaryAction,
    triggerAction,
    refreshResults,
  }
})

function actionConfirmationKey(action: PreviewAction, result: SearchResult | null) {
  return [
    result?.id ?? '',
    action.id,
    action.kind,
    String(action.payload?.command ?? ''),
    String(action.payload?.arguments ?? ''),
    String(action.payload?.workingDir ?? ''),
    String(action.payload?.workflowId ?? ''),
    String(action.payload?.input ?? ''),
  ].join('|')
}

function confirmationTimeoutMs(action?: PreviewAction) {
  const requested = action?.feedback?.durationMs ?? 0
  return Math.max(5000, requested + 2600)
}

function clip(text: string, max: number) {
  const normalized = text.replace(/\s+/g, ' ').trim()
  return normalized.length > max ? `${normalized.slice(0, max - 3)}...` : normalized
}
