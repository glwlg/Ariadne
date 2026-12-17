<script setup lang="ts">
import '../../styles/views/network-mini.css'
import { ArrowDown, ArrowUp } from '@lucide/vue'
import { computed, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import { useAppShellStore } from '../../stores/appShell'
import { connectNetworkTelemetry } from '../../services/networkTelemetry'
import type { NetworkTrafficSnapshot } from '../../types/fancun'

const appShell = useAppShellStore()
const snapshot = shallowRef<NetworkTrafficSnapshot | null>(null)
const connection = ref<'stopped' | 'connecting' | 'connected' | 'disconnected'>('stopped')
const trafficError = ref('')
let stopStream: (() => void) | null = null

const primaryAdapter = computed(() => {
  const adapters = snapshot.value?.adapters ?? []
  return adapters.find((item) => item.operational) ?? adapters[0] ?? null
})
const primaryName = computed(() => primaryAdapter.value?.alias || primaryAdapter.value?.name || '未检测到网卡')
const downloadRate = computed(() => connection.value === 'connected' ? formatRate(snapshot.value?.downloadBytesPerSecond ?? 0) : '—')
const uploadRate = computed(() => connection.value === 'connected' ? formatRate(snapshot.value?.uploadBytesPerSecond ?? 0) : '—')
const windowTitle = computed(() => trafficError.value || `${primaryName.value} 上传 ${uploadRate.value} / 下载 ${downloadRate.value}`)

function startPolling() {
  if (stopStream !== null) return
  connection.value = 'connecting'
  trafficError.value = ''
  try {
    stopStream = connectNetworkTelemetry(
      'traffic',
      (frame) => {
        if (!frame.traffic) return
        snapshot.value = frame.traffic
      },
      (message) => {
        stopStream = null
        connection.value = 'disconnected'
        trafficError.value = message
      },
      undefined,
      () => {
        connection.value = 'connected'
      },
    )
  } catch (error) {
    stopStream = null
    connection.value = 'disconnected'
    trafficError.value = error instanceof Error ? error.message : String(error)
  }
}

function stopPolling() {
  stopStream?.()
  stopStream = null
  connection.value = 'stopped'
  trafficError.value = ''
}

onMounted(() => {
  startPolling()
})

onUnmounted(() => {
  stopPolling()
})

function openCenter() {
  appShell.openNetworkMonitor()
}

function formatRate(value: number) {
  return `${formatBytes(value)}/s`
}

function formatBytes(value: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let next = Math.max(0, Number(value) || 0)
  let index = 0
  while (next >= 1024 && index < units.length - 1) {
    next /= 1024
    index++
  }
  if (index === 0) return `${Math.round(next)} ${units[index]}`
  return `${next.toFixed(next >= 100 ? 0 : 1)} ${units[index]}`
}
</script>

<template>
  <main class="network-mini-root" aria-label="任务栏网速监控" :title="windowTitle" @dblclick="openCenter">
    <section class="network-mini-shell">
      <button v-if="connection === 'disconnected'" type="button" class="network-mini-reconnect" @click.stop="startPolling()" @dblclick.stop>
        重新连接
      </button>
      <div v-else class="network-mini-row is-upload">
        <ArrowUp :size="11" />
        <strong>{{ uploadRate }}</strong>
      </div>
      <div class="network-mini-row is-download">
        <ArrowDown :size="11" />
        <strong>{{ downloadRate }}</strong>
      </div>
    </section>
  </main>
</template>

<style scoped>
.network-mini-reconnect { border: 0; padding: 0; background: transparent; color: inherit; font: inherit; font-size: 10px; cursor: pointer; }
.network-mini-reconnect:focus-visible { outline: 1px solid var(--ring); }
</style>
