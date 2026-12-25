<script setup lang="ts">
import { Check, Copy, Minimize2, Sparkles, WrapText } from '@lucide/vue'
import { computed, ref } from 'vue'
import { highlightJsonHtml } from '../../services/apiTestingApi'
import { useAPITestingStore } from '../../stores/apiTesting'
import FancunButton from '../ui/FancunButton.vue'

const props = withDefaults(
  defineProps<{
    modelValue: string
    language?: 'json' | 'xml' | 'text' | 'graphql'
    placeholder?: string
    disabled?: boolean
    compact?: boolean
    label?: string
  }>(),
  {
    language: 'text',
    placeholder: '',
    disabled: false,
    compact: false,
    label: '',
  },
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const apiTesting = useAPITestingStore()
const wrapLines = ref(false)
const textareaRef = ref<HTMLTextAreaElement | null>(null)
const backdropRef = ref<HTMLElement | null>(null)
const gutterRef = ref<HTMLElement | null>(null)

const lineCount = computed(() => Math.max(1, (props.modelValue || '').split('\n').length))
const lines = computed(() => Array.from({ length: lineCount.value }, (_, idx) => idx + 1))

const jsonValidation = computed<{ state: 'empty' | 'ok' | 'error'; message: string }>(() => {
  if (props.language !== 'json') return { state: 'empty', message: '' }
  const text = (props.modelValue || '').trim()
  if (!text) return { state: 'empty', message: '' }
  try {
    JSON.parse(text)
    return { state: 'ok', message: '合法 JSON' }
  } catch (err) {
    return { state: 'error', message: err instanceof Error ? err.message : 'JSON 语法错误' }
  }
})

const highlightedHtml = computed(() => {
  const source = props.modelValue || ''
  if (props.language === 'json') {
    return `${highlightJsonHtml(source)}\n`
  }
  return `${source.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')}\n`
})

function syncScroll() {
  const el = textareaRef.value
  if (!el) return
  if (backdropRef.value) {
    backdropRef.value.scrollTop = el.scrollTop
    backdropRef.value.scrollLeft = el.scrollLeft
  }
  if (gutterRef.value) {
    gutterRef.value.scrollTop = el.scrollTop
  }
}

function onInput(event: Event) {
  emit('update:modelValue', (event.target as HTMLTextAreaElement).value)
}

function formatJson() {
  const raw = (props.modelValue || '').trim()
  if (!raw) return
  try {
    emit('update:modelValue', JSON.stringify(JSON.parse(raw), null, 2))
  } catch {
    // Validation bar already shows the parse error.
  }
}

function minifyJson() {
  const raw = (props.modelValue || '').trim()
  if (!raw) return
  try {
    emit('update:modelValue', JSON.stringify(JSON.parse(raw)))
  } catch {
    // Validation bar already shows the parse error.
  }
}

function onKeydown(event: KeyboardEvent) {
  const el = textareaRef.value
  if (!el || props.disabled) return
  if ((event.ctrlKey || event.metaKey) && event.shiftKey && event.key.toLowerCase() === 'f' && props.language === 'json') {
    event.preventDefault()
    formatJson()
    return
  }
  if (event.key === 'Tab') {
    event.preventDefault()
    const start = el.selectionStart
    const end = el.selectionEnd
    const value = props.modelValue || ''
    const next = `${value.slice(0, start)}  ${value.slice(end)}`
    emit('update:modelValue', next)
    requestAnimationFrame(() => {
      el.selectionStart = el.selectionEnd = start + 2
    })
    return
  }
  const pairs: Record<string, string> = { '{': '}', '[': ']', '"': '"' }
  if (props.language === 'json' && pairs[event.key] && el.selectionStart === el.selectionEnd) {
    const start = el.selectionStart
    const value = props.modelValue || ''
    const nextChar = value[start] || ''
    if (!nextChar || /[\s,}\]]/.test(nextChar)) {
      event.preventDefault()
      const next = `${value.slice(0, start)}${event.key}${pairs[event.key]}${value.slice(start)}`
      emit('update:modelValue', next)
      requestAnimationFrame(() => {
        el.selectionStart = el.selectionEnd = start + 1
      })
      return
    }
  }
  if (event.key === 'Enter') {
    const start = el.selectionStart
    const end = el.selectionEnd
    const value = props.modelValue || ''
    const lineStart = value.lastIndexOf('\n', start - 1) + 1
    const currentLine = value.slice(lineStart, start)
    const indentMatch = currentLine.match(/^\s*/)
    const baseIndent = indentMatch ? indentMatch[0] : ''
    const extraIndent = /[{[\(]\s*$/.test(currentLine) ? '  ' : ''
    if (baseIndent || extraIndent) {
      event.preventDefault()
      const insertion = `\n${baseIndent}${extraIndent}`
      const next = `${value.slice(0, start)}${insertion}${value.slice(end)}`
      emit('update:modelValue', next)
      requestAnimationFrame(() => {
        el.selectionStart = el.selectionEnd = start + insertion.length
      })
    }
  }
}
</script>

<template>
  <div class="api-code-editor" :class="{ 'is-disabled': disabled, 'is-compact': compact, 'is-wrap': wrapLines }">
    <div class="api-code-editor-bar">
      <span class="api-code-editor-lang">{{ label || language.toUpperCase() }}</span>
      <div class="api-code-editor-actions">
        <FancunButton v-if="language === 'json' && !disabled" size="sm" variant="ghost" title="格式化 (Ctrl+Shift+F)" @click="formatJson">
          <Sparkles :size="12" />
          格式化
        </FancunButton>
        <FancunButton v-if="language === 'json' && !disabled" size="sm" variant="ghost" title="压缩为单行 JSON" @click="minifyJson">
          <Minimize2 :size="12" />
          压缩
        </FancunButton>
        <FancunButton size="sm" variant="ghost" :class="{ 'is-active-tool': wrapLines }" title="切换自动换行" @click="wrapLines = !wrapLines">
          <WrapText :size="12" />
          换行
        </FancunButton>
        <FancunButton size="sm" variant="ghost" title="复制正文" :disabled="!modelValue" @click="apiTesting.copyText(modelValue, '正文已复制')">
          <Copy :size="12" />
          复制
        </FancunButton>
      </div>
    </div>

    <div class="api-code-editor-body">
      <div ref="gutterRef" class="api-code-gutter" aria-hidden="true">
        <span v-for="n in lines" :key="n">{{ n }}</span>
      </div>
      <div class="api-code-stage">
        <pre ref="backdropRef" class="api-code-backdrop" aria-hidden="true" v-html="highlightedHtml" />
        <textarea
          ref="textareaRef"
          class="api-code-input"
          spellcheck="false"
          autocomplete="off"
          :disabled="disabled"
          :value="modelValue"
          :placeholder="placeholder"
          @input="onInput"
          @scroll="syncScroll"
          @keydown="onKeydown"
        />
      </div>
    </div>

    <div v-if="language === 'json' && jsonValidation.state !== 'empty'" class="api-code-status" :class="`is-${jsonValidation.state}`">
      <Check v-if="jsonValidation.state === 'ok'" :size="12" />
      <span>{{ jsonValidation.message }}</span>
      <small>{{ lineCount }} 行 · {{ (modelValue || '').length }} 字符</small>
    </div>
  </div>
</template>
