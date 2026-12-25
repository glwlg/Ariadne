<script setup lang="ts">
import { CheckCircle2, Play, X, XCircle } from '@lucide/vue'
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import FancunButton from '../ui/FancunButton.vue'
import { useAPITestingStore } from '../../stores/apiTesting'

const apiTesting = useAPITestingStore()
const stopOnFailure = ref(false)
const runBtnRef = ref<HTMLElement | null>(null)
let previousFocus: HTMLElement | null = null

function onWindowKeydown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    apiTesting.closeRunner()
  }
}

watch(
  () => apiTesting.isRunnerOpen,
  (open) => {
    if (open) {
      previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
      window.addEventListener('keydown', onWindowKeydown, true)
      void nextTick(() => runBtnRef.value?.focus())
    } else {
      window.removeEventListener('keydown', onWindowKeydown, true)
      previousFocus?.focus()
      previousFocus = null
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown, true)
  previousFocus?.focus()
  previousFocus = null
})

function openItem(requestId: string) {
  apiTesting.selectRequest(requestId)
  apiTesting.closeRunner()
}
</script>

<template>
  <div v-if="apiTesting.isRunnerOpen" class="api-layer" role="dialog" aria-modal="true" aria-label="批量运行">
    <div class="api-layer-backdrop" @click="apiTesting.closeRunner()" />
    <section class="api-runner-panel">
      <header class="api-env-panel-head">
        <div>
          <strong>批量运行</strong>
          <span>{{ apiTesting.draftCollection?.name || '' }}{{ apiTesting.runnerFolder ? ` / ${apiTesting.runnerFolder}` : '（全部请求）' }}</span>
        </div>
        <div class="api-env-panel-actions">
          <label class="inline-flex items-center gap-1.5 text-xs text-[var(--muted)]">
            <input v-model="stopOnFailure" type="checkbox" />
            <span>遇错即停</span>
          </label>
          <span ref="runBtnRef" tabindex="-1">
            <FancunButton
              size="sm"
              variant="primary"
              :disabled="apiTesting.isCollectionRunning"
              @click="apiTesting.runCollectionOrFolder(apiTesting.runnerFolder, stopOnFailure)"
            >
              <Play :size="14" />
              {{ apiTesting.isCollectionRunning ? '运行中...' : '开始运行' }}
            </FancunButton>
          </span>
          <FancunButton size="icon" variant="ghost" aria-label="关闭" @click="apiTesting.closeRunner()">
            <X :size="16" />
          </FancunButton>
        </div>
      </header>

      <div class="api-runner-body">
        <div v-if="apiTesting.collectionRunResult" class="api-runner-summary">
          <span>总计 {{ apiTesting.collectionRunResult.total }}</span>
          <span class="is-ok">通过 {{ apiTesting.collectionRunResult.passed }}</span>
          <span class="is-danger">失败 {{ apiTesting.collectionRunResult.failed }}</span>
          <span>耗时 {{ apiTesting.collectionRunResult.durationMs }} ms</span>
        </div>

        <div v-if="apiTesting.collectionRunResult?.items.length" class="api-runner-list">
          <button
            v-for="item in apiTesting.collectionRunResult.items"
            :key="item.requestId"
            type="button"
            class="api-runner-row"
            :class="{ 'is-failed': !item.ok }"
            @click="openItem(item.requestId)"
          >
            <CheckCircle2 v-if="item.ok" :size="15" class="is-ok" />
            <XCircle v-else :size="15" class="is-danger" />
            <span class="api-method-text" :class="`is-${item.method.toLowerCase()}`">{{ item.method }}</span>
            <strong class="api-runner-name">{{ item.name }}</strong>
            <span class="api-runner-status">{{ item.statusCode || '--' }}</span>
            <span class="api-runner-meta">{{ item.durationMs }} ms</span>
            <small class="api-runner-detail">{{ item.error || (item.passed + item.failed > 0 ? `断言 ${item.passed}/${item.passed + item.failed}` : item.statusText) }}</small>
          </button>
        </div>

        <div v-else class="api-empty-panel">
          <span>点击「开始运行」按顺序执行请求并自动传递后置提取变量</span>
        </div>
      </div>
    </section>
  </div>
</template>
