import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Clipboard } from '@wailsio/runtime'
import { executeAirPlay, getAirPlayDiagnostics, getAirPlayStatus } from '../services/airplayApi'
import type { ActionResult } from '../types/fancun'
import type { AirPlayCommand, AirPlayStatus } from '../types/airplay'

export function useAirPlay() {
  const status = ref<AirPlayStatus | null>(null)
  const error = ref('')
  const pending = ref<AirPlayCommand | ''>('')
  const refreshing = ref(false)
  const feedback = ref<ActionResult | null>(null)
  const copyingDiagnostics = ref(false)
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let feedbackTimer: ReturnType<typeof setTimeout> | undefined

  function clearFeedbackTimer() {
    if (feedbackTimer !== undefined) {
      clearTimeout(feedbackTimer)
      feedbackTimer = undefined
    }
  }

  function setFeedback(next: ActionResult | null) {
    clearFeedbackTimer()
    if (next && next.ok && (error.value || status.value?.lastError)) {
      feedback.value = null
      return
    }
    feedback.value = next
    if (next && next.ok) {
      feedbackTimer = setTimeout(() => {
        feedbackTimer = undefined
        if (feedback.value === next) {
          feedback.value = null
        }
      }, 3000)
    }
  }

  const stateLabel = computed(() => {
    if (error.value) return '状态读取失败'
    const current = status.value
    if (!current) return '正在读取状态'
    if (!current.ready) return '投屏不可用'
    if (!current.running) return '未启动'
    if (current.phase === 'mirroring') return '正在投屏'
    if (current.phase === 'disconnected') return '连接已断开'
    return '等待 iPhone 连接'
  })

  async function refresh() {
    if (refreshing.value || disposed) return
    refreshing.value = true
    try {
      status.value = await getAirPlayStatus()
      error.value = ''
      if (status.value?.lastError && feedback.value?.ok) {
        setFeedback(null)
      }
    } catch (cause) {
      error.value = `读取投屏状态失败：${String(cause)}`
      if (feedback.value?.ok) {
        setFeedback(null)
      }
    } finally {
      refreshing.value = false
    }
  }

  async function run(command: AirPlayCommand) {
    if (pending.value) return
    pending.value = command
    setFeedback(null)
    try {
      setFeedback(await executeAirPlay(command))
    } catch (cause) {
      setFeedback({ ok: false, message: `操作失败：${String(cause)}` })
    } finally {
      pending.value = ''
      await refresh()
    }
  }

  async function copy(text: string, label: string) {
    try {
      await Clipboard.SetText(text)
      setFeedback({ ok: true, message: `已复制${label}` })
    } catch (cause) {
      setFeedback({ ok: false, message: `复制失败：${String(cause)}` })
    }
  }

  async function copyDiagnostics() {
    if (copyingDiagnostics.value) return
    copyingDiagnostics.value = true
    try {
      await copy(await getAirPlayDiagnostics(), '投屏诊断')
    } catch (cause) {
      setFeedback({ ok: false, message: `读取诊断失败：${String(cause)}` })
    } finally {
      copyingDiagnostics.value = false
    }
  }

  async function poll() {
    if (disposed) return
    if (!document.hidden && !pending.value) await refresh()
    if (!disposed) {
      const intervalMs = status.value?.running ? 1500 : 5000
      timer = setTimeout(poll, intervalMs)
    }
  }

  onMounted(() => { void poll() })
  onBeforeUnmount(() => {
    disposed = true
    clearTimeout(timer)
    clearFeedbackTimer()
  })

  return { status, error, pending, refreshing, feedback, stateLabel, refresh, run, copy, copyingDiagnostics, copyDiagnostics }
}
