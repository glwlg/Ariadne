<script setup lang="ts">
import { Code2, Copy, X } from '@lucide/vue'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  generateCurlCommand,
  generateFetchSnippet,
  generateGoHttpSnippet,
  generateHttpieSnippet,
  generatePythonRequestsSnippet,
} from '../../services/apiTestingApi'
import { useAPITestingStore } from '../../stores/apiTesting'
import FancunButton from '../ui/FancunButton.vue'

type CodeLang = 'curl' | 'fetch' | 'python' | 'go' | 'httpie'

const apiTesting = useAPITestingStore()
const lang = ref<CodeLang>('curl')
const copyBtnRef = ref<HTMLElement | null>(null)
let previousFocus: HTMLElement | null = null

const langs: Array<{ id: CodeLang; label: string }> = [
  { id: 'curl', label: 'cURL' },
  { id: 'fetch', label: 'JavaScript fetch' },
  { id: 'python', label: 'Python requests' },
  { id: 'go', label: 'Go net/http' },
  { id: 'httpie', label: 'HTTPie' },
]

const snippet = computed(() => {
  const req = apiTesting.selectedRequest
  if (!req) return ''
  const vars = apiTesting.activeVariablesMap
  const colAuth = apiTesting.draftCollection?.auth
  if (lang.value === 'fetch') return generateFetchSnippet(req, vars, colAuth)
  if (lang.value === 'python') return generatePythonRequestsSnippet(req, vars, colAuth)
  if (lang.value === 'go') return generateGoHttpSnippet(req, vars, colAuth)
  if (lang.value === 'httpie') return generateHttpieSnippet(req, vars, colAuth)
  return generateCurlCommand(req, vars, colAuth)
})

function onWindowKeydown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    apiTesting.closeCodeModal()
  }
}

watch(
  () => apiTesting.isCodeModalOpen,
  (open) => {
    if (open) {
      previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
      window.addEventListener('keydown', onWindowKeydown, true)
      void nextTick(() => copyBtnRef.value?.focus())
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
</script>

<template>
  <div v-if="apiTesting.isCodeModalOpen" class="api-modal-layer" role="dialog" aria-modal="true" aria-label="生成请求代码">
    <div class="api-modal-backdrop" @click="apiTesting.closeCodeModal()" />
    <section class="api-code-modal">
      <header>
        <div class="flex items-center gap-2">
          <Code2 :size="16" />
          <strong>生成代码</strong>
          <small class="text-xs text-[var(--muted)]">{{ apiTesting.selectedRequest?.name || '' }}</small>
        </div>
        <button type="button" aria-label="关闭" @click="apiTesting.closeCodeModal()">
          <X :size="16" />
        </button>
      </header>

      <nav class="api-code-lang-tabs" aria-label="代码语言">
        <button v-for="item in langs" :key="item.id" type="button" :class="{ 'is-active': lang === item.id }" @click="lang = item.id">
          {{ item.label }}
        </button>
      </nav>

      <div class="api-code-modal-body">
        <pre class="api-response-body">{{ snippet }}</pre>
      </div>

      <footer>
        <small class="text-xs text-[var(--muted)]">已自动替换当前环境变量并包含认证头</small>
        <div class="flex items-center gap-2">
          <FancunButton size="sm" variant="ghost" @click="apiTesting.closeCodeModal()">关闭</FancunButton>
          <span ref="copyBtnRef" tabindex="-1">
            <FancunButton size="sm" variant="primary" @click="apiTesting.copyText(snippet, `已复制 ${langs.find((l) => l.id === lang)?.label} 代码`)">
              <Copy :size="14" />
              复制代码
            </FancunButton>
          </span>
        </div>
      </footer>
    </section>
  </div>
</template>
