<script setup lang="ts">
import { Check, CheckCircle2, Code2, Copy, Eye, EyeOff, FolderOpen, KeyRound, List, Send, Square, Variable, X, XCircle } from '@lucide/vue'
import { computed, nextTick, ref, watch } from 'vue'
import { extractTemplateVariableNames, highlightUrlHtml } from '../../services/apiTestingApi'
import { useAPITestingStore, type APIEditorTab } from '../../stores/apiTesting'
import FancunButton from '../ui/FancunButton.vue'
import ApiCodeEditor from './ApiCodeEditor.vue'

const apiTesting = useAPITestingStore()
const showAuthSecret = ref(false)
const showColAuthSecret = ref(false)
const bulkParams = ref(false)
const bulkParamsText = ref('')
const bulkHeaders = ref(false)
const bulkHeadersText = ref('')
const varPopoverOpen = ref(false)
const urlInputRef = ref<HTMLInputElement | null>(null)
const urlBackdropRef = ref<HTMLElement | null>(null)

const methods = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']
const commonHeaderNames = [
  'Authorization',
  'Content-Type',
  'Accept',
  'Cache-Control',
  'User-Agent',
  'X-API-Key',
  'X-Request-Id',
  'Cookie',
  'Origin',
  'Referer',
  'Accept-Language',
]
const bodyTypes = [
  { value: 'none', label: '无' },
  { value: 'json', label: 'JSON' },
  { value: 'xml', label: 'XML' },
  { value: 'text', label: '文本' },
  { value: 'form', label: 'Form' },
  { value: 'multipart', label: 'Multipart' },
  { value: 'graphql', label: 'GraphQL' },
]
const authTypes = [
  { value: 'inherit', label: '继承集合' },
  { value: 'none', label: '无认证' },
  { value: 'bearer', label: 'Bearer' },
  { value: 'basic', label: 'Basic' },
  { value: 'apikey', label: 'API Key' },
]
const collectionAuthTypes = authTypes.filter((item) => item.value !== 'inherit')
const paramTypes = [
  { value: 'query', label: 'Query' },
  { value: 'path', label: 'Path' },
]
const extractSources = [
  { value: 'json', label: 'JSON Path' },
  { value: 'header', label: '响应头' },
  { value: 'body', label: '响应体' },
  { value: 'status', label: '状态码' },
]
const extractScopes = [
  { value: 'environment', label: '当前环境' },
  { value: 'collection', label: '集合变量' },
]
const assertionKinds = [
  { value: 'status', label: '状态码' },
  { value: 'header', label: '响应头' },
  { value: 'body', label: '响应体' },
  { value: 'json', label: 'JSON Path' },
  { value: 'response_time', label: '响应时间' },
]
const assertionOperators = [
  { value: 'equals', label: '等于' },
  { value: 'not_equals', label: '不等于' },
  { value: 'contains', label: '包含' },
  { value: 'not_contains', label: '不包含' },
  { value: 'matches', label: '正则' },
  { value: 'exists', label: '存在' },
  { value: 'less_than', label: '小于' },
  { value: 'greater_than', label: '大于' },
]

const currentAuth = computed(() => apiTesting.selectedRequest?.auth ?? { type: 'none', in: 'header' })
const collectionAuth = computed(() => apiTesting.draftCollection?.auth ?? { type: 'none', in: 'header' })
const currentSettings = computed(() => ({
  followRedirects: apiTesting.selectedRequest?.settings?.followRedirects ?? true,
  insecureSkipVerify: Boolean(apiTesting.selectedRequest?.settings?.insecureSkipVerify),
}))

const referencedVars = computed(() => {
  const names = extractTemplateVariableNames(apiTesting.selectedRequest)
  const map = apiTesting.activeVariablesMap
  return names.map((name) => ({
    name,
    defined: Object.prototype.hasOwnProperty.call(map, name),
    value: map[name] ?? '',
  }))
})
const missingVarCount = computed(() => referencedVars.value.filter((v) => !v.defined).length)
const highlightedUrl = computed(() =>
  highlightUrlHtml(apiTesting.selectedRequest?.url || '', apiTesting.activeVariablesMap),
)

const assertionResultMap = computed(() => {
  const map = new Map<string, { passed: boolean; actual: string; message: string }>()
  for (const item of apiTesting.lastResult?.assertionResults ?? []) {
    map.set(item.id, { passed: item.passed, actual: item.actual, message: item.message })
  }
  return map
})

const extractedVarMap = computed(() => {
  const map = new Map<string, { ok: boolean; value: string; message?: string }>()
  for (const item of apiTesting.lastResult?.extractedVariables ?? []) {
    map.set(item.name, { ok: item.ok, value: item.value, message: item.message })
  }
  return map
})

const authLivePreview = computed(() => {
  const eff = currentAuth.value.type === 'inherit' ? collectionAuth.value : currentAuth.value
  if (!eff || eff.type === 'none') return ''
  if (eff.type === 'bearer') return `Header: Authorization: Bearer ${eff.token ? '••••••••' : '(未填写)'}`
  if (eff.type === 'basic') return `Header: Authorization: Basic (${eff.username || 'user'}:••••)`
  if (eff.type === 'apikey') return `${eff.in === 'query' ? 'Query' : 'Header'}: ${eff.key || 'X-API-Key'} = ${eff.value ? '••••' : '(未填写)'}`
  return ''
})

const tabs = computed<Array<{ id: APIEditorTab; label: string; badge?: string }>>(() => {
  const req = apiTesting.selectedRequest
  const paramCount = req?.params.filter((p) => p.enabled && p.name.trim()).length ?? 0
  const headerCount = (req?.headers.filter((h) => h.enabled && h.name.trim()).length ?? 0) + (apiTesting.draftCollection?.headers?.filter((h) => h.enabled && h.name.trim()).length ?? 0)
  const varCount = (req?.vars?.filter((v) => v.enabled && v.name.trim()).length ?? 0) + (apiTesting.draftCollection?.variables.filter((v) => v.enabled && v.name.trim()).length ?? 0)
  const assertionCount = req?.assertions.filter((a) => a.enabled).length ?? 0
  const authActive = currentAuth.value.type && currentAuth.value.type !== 'none'
  const bodyActive = req?.bodyType && req.bodyType !== 'none'
  const hasNotes = Boolean(req?.notes?.trim())
  return [
    { id: 'params', label: '参数', badge: paramCount ? String(paramCount) : '' },
    { id: 'auth', label: '认证', badge: authActive ? '●' : '' },
    { id: 'headers', label: '请求头', badge: headerCount ? String(headerCount) : '' },
    { id: 'body', label: '正文', badge: bodyActive ? req?.bodyType.toUpperCase() : '' },
    { id: 'variables', label: '变量', badge: varCount ? String(varCount) : '' },
    { id: 'assertions', label: '断言', badge: assertionCount ? String(assertionCount) : '' },
    { id: 'settings', label: '设置', badge: currentSettings.value.insecureSkipVerify || !currentSettings.value.followRedirects ? '●' : '' },
    { id: 'docs', label: '文档', badge: hasNotes ? '●' : '' },
  ]
})

watch(
  () => apiTesting.selectedRequestId,
  () => {
    bulkParams.value = false
    bulkHeaders.value = false
    varPopoverOpen.value = false
  },
)

function syncUrlScroll() {
  if (urlBackdropRef.value && urlInputRef.value) {
    urlBackdropRef.value.scrollLeft = urlInputRef.value.scrollLeft
  }
}

function authTypeLabel(type?: string) {
  return authTypes.find((item) => item.value === (type || 'none'))?.label ?? '无认证'
}

function toggleBulkParams() {
  if (!apiTesting.selectedRequest) return
  if (!bulkParams.value) {
    bulkParamsText.value = apiTesting.selectedRequest.params
      .filter((p) => p.type !== 'path')
      .map((p) => `${p.enabled ? '' : '// '}${p.name}: ${p.value}`)
      .join('\n')
    bulkParams.value = true
  } else {
    apiTesting.setParamsFromBulk(bulkParamsText.value)
    bulkParams.value = false
  }
}

function toggleBulkHeaders() {
  if (!apiTesting.selectedRequest) return
  if (!bulkHeaders.value) {
    bulkHeadersText.value = apiTesting.selectedRequest.headers
      .map((h) => `${h.enabled ? '' : '// '}${h.name}: ${h.value}`)
      .join('\n')
    bulkHeaders.value = true
  } else {
    apiTesting.setHeadersFromBulk(bulkHeadersText.value)
    bulkHeaders.value = false
  }
}

function bodyLanguage(bodyType: string): 'json' | 'xml' | 'text' | 'graphql' {
  if (bodyType === 'json') return 'json'
  if (bodyType === 'xml') return 'xml'
  if (bodyType === 'graphql') return 'graphql'
  return 'text'
}

function focusNewRowInput(event: Event, colIndex: number) {
  const ghostRow = (event.target as HTMLElement | null)?.closest('.api-grid-row')
  const table = ghostRow?.parentElement
  if (!table) return
  void nextTick(() => {
    const rows = table.querySelectorAll('.api-grid-row:not(.is-ghost)')
    const lastRow = rows[rows.length - 1]
    const inputs = lastRow?.querySelectorAll<HTMLInputElement>('input.api-cell-input')
    const target = inputs?.[colIndex]
    if (target) {
      target.focus()
      const len = target.value.length
      target.setSelectionRange(len, len)
    }
  })
}

function commitGhostParam(field: 'name' | 'value', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addParam({ [field]: val, type: 'query', enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostHeader(field: 'name' | 'value', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addHeader({ [field]: val, enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostColHeader(field: 'name' | 'value', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addCollectionHeader({ [field]: val, enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostForm(field: 'name' | 'value', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addFormField('text', { [field]: val, enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostVarExtract(field: 'name' | 'target', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addVarExtract({ [field]: val, source: 'json', scope: 'environment', enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostColVar(field: 'name' | 'value', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addCollectionVariable({ [field]: val, enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'name' ? 0 : 1)
}

function commitGhostAssertion(field: 'target' | 'expected', event: Event) {
  const input = event.target as HTMLInputElement
  const val = input.value
  if (!val) return
  apiTesting.addAssertion({ kind: field === 'target' ? 'json' : 'status', [field]: val, operator: 'equals', enabled: true })
  input.value = ''
  focusNewRowInput(event, field === 'target' ? 0 : 1)
}
</script>

<template>
  <section class="api-request-editor" aria-label="API 请求编辑">
    <template v-if="apiTesting.selectedRequest">
      <div class="api-url-stack">
        <div class="api-breadcrumb-bar">
          <div class="api-breadcrumb-trail">
            <span class="api-breadcrumb-seg">{{ apiTesting.draftCollection?.name || '集合' }}</span>
            <span class="api-breadcrumb-sep">/</span>
            <span class="api-breadcrumb-seg">{{ apiTesting.selectedRequest.folder || '未分组' }}</span>
            <span class="api-breadcrumb-sep">/</span>
            <input
              class="api-breadcrumb-name"
              :value="apiTesting.selectedRequest.name"
              aria-label="请求名称"
              placeholder="请求名称"
              @input="apiTesting.updateRequest({ name: ($event.target as HTMLInputElement).value })"
            />
          </div>
          <div class="api-breadcrumb-actions">
            <button type="button" class="api-mini-link" title="生成多语言代码 (cURL / fetch / Python / Go / HTTPie)" @click="apiTesting.openCodeModal()">
              <Code2 :size="12" />
              <span>代码</span>
            </button>
            <button type="button" class="api-mini-link" title="复制为 cURL" @click="apiTesting.copyRequestAsCurl()">
              <Copy :size="12" />
              <span>cURL</span>
            </button>
          </div>
        </div>

        <div class="api-url-row">
          <div class="api-url-pill">
            <select
              class="api-method-select"
              :class="`is-${apiTesting.selectedRequest.method.toLowerCase()}`"
              :value="apiTesting.selectedRequest.method"
              @change="apiTesting.updateRequest({ method: ($event.target as HTMLSelectElement).value })"
            >
              <option v-for="method in methods" :key="method" :value="method">{{ method }}</option>
            </select>

            <div class="api-url-stage">
              <div ref="urlBackdropRef" class="api-url-backdrop" aria-hidden="true" v-html="highlightedUrl || '&nbsp;'" />
              <input
                ref="urlInputRef"
                data-api-url-input
                class="api-url-input-overlay"
                spellcheck="false"
                autocomplete="off"
                :value="apiTesting.selectedRequest.url"
                placeholder="https://api.example.com/v1/users/:id?page=1"
                @input="apiTesting.updateRequestUrlLive(($event.target as HTMLInputElement).value)"
                @scroll="syncUrlScroll"
              />
            </div>

            <div class="api-url-tail">
              <div v-if="referencedVars.length" class="api-url-var-anchor">
                <button
                  type="button"
                  class="api-url-var-pill"
                  :class="{ 'is-missing': missingVarCount > 0, 'is-open': varPopoverOpen }"
                  :title="missingVarCount ? `有 ${missingVarCount} 个未定义变量，点击编辑` : `查看或修改本请求引用的 ${referencedVars.length} 个变量`"
                  @click="varPopoverOpen = !varPopoverOpen"
                >
                  <Variable :size="11" />
                  <span>{{ missingVarCount ? `!${missingVarCount}` : referencedVars.length }}</span>
                </button>

                <div v-if="varPopoverOpen" class="api-peek-backdrop" @click="varPopoverOpen = false" />
                <div v-if="varPopoverOpen" class="api-url-var-popover" role="region" aria-label="请求变量速览">
                  <header>
                    <strong>引用变量与解析预览</strong>
                    <button type="button" class="api-icon-micro" aria-label="关闭" @click="varPopoverOpen = false">
                      <X :size="13" />
                    </button>
                  </header>
                  <div class="api-url-var-resolved">
                    <small>实际 URL</small>
                    <code>{{ apiTesting.resolvedUrlPreview || apiTesting.selectedRequest.url }}</code>
                  </div>
                  <div class="api-url-var-list">
                    <div v-for="v in referencedVars" :key="v.name" class="api-url-var-row" :class="{ 'is-missing': !v.defined }">
                      <code>&#123;&#123;{{ v.name }}&#125;&#125;</code>
                      <input
                        class="api-cell-input"
                        :value="v.value"
                        :placeholder="v.defined ? '变量值' : '未定义，输入立即写入环境'"
                        @change="apiTesting.setInlineVariable(v.name, ($event.target as HTMLInputElement).value, 'environment')"
                      />
                    </div>
                  </div>
                </div>
              </div>

              <label class="api-timeout-pill" title="请求超时秒数">
                <input
                  v-model.number="apiTesting.requestTimeoutSeconds"
                  type="number"
                  min="1"
                  max="600"
                  aria-label="请求超时秒数"
                />
                <span>s</span>
              </label>
            </div>
          </div>

          <FancunButton
            v-if="apiTesting.isRequestRunning(apiTesting.selectedRequest.id)"
            class="api-send-btn"
            size="md"
            variant="secondary"
            :disabled="apiTesting.isRequestStopping(apiTesting.selectedRequest.id)"
            @click="apiTesting.stopSelectedRequest()"
          >
            <Square :size="13" />
            {{ apiTesting.isRequestStopping(apiTesting.selectedRequest.id) ? '停止中' : '停止' }}
          </FancunButton>
          <FancunButton
            v-else
            class="api-send-btn"
            size="md"
            variant="primary"
            title="发送请求 (Ctrl+Enter)"
            @click="apiTesting.runSelectedRequest()"
          >
            <Send :size="13" />
            发送
          </FancunButton>
        </div>
      </div>

      <nav class="api-editor-tabs" aria-label="请求编辑区域">
        <button v-for="tab in tabs" :key="tab.id" :class="{ 'is-active': apiTesting.editorTab === tab.id }" @click="apiTesting.editorTab = tab.id">
          <span>{{ tab.label }}</span>
          <small v-if="tab.badge" class="api-tab-badge">{{ tab.badge }}</small>
        </button>
      </nav>

      <section v-if="apiTesting.editorTab === 'params'" class="api-editor-panel" aria-label="请求参数">
        <div class="api-panel-heading">
          <span>Query / Path 参数（与 URL 双向实时同步）</span>
          <button type="button" class="api-mini-link" @click="toggleBulkParams">
            <List :size="12" />
            <span>{{ bulkParams ? '表格视图' : '批量编辑' }}</span>
          </button>
        </div>
        <textarea
          v-if="bulkParams"
          v-model="bulkParamsText"
          class="api-bulk-textarea"
          spellcheck="false"
          placeholder="每行一个 Query 参数，例如：&#10;page: 1&#10;size: 20&#10;// debug: true"
        />
        <div v-else class="api-grid-table">
          <div class="api-grid-head is-param-cols">
            <span />
            <span>类型</span>
            <span>参数名</span>
            <span>参数值</span>
            <span />
          </div>
          <div
            v-for="(param, index) in apiTesting.selectedRequest.params"
            :key="param.id"
            class="api-grid-row is-param-cols"
            :class="{ 'is-disabled': !param.enabled }"
          >
            <label class="api-grid-check">
              <input type="checkbox" :checked="param.enabled" @change="apiTesting.updateParam(index, { enabled: ($event.target as HTMLInputElement).checked })" />
            </label>
            <select class="api-cell-select" :value="param.type" @change="apiTesting.updateParam(index, { type: ($event.target as HTMLSelectElement).value })">
              <option v-for="type in paramTypes" :key="type.value" :value="type.value">{{ type.label }}</option>
            </select>
            <input class="api-cell-input" :value="param.name" placeholder="key" @input="apiTesting.updateParam(index, { name: ($event.target as HTMLInputElement).value })" />
            <input class="api-cell-input" :value="param.value" placeholder="value / {{var}}" @input="apiTesting.updateParam(index, { value: ($event.target as HTMLInputElement).value })" />
            <button type="button" class="api-grid-del" aria-label="删除参数" @click="apiTesting.removeParam(index)">
              <X :size="13" />
            </button>
          </div>
          <div class="api-grid-row is-param-cols is-ghost">
            <span class="api-grid-check" />
            <span class="api-cell-ghost-tag">Query</span>
            <input class="api-cell-input" placeholder="输入新参数名..." @input="commitGhostParam('name', $event)" />
            <input class="api-cell-input" placeholder="输入新参数值..." @input="commitGhostParam('value', $event)" />
            <span />
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.editorTab === 'auth'" class="api-editor-panel" aria-label="认证">
        <div class="api-panel-heading">
          <span>认证方式</span>
          <code v-if="authLivePreview" class="api-auth-preview-pill">{{ authLivePreview }}</code>
        </div>
        <div class="api-auth-segmented" role="radiogroup" aria-label="选择认证类型">
          <button
            v-for="item in authTypes"
            :key="item.value"
            type="button"
            :class="{ 'is-active': currentAuth.type === item.value }"
            @click="apiTesting.updateRequestAuth({ type: item.value })"
          >
            {{ item.label }}
          </button>
        </div>

        <div class="api-auth-card">
          <div v-if="currentAuth.type === 'none'" class="api-auth-hint">
            <KeyRound :size="14" />
            <span>此请求不附加认证头（仍可使用手工填写的 Authorization 请求头）</span>
          </div>

          <div v-else-if="currentAuth.type === 'inherit'" class="api-auth-hint">
            <KeyRound :size="14" />
            <span>继承集合「{{ apiTesting.draftCollection?.name }}」的默认认证：<strong>{{ authTypeLabel(collectionAuth.type) }}</strong>（可在「设置」标签修改）</span>
          </div>

          <div v-else-if="currentAuth.type === 'bearer'" class="api-auth-fields">
            <label class="api-field">
              <span>Bearer Token</span>
              <div class="api-secret-row">
                <input
                  class="api-input"
                  :type="showAuthSecret ? 'text' : 'password'"
                  :value="currentAuth.token || ''"
                  placeholder="{{token}} 或访问令牌"
                  @input="apiTesting.updateRequestAuth({ token: ($event.target as HTMLInputElement).value })"
                />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showAuthSecret = !showAuthSecret">
                  <EyeOff v-if="showAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>

          <div v-else-if="currentAuth.type === 'basic'" class="api-auth-fields">
            <label class="api-field">
              <span>用户名</span>
              <input class="api-input" :value="currentAuth.username || ''" placeholder="username" @input="apiTesting.updateRequestAuth({ username: ($event.target as HTMLInputElement).value })" />
            </label>
            <label class="api-field">
              <span>密码</span>
              <div class="api-secret-row">
                <input
                  class="api-input"
                  :type="showAuthSecret ? 'text' : 'password'"
                  :value="currentAuth.password || ''"
                  placeholder="password"
                  @input="apiTesting.updateRequestAuth({ password: ($event.target as HTMLInputElement).value })"
                />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showAuthSecret = !showAuthSecret">
                  <EyeOff v-if="showAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>

          <div v-else-if="currentAuth.type === 'apikey'" class="api-auth-fields">
            <label class="api-field">
              <span>传递位置</span>
              <select class="api-input" :value="currentAuth.in || 'header'" @change="apiTesting.updateRequestAuth({ in: ($event.target as HTMLSelectElement).value })">
                <option value="header">请求头 (Header)</option>
                <option value="query">查询参数 (Query)</option>
              </select>
            </label>
            <label class="api-field">
              <span>键名 (Key)</span>
              <input class="api-input" :value="currentAuth.key || ''" placeholder="X-API-Key" @input="apiTesting.updateRequestAuth({ key: ($event.target as HTMLInputElement).value })" />
            </label>
            <label class="api-field">
              <span>键值 (Value)</span>
              <div class="api-secret-row">
                <input
                  class="api-input"
                  :type="showAuthSecret ? 'text' : 'password'"
                  :value="currentAuth.value || ''"
                  placeholder="{{apiKey}}"
                  @input="apiTesting.updateRequestAuth({ value: ($event.target as HTMLInputElement).value })"
                />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showAuthSecret = !showAuthSecret">
                  <EyeOff v-if="showAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.editorTab === 'headers'" class="api-editor-panel api-vars-stack" aria-label="请求头">
        <datalist id="api-common-headers">
          <option v-for="name in commonHeaderNames" :key="name" :value="name" />
        </datalist>

        <div>
          <div class="api-panel-heading">
            <span>请求头</span>
            <button type="button" class="api-mini-link" @click="toggleBulkHeaders">
              <List :size="12" />
              <span>{{ bulkHeaders ? '表格视图' : '批量粘贴' }}</span>
            </button>
          </div>
          <textarea
            v-if="bulkHeaders"
            v-model="bulkHeadersText"
            class="api-bulk-textarea"
            spellcheck="false"
            placeholder="可直接粘贴 DevTools 请求头，每行一条：&#10;Authorization: Bearer {{token}}&#10;Content-Type: application/json"
          />
          <div v-else class="api-grid-table">
            <div class="api-grid-head is-kv-cols">
              <span />
              <span>Header 名称</span>
              <span>值</span>
              <span />
            </div>
            <div
              v-for="(header, index) in apiTesting.selectedRequest.headers"
              :key="header.id"
              class="api-grid-row is-kv-cols"
              :class="{ 'is-disabled': !header.enabled }"
            >
              <label class="api-grid-check">
                <input type="checkbox" :checked="header.enabled" @change="apiTesting.updateHeader(index, { enabled: ($event.target as HTMLInputElement).checked })" />
              </label>
              <input class="api-cell-input" list="api-common-headers" :value="header.name" placeholder="Authorization" @input="apiTesting.updateHeader(index, { name: ($event.target as HTMLInputElement).value })" />
              <input class="api-cell-input" :value="header.value" placeholder="Bearer {{token}}" @input="apiTesting.updateHeader(index, { value: ($event.target as HTMLInputElement).value })" />
              <button type="button" class="api-grid-del" aria-label="删除请求头" @click="apiTesting.removeHeader(index)">
                <X :size="13" />
              </button>
            </div>
            <div class="api-grid-row is-kv-cols is-ghost">
              <span class="api-grid-check" />
              <input class="api-cell-input" list="api-common-headers" placeholder="添加 Header 名称..." @input="commitGhostHeader('name', $event)" />
              <input class="api-cell-input" placeholder="添加 Header 值..." @input="commitGhostHeader('value', $event)" />
              <span />
            </div>
          </div>
        </div>

        <div>
          <div class="api-panel-heading">
            <span>集合公共请求头（集合内所有接口自动继承，同名请求头由单接口覆盖）</span>
          </div>
          <div class="api-grid-table">
            <div class="api-grid-head is-kv-cols">
              <span />
              <span>公共 Header</span>
              <span>值</span>
              <span />
            </div>
            <div
              v-for="(header, index) in apiTesting.draftCollection?.headers ?? []"
              :key="header.id"
              class="api-grid-row is-kv-cols"
              :class="{ 'is-disabled': !header.enabled }"
            >
              <label class="api-grid-check">
                <input type="checkbox" :checked="header.enabled" @change="apiTesting.updateCollectionHeader(index, { enabled: ($event.target as HTMLInputElement).checked })" />
              </label>
              <input class="api-cell-input" list="api-common-headers" :value="header.name" placeholder="X-Tenant-Id" @input="apiTesting.updateCollectionHeader(index, { name: ($event.target as HTMLInputElement).value })" />
              <input class="api-cell-input" :value="header.value" placeholder="{{tenantId}}" @input="apiTesting.updateCollectionHeader(index, { value: ($event.target as HTMLInputElement).value })" />
              <button type="button" class="api-grid-del" aria-label="删除公共头" @click="apiTesting.removeCollectionHeader(index)">
                <X :size="13" />
              </button>
            </div>
            <div class="api-grid-row is-kv-cols is-ghost">
              <span class="api-grid-check" />
              <input class="api-cell-input" list="api-common-headers" placeholder="添加集合公共头..." @input="commitGhostColHeader('name', $event)" />
              <input class="api-cell-input" placeholder="公共头值..." @input="commitGhostColHeader('value', $event)" />
              <span />
            </div>
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.editorTab === 'body'" class="api-editor-panel" aria-label="请求体">
        <div class="api-body-toolbar">
          <div class="api-body-type-pills">
            <button
              v-for="type in bodyTypes"
              :key="type.value"
              type="button"
              :class="{ 'is-active': apiTesting.selectedRequest.bodyType === type.value }"
              @click="apiTesting.updateRequest({ bodyType: type.value })"
            >
              {{ type.label }}
            </button>
          </div>
          <button
            v-if="apiTesting.selectedRequest.bodyType === 'multipart'"
            type="button"
            class="api-mini-link"
            @click="apiTesting.addFormField('file')"
          >
            <FolderOpen :size="12" />
            <span>添加文件字段</span>
          </button>
        </div>

        <div v-if="apiTesting.selectedRequest.bodyType === 'form' || apiTesting.selectedRequest.bodyType === 'multipart'" class="api-grid-table">
          <div class="api-grid-head" :class="apiTesting.selectedRequest.bodyType === 'multipart' ? 'is-param-cols' : 'is-kv-cols'">
            <span />
            <span v-if="apiTesting.selectedRequest.bodyType === 'multipart'">类型</span>
            <span>字段名</span>
            <span>值 / 文件路径</span>
            <span />
          </div>
          <div
            v-for="(field, index) in apiTesting.selectedRequest.formFields ?? []"
            :key="field.id"
            class="api-grid-row"
            :class="[apiTesting.selectedRequest.bodyType === 'multipart' ? 'is-param-cols' : 'is-kv-cols', { 'is-disabled': !field.enabled }]"
          >
            <label class="api-grid-check">
              <input type="checkbox" :checked="field.enabled" @change="apiTesting.updateFormField(index, { enabled: ($event.target as HTMLInputElement).checked })" />
            </label>
            <select
              v-if="apiTesting.selectedRequest.bodyType === 'multipart'"
              class="api-cell-select"
              :value="field.type"
              @change="apiTesting.updateFormField(index, { type: ($event.target as HTMLSelectElement).value })"
            >
              <option value="text">文本</option>
              <option value="file">文件</option>
            </select>
            <input class="api-cell-input" :value="field.name" placeholder="key" @input="apiTesting.updateFormField(index, { name: ($event.target as HTMLInputElement).value })" />
            <div class="api-file-field-cell">
              <input
                class="api-cell-input"
                :value="field.value"
                :placeholder="field.type === 'file' ? '选择或输入文件路径' : 'value'"
                @input="apiTesting.updateFormField(index, { value: ($event.target as HTMLInputElement).value })"
              />
              <button v-if="field.type === 'file'" type="button" class="api-mini-link shrink-0" @click="apiTesting.pickFormFieldFile(index)">
                浏览
              </button>
            </div>
            <button type="button" class="api-grid-del" aria-label="删除字段" @click="apiTesting.removeFormField(index)">
              <X :size="13" />
            </button>
          </div>
          <div class="api-grid-row is-ghost" :class="apiTesting.selectedRequest.bodyType === 'multipart' ? 'is-param-cols' : 'is-kv-cols'">
            <span class="api-grid-check" />
            <span v-if="apiTesting.selectedRequest.bodyType === 'multipart'" class="api-cell-ghost-tag">文本</span>
            <input class="api-cell-input" placeholder="添加字段名..." @input="commitGhostForm('name', $event)" />
            <input class="api-cell-input" placeholder="添加字段值..." @input="commitGhostForm('value', $event)" />
            <span />
          </div>
        </div>

        <div v-else-if="apiTesting.selectedRequest.bodyType === 'graphql'" class="api-graphql-grid">
          <ApiCodeEditor
            :model-value="apiTesting.selectedRequest.body"
            language="graphql"
            label="GraphQL Query"
            compact
            placeholder="query ($id: ID!) {&#10;  user(id: $id) { id name }&#10;}"
            @update:model-value="apiTesting.updateRequest({ body: $event })"
          />
          <ApiCodeEditor
            :model-value="apiTesting.selectedRequest.graphqlVariables || ''"
            language="json"
            label="Variables (JSON)"
            compact
            placeholder="{&#10;  &quot;id&quot;: 1&#10;}"
            @update:model-value="apiTesting.updateRequest({ graphqlVariables: $event })"
          />
        </div>

        <div v-else-if="apiTesting.selectedRequest.bodyType === 'none'" class="api-empty-body-hint">
          当前请求不发送 Body，点击上方类型快速切换
        </div>

        <ApiCodeEditor
          v-else
          :model-value="apiTesting.selectedRequest.body"
          :language="bodyLanguage(apiTesting.selectedRequest.bodyType)"
          placeholder="{&#10;  &quot;name&quot;: &quot;Fancun&quot;&#10;}"
          @update:model-value="apiTesting.updateRequest({ body: $event })"
        />
      </section>

      <section v-else-if="apiTesting.editorTab === 'variables'" class="api-editor-panel api-vars-stack" aria-label="变量">
        <div>
          <div class="api-panel-heading">
            <span>后置提取（请求完成后自动写入变量，也可在响应 JSON 树悬停一键添加）</span>
          </div>
          <div class="api-grid-table">
            <div class="api-grid-head is-extract-cols">
              <span />
              <span>变量名</span>
              <span>来源</span>
              <span>JSON Path / 响应头</span>
              <span>写入范围</span>
              <span />
            </div>
            <div
              v-for="(item, index) in apiTesting.selectedRequest.vars ?? []"
              :key="item.id"
              class="api-grid-row is-extract-cols"
              :class="{ 'is-disabled': !item.enabled }"
            >
              <label class="api-grid-check">
                <input type="checkbox" :checked="item.enabled" @change="apiTesting.updateVarExtract(index, { enabled: ($event.target as HTMLInputElement).checked })" />
              </label>
              <div class="api-cell-with-badge">
                <input class="api-cell-input" :value="item.name" placeholder="token" @input="apiTesting.updateVarExtract(index, { name: ($event.target as HTMLInputElement).value })" />
                <span
                  v-if="extractedVarMap.get(item.name)"
                  class="api-inline-eval"
                  :class="extractedVarMap.get(item.name)?.ok ? 'is-ok' : 'is-fail'"
                  :title="extractedVarMap.get(item.name)?.ok ? extractedVarMap.get(item.name)?.value : extractedVarMap.get(item.name)?.message"
                >
                  <Check v-if="extractedVarMap.get(item.name)?.ok" :size="11" />
                  <X v-else :size="11" />
                </span>
              </div>
              <select class="api-cell-select" :value="item.source" @change="apiTesting.updateVarExtract(index, { source: ($event.target as HTMLSelectElement).value })">
                <option v-for="src in extractSources" :key="src.value" :value="src.value">{{ src.label }}</option>
              </select>
              <input class="api-cell-input" :value="item.target" placeholder="data.token" @input="apiTesting.updateVarExtract(index, { target: ($event.target as HTMLInputElement).value })" />
              <select class="api-cell-select" :value="item.scope" @change="apiTesting.updateVarExtract(index, { scope: ($event.target as HTMLSelectElement).value })">
                <option v-for="scope in extractScopes" :key="scope.value" :value="scope.value">{{ scope.label }}</option>
              </select>
              <button type="button" class="api-grid-del" aria-label="删除提取规则" @click="apiTesting.removeVarExtract(index)">
                <X :size="13" />
              </button>
            </div>
            <div class="api-grid-row is-extract-cols is-ghost">
              <span class="api-grid-check" />
              <input class="api-cell-input" placeholder="新变量名..." @input="commitGhostVarExtract('name', $event)" />
              <span class="api-cell-ghost-tag">JSON Path</span>
              <input class="api-cell-input" placeholder="data.token..." @input="commitGhostVarExtract('target', $event)" />
              <span class="api-cell-ghost-tag">当前环境</span>
              <span />
            </div>
          </div>
        </div>

        <div>
          <div class="api-panel-heading">
            <span>集合变量（动态内置：&#123;&#123;$timestamp&#125;&#125; · &#123;&#123;$isoTimestamp&#125;&#125; · &#123;&#123;$uuid&#125;&#125; · &#123;&#123;$randomInt&#125;&#125;）</span>
          </div>
          <div class="api-grid-table">
            <div class="api-grid-head is-kv-cols">
              <span />
              <span>变量名</span>
              <span>值</span>
              <span />
            </div>
            <div
              v-for="(variable, index) in apiTesting.draftCollection?.variables ?? []"
              :key="variable.id"
              class="api-grid-row is-kv-cols"
              :class="{ 'is-disabled': !variable.enabled }"
            >
              <label class="api-grid-check">
                <input type="checkbox" :checked="variable.enabled" @change="apiTesting.updateCollectionVariable(index, { enabled: ($event.target as HTMLInputElement).checked })" />
              </label>
              <input class="api-cell-input" :value="variable.name" placeholder="host" @input="apiTesting.updateCollectionVariable(index, { name: ($event.target as HTMLInputElement).value })" />
              <input class="api-cell-input" :type="variable.secret ? 'password' : 'text'" :value="variable.value" placeholder="变量值" @input="apiTesting.updateCollectionVariable(index, { value: ($event.target as HTMLInputElement).value })" />
              <button type="button" class="api-grid-del" aria-label="删除变量" @click="apiTesting.removeCollectionVariable(index)">
                <X :size="13" />
              </button>
            </div>
            <div class="api-grid-row is-kv-cols is-ghost">
              <span class="api-grid-check" />
              <input class="api-cell-input" placeholder="添加集合变量名..." @input="commitGhostColVar('name', $event)" />
              <input class="api-cell-input" placeholder="变量值..." @input="commitGhostColVar('value', $event)" />
              <span />
            </div>
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.editorTab === 'assertions'" class="api-editor-panel" aria-label="断言">
        <div class="api-panel-heading">
          <span>断言（响应返回后直接在每行显示通过/失败状态）</span>
        </div>
        <div class="api-grid-table">
          <div class="api-grid-head is-assert-cols">
            <span />
            <span>类型</span>
            <span>目标</span>
            <span>条件</span>
            <span>期望值</span>
            <span />
          </div>
          <div
            v-for="(assertion, index) in apiTesting.selectedRequest.assertions"
            :key="assertion.id"
            class="api-grid-row is-assert-cols"
            :class="{ 'is-disabled': !assertion.enabled }"
          >
            <label class="api-grid-check">
              <input type="checkbox" :checked="assertion.enabled" @change="apiTesting.updateAssertion(index, { enabled: ($event.target as HTMLInputElement).checked })" />
            </label>
            <select class="api-cell-select" :value="assertion.kind" @change="apiTesting.updateAssertion(index, { kind: ($event.target as HTMLSelectElement).value })">
              <option v-for="kind in assertionKinds" :key="kind.value" :value="kind.value">{{ kind.label }}</option>
            </select>
            <input class="api-cell-input" :value="assertion.target" placeholder="data.id / Header" @input="apiTesting.updateAssertion(index, { target: ($event.target as HTMLInputElement).value })" />
            <select class="api-cell-select" :value="assertion.operator" @change="apiTesting.updateAssertion(index, { operator: ($event.target as HTMLSelectElement).value })">
              <option v-for="operator in assertionOperators" :key="operator.value" :value="operator.value">{{ operator.label }}</option>
            </select>
            <div class="api-cell-with-badge">
              <input class="api-cell-input" :value="assertion.expected" placeholder="200" @input="apiTesting.updateAssertion(index, { expected: ($event.target as HTMLInputElement).value })" />
              <span
                v-if="assertionResultMap.get(assertion.id)"
                class="api-inline-eval"
                :class="assertionResultMap.get(assertion.id)?.passed ? 'is-ok' : 'is-fail'"
                :title="assertionResultMap.get(assertion.id)?.passed ? '通过' : `实际: ${assertionResultMap.get(assertion.id)?.actual || assertionResultMap.get(assertion.id)?.message}`"
              >
                <CheckCircle2 v-if="assertionResultMap.get(assertion.id)?.passed" :size="12" />
                <XCircle v-else :size="12" />
              </span>
            </div>
            <button type="button" class="api-grid-del" aria-label="删除断言" @click="apiTesting.removeAssertion(index)">
              <X :size="13" />
            </button>
          </div>
          <div class="api-grid-row is-assert-cols is-ghost">
            <span class="api-grid-check" />
            <span class="api-cell-ghost-tag">JSON</span>
            <input class="api-cell-input" placeholder="输入 JSON Path..." @input="commitGhostAssertion('target', $event)" />
            <span class="api-cell-ghost-tag">等于</span>
            <input class="api-cell-input" placeholder="期望值..." @input="commitGhostAssertion('expected', $event)" />
            <span />
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.editorTab === 'settings'" class="api-editor-panel api-vars-stack" aria-label="请求设置">
        <div class="api-auth-card">
          <div class="api-panel-heading">
            <span>请求传输设置</span>
            <button type="button" class="api-mini-link" @click="apiTesting.openCodeModal()">
              <Code2 :size="12" />
              <span>生成多语言代码</span>
            </button>
          </div>
          <label class="api-setting-toggle">
            <input
              type="checkbox"
              :checked="currentSettings.followRedirects"
              @change="apiTesting.updateRequestSettings({ followRedirects: ($event.target as HTMLInputElement).checked })"
            />
            <div>
              <strong>自动跟随重定向 (3xx)</strong>
              <small>关闭后可直接查看 301/302 响应头中的 Location</small>
            </div>
          </label>
          <label class="api-setting-toggle">
            <input
              type="checkbox"
              :checked="currentSettings.insecureSkipVerify"
              @change="apiTesting.updateRequestSettings({ insecureSkipVerify: ($event.target as HTMLInputElement).checked })"
            />
            <div>
              <strong>忽略 TLS/SSL 证书验证</strong>
              <small>测试内网或本地自签名 HTTPS 服务时开启</small>
            </div>
          </label>
        </div>

        <div class="api-auth-card">
          <div class="api-panel-heading">
            <span>集合默认认证（供请求选择「继承集合」时复用）</span>
          </div>
          <div class="api-auth-segmented">
            <button
              v-for="item in collectionAuthTypes"
              :key="item.value"
              type="button"
              :class="{ 'is-active': collectionAuth.type === item.value }"
              @click="apiTesting.updateCollectionAuth({ type: item.value })"
            >
              {{ item.label }}
            </button>
          </div>
          <div v-if="collectionAuth.type === 'bearer'" class="api-auth-fields">
            <label class="api-field">
              <span>Token</span>
              <div class="api-secret-row">
                <input
                  class="api-input"
                  :type="showColAuthSecret ? 'text' : 'password'"
                  :value="collectionAuth.token || ''"
                  placeholder="{{token}}"
                  @input="apiTesting.updateCollectionAuth({ token: ($event.target as HTMLInputElement).value })"
                />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showColAuthSecret = !showColAuthSecret">
                  <EyeOff v-if="showColAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>
          <div v-else-if="collectionAuth.type === 'basic'" class="api-auth-fields">
            <label class="api-field">
              <span>用户名</span>
              <input class="api-input" :value="collectionAuth.username || ''" @input="apiTesting.updateCollectionAuth({ username: ($event.target as HTMLInputElement).value })" />
            </label>
            <label class="api-field">
              <span>密码</span>
              <div class="api-secret-row">
                <input class="api-input" :type="showColAuthSecret ? 'text' : 'password'" :value="collectionAuth.password || ''" @input="apiTesting.updateCollectionAuth({ password: ($event.target as HTMLInputElement).value })" />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showColAuthSecret = !showColAuthSecret">
                  <EyeOff v-if="showColAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>
          <div v-else-if="collectionAuth.type === 'apikey'" class="api-auth-fields">
            <label class="api-field">
              <span>位置</span>
              <select class="api-input" :value="collectionAuth.in || 'header'" @change="apiTesting.updateCollectionAuth({ in: ($event.target as HTMLSelectElement).value })">
                <option value="header">请求头 (Header)</option>
                <option value="query">查询参数 (Query)</option>
              </select>
            </label>
            <label class="api-field">
              <span>键名 (Key)</span>
              <input class="api-input" :value="collectionAuth.key || ''" placeholder="X-API-Key" @input="apiTesting.updateCollectionAuth({ key: ($event.target as HTMLInputElement).value })" />
            </label>
            <label class="api-field">
              <span>键值 (Value)</span>
              <div class="api-secret-row">
                <input class="api-input" :type="showColAuthSecret ? 'text' : 'password'" :value="collectionAuth.value || ''" placeholder="{{apiKey}}" @input="apiTesting.updateCollectionAuth({ value: ($event.target as HTMLInputElement).value })" />
                <button type="button" class="api-icon-micro" aria-label="切换可见" @click="showColAuthSecret = !showColAuthSecret">
                  <EyeOff v-if="showColAuthSecret" :size="14" />
                  <Eye v-else :size="14" />
                </button>
              </div>
            </label>
          </div>
        </div>
      </section>

      <section v-else class="api-editor-panel" aria-label="接口文档">
        <div class="api-panel-heading">
          <span>接口说明 / 备注</span>
        </div>
        <textarea
          class="api-docs-textarea"
          :value="apiTesting.selectedRequest.notes || ''"
          placeholder="记录接口用途、参数说明、业务约束或联调备注..."
          @input="apiTesting.updateRequest({ notes: ($event.target as HTMLTextAreaElement).value })"
        />
      </section>
    </template>

    <div v-else class="api-empty-panel">
      <Code2 :size="24" />
      <strong>选择或新建一个接口开始调试</strong>
    </div>
  </section>
</template>
