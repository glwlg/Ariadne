<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { CheckCircle2, ChevronDown, ChevronRight, Copy, Link2, Variable } from '@lucide/vue'
import { defaultJsonNodeExpanded } from '../../lib/apiJsonExpansion'
import { useAPITestingStore } from '../../stores/apiTesting'

defineOptions({
  name: 'ApiJsonViewer',
})

const props = withDefaults(
  defineProps<{
    value: unknown
    name?: string
    rawKey?: string
    path?: string
    root?: boolean
    depth?: number
    comma?: boolean
    expandSignal?: { mode: 'expand' | 'collapse'; seq: number } | null
  }>(),
  {
    name: '',
    rawKey: '',
    path: '',
    root: false,
    depth: 0,
    comma: false,
    expandSignal: null,
  },
)

const apiTesting = useAPITestingStore()
const expanded = ref(defaultExpanded())

const isArray = computed(() => Array.isArray(props.value))
const isObject = computed(() => isPlainObject(props.value))
const isContainer = computed(() => isArray.value || isObject.value)
const entries = computed(() => {
  if (Array.isArray(props.value)) {
    return props.value.map((value, index, source) => ({
      key: String(index),
      label: `[${index}]`,
      childPath: props.path ? `${props.path}[${index}]` : `[${index}]`,
      value,
      comma: index < source.length - 1,
    }))
  }
  if (isPlainObject(props.value)) {
    const source = Object.entries(props.value)
    return source.map(([key, value], index) => ({
      key,
      label: JSON.stringify(key),
      childPath: props.path ? `${props.path}.${key}` : key,
      value,
      comma: index < source.length - 1,
    }))
  }
  return []
})
const openToken = computed(() => (isArray.value ? '[' : '{'))
const closeToken = computed(() => (isArray.value ? ']' : '}'))
const summary = computed(() => {
  const count = entries.value.length
  if (isArray.value) return count === 0 ? '空数组' : `${count} 项`
  return count === 0 ? '空对象' : `${count} 键`
})
const primitiveClass = computed(() => {
  if (props.value === null) return 'is-null'
  if (typeof props.value === 'string') return 'is-string'
  if (typeof props.value === 'number') return 'is-number'
  if (typeof props.value === 'boolean') return 'is-boolean'
  return 'is-unknown'
})
const primitiveText = computed(() => {
  if (typeof props.value === 'string') return JSON.stringify(props.value)
  if (props.value === undefined) return 'undefined'
  return String(props.value)
})
const copyableValue = computed(() => {
  if (isContainer.value) {
    try {
      return JSON.stringify(props.value, null, 2)
    } catch {
      return String(props.value)
    }
  }
  if (props.value === null) return 'null'
  if (props.value === undefined) return ''
  return String(props.value)
})

watch(
  () => props.value,
  () => {
    expanded.value = defaultExpanded()
  },
)

watch(
  () => props.expandSignal?.seq,
  () => {
    if (!props.expandSignal || !isContainer.value) return
    expanded.value = props.expandSignal.mode === 'expand' || props.root
  },
)

function defaultExpanded() {
  return defaultJsonNodeExpanded(props.value)
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
</script>

<template>
  <div class="api-json-node" :class="{ 'is-root': root }" :style="{ '--api-json-depth': depth }">
    <div class="api-json-line" :class="{ 'is-collapsible': isContainer }">
      <button v-if="isContainer" type="button" class="api-json-toggle" :aria-label="expanded ? '收起节点' : '展开节点'" @click="expanded = !expanded">
        <ChevronDown v-if="expanded" :size="14" />
        <ChevronRight v-else :size="14" />
      </button>
      <span v-else class="api-json-spacer" />

      <span v-if="!root && name" class="api-json-key">{{ name }}</span>
      <span v-if="!root && name" class="api-json-colon">:</span>

      <template v-if="isContainer">
        <span class="api-json-token">{{ openToken }}</span>
        <span v-if="!expanded" class="api-json-summary">{{ summary }}</span>
        <span v-if="!expanded" class="api-json-token">{{ closeToken }}</span>
        <span v-if="comma && !expanded" class="api-json-comma">,</span>
      </template>
      <template v-else>
        <span class="api-json-value" :class="primitiveClass">{{ primitiveText }}</span>
        <span v-if="comma" class="api-json-comma">,</span>
      </template>

      <span v-if="path" class="api-json-actions">
        <button type="button" title="复制值" @click.stop="apiTesting.copyText(copyableValue, '已复制值')">
          <Copy :size="11" />
        </button>
        <button type="button" :title="`复制路径: ${path}`" @click.stop="apiTesting.copyText(path, `已复制路径 ${path}`)">
          <Link2 :size="11" />
        </button>
        <button v-if="!isContainer" type="button" :title="`设为断言: ${path} == ${copyableValue}`" @click.stop="apiTesting.addAssertionFromJsonPath(path, copyableValue)">
          <CheckCircle2 :size="11" />
        </button>
        <button v-if="!isContainer" type="button" :title="`提取为后置变量: ${path}`" @click.stop="apiTesting.addVarExtractFromJsonPath(path)">
          <Variable :size="11" />
        </button>
      </span>
    </div>

    <template v-if="isContainer && expanded">
      <ApiJsonViewer
        v-for="entry in entries"
        :key="entry.key"
        :name="entry.label"
        :raw-key="entry.key"
        :path="entry.childPath"
        :value="entry.value"
        :depth="depth + 1"
        :comma="entry.comma"
        :expand-signal="expandSignal"
      />
      <div v-if="entries.length === 0" class="api-json-line api-json-empty">
        <span class="api-json-spacer" />
        <span>{{ summary }}</span>
      </div>
      <div class="api-json-line api-json-closing">
        <span class="api-json-spacer" />
        <span class="api-json-token">{{ closeToken }}</span>
        <span v-if="comma" class="api-json-comma">,</span>
      </div>
    </template>
  </div>
</template>
