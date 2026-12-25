<script setup lang="ts">
import { CheckCircle2, ChevronsDownUp, ChevronsUpDown, Clock3, Copy, Download, FileText, Radio, Search, Send, Square, Trash2, Volume2, XCircle } from '@lucide/vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { highlightJsonHtml, parseSetCookieHeaders, parseSseFrames } from '../../services/apiTestingApi'
import { useAPITestingStore, type APIResponseTab } from '../../stores/apiTesting'
import FancunButton from '../ui/FancunButton.vue'
import ApiJsonViewer from './ApiJsonViewer.vue'

const LARGE_JSON_TEXT_BYTES = 100 * 1024
const LARGE_JSON_NODE_LIMIT = 1500

type BodyViewMode = 'tree' | 'pretty' | 'raw' | 'sse' | 'html' | 'media'

const apiTesting = useAPITestingStore()
const forceJsonTree = ref(false)
const viewMode = ref<BodyViewMode>('tree')
const bodyFilter = ref('')
const expandSignal = ref<{ mode: 'expand' | 'collapse'; seq: number } | null>(null)
const nowMs = ref(Date.now())
let elapsedTimer: number | undefined

const parsedCookies = computed(() => parseSetCookieHeaders(apiTesting.lastResult?.headers ?? []))
const mediaMime = computed(() => (apiTesting.lastResult?.contentType || '').split(';')[0].trim().toLowerCase())
const isImageResponse = computed(() => Boolean(apiTesting.lastResult?.bodyBase64) && mediaMime.value.startsWith('image/'))
const isAudioResponse = computed(() => Boolean(apiTesting.lastResult?.bodyBase64) && mediaMime.value.startsWith('audio/'))
const isMediaResponse = computed(() => isImageResponse.value || isAudioResponse.value)
const mediaDataUrl = computed(() =>
  isMediaResponse.value && apiTesting.lastResult?.bodyBase64 ? `data:${mediaMime.value};base64,${apiTesting.lastResult.bodyBase64}` : '',
)

const isSseResponse = computed(() => {
  const res = apiTesting.lastResult
  if (!res) return false
  if (res.streaming) return true
  if ((res.contentType || '').toLowerCase().includes('text/event-stream')) return true
  return /^data:/m.test(res.body || '')
})
const isHtmlResponse = computed(() => (apiTesting.lastResult?.contentType || '').toLowerCase().includes('text/html'))

const sseFrames = computed(() => {
  if (!isSseResponse.value) return []
  const all = parseSseFrames(apiTesting.lastResult?.body || '')
  const query = bodyFilter.value.trim().toLowerCase()
  if (!query) return all
  return all.filter((f) => f.event.toLowerCase().includes(query) || f.data.toLowerCase().includes(query) || f.id.toLowerCase().includes(query))
})

const responseTabs = computed<Array<{ id: APIResponseTab; label: string; badge?: string }>>(() => [
  { id: 'body', label: '响应' },
  { id: 'headers', label: '响应头', badge: apiTesting.lastResult?.headers.length ? String(apiTesting.lastResult.headers.length) : '' },
  { id: 'cookies', label: 'Cookies', badge: parsedCookies.value.length ? String(parsedCookies.value.length) : '' },
  { id: 'assertions', label: '断言', badge: apiTesting.lastResult?.assertionResults.length ? `${apiTesting.lastResult.passed}/${apiTesting.lastResult.assertionResults.length}` : '' },
  { id: 'timeline', label: '实际请求' },
  { id: 'history', label: '历史', badge: apiTesting.runHistory.length ? String(apiTesting.runHistory.length) : '' },
])

const currentRunning = computed(() =>
  apiTesting.selectedRequest ? apiTesting.isRequestRunning(apiTesting.selectedRequest.id) : apiTesting.isRunning,
)
const currentStopping = computed(() =>
  apiTesting.selectedRequest ? apiTesting.isRequestStopping(apiTesting.selectedRequest.id) : apiTesting.isStopping,
)
const elapsedSeconds = computed(() => {
  const startedAt = apiTesting.currentRunStartedAt
  if (!currentRunning.value || !startedAt) return 0
  return Math.max(0, Math.floor((nowMs.value - startedAt) / 1000))
})

watch(
  currentRunning,
  (running) => {
    if (elapsedTimer !== undefined) {
      window.clearInterval(elapsedTimer)
      elapsedTimer = undefined
    }
    if (running) {
      nowMs.value = Date.now()
      elapsedTimer = window.setInterval(() => {
        nowMs.value = Date.now()
      }, 500)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (elapsedTimer !== undefined) {
    window.clearInterval(elapsedTimer)
    elapsedTimer = undefined
  }
})

const statusTone = computed(() => {
  const result = apiTesting.lastResult
  if (!result) return 'idle'
  if (!result.ok || result.statusCode >= 500 || result.failed > 0) return 'danger'
  if (result.statusCode >= 400) return 'warning'
  if (result.statusCode >= 300) return 'info'
  return 'ok'
})

type ResponseBodyView = { kind: 'json'; value: unknown; rawLength: number } | { kind: 'text'; text: string }

const responseBody = computed<ResponseBodyView>(() => {
  const body = apiTesting.lastResult?.body || ''
  if (apiTesting.lastResult?.streaming) return { kind: 'text', text: body || 'SSE 连接已建立，暂未收到事件' }
  if (!body) return { kind: 'text', text: '没有响应体' }
  try {
    return { kind: 'json', value: JSON.parse(body), rawLength: body.length }
  } catch {
    return { kind: 'text', text: body }
  }
})

watch(
  () => apiTesting.lastResult,
  (next, prev) => {
    const sameStream = Boolean(next?.streaming && prev?.streaming && next?.requestUrl === prev?.requestUrl)
    if (sameStream) return
    forceJsonTree.value = false
    bodyFilter.value = ''
    if (next?.bodyBase64) {
      viewMode.value = 'media'
    } else if (next && (next.streaming || (next.contentType || '').toLowerCase().includes('text/event-stream') || /^data:/m.test(next.body || ''))) {
      viewMode.value = 'sse'
    } else if (next && (next.contentType || '').toLowerCase().includes('text/html')) {
      viewMode.value = 'html'
    } else {
      viewMode.value = 'tree'
    }
  },
)

function exceedsJsonNodeLimit(value: unknown, limit: number): boolean {
  let count = 0
  const stack: unknown[] = [value]
  while (stack.length > 0) {
    const current = stack.pop()
    count += 1
    if (count > limit) return true
    if (Array.isArray(current)) {
      for (let i = 0; i < current.length; i += 1) {
        stack.push(current[i])
      }
    } else if (current !== null && typeof current === 'object') {
      for (const item of Object.values(current)) {
        stack.push(item)
      }
    }
  }
  return false
}

const isLargeJson = computed(() => {
  if (responseBody.value.kind !== 'json') return false
  if (responseBody.value.rawLength > LARGE_JSON_TEXT_BYTES) return true
  return exceedsJsonNodeLimit(responseBody.value.value, LARGE_JSON_NODE_LIMIT)
})

const prettyBodyText = computed(() => {
  if (responseBody.value.kind === 'json') {
    try {
      return JSON.stringify(responseBody.value.value, null, 2)
    } catch {
      return apiTesting.lastResult?.body || ''
    }
  }
  return responseBody.value.text
})

const formattedLargeJsonText = computed(() => {
  if (responseBody.value.kind !== 'json' || !isLargeJson.value || forceJsonTree.value) return ''
  return prettyBodyText.value
})

const prettyHighlightedLines = computed(() => {
  if (viewMode.value !== 'pretty' || responseBody.value.kind !== 'json') return []
  const raw = prettyBodyText.value
  if (raw.length > LARGE_JSON_TEXT_BYTES * 2) return []
  return highlightJsonHtml(raw).split('\n')
})

const filteredBodyState = computed(() => {
  const query = bodyFilter.value.trim().toLowerCase()
  if (!query || viewMode.value === 'sse' || viewMode.value === 'media') return { active: false, matchCount: 0, text: '' }
  const source = viewMode.value === 'raw' ? (apiTesting.lastResult?.body || '') : prettyBodyText.value
  const lines = source.split('\n')
  const matched = lines.filter((line) => line.toLowerCase().includes(query))
  return {
    active: true,
    matchCount: matched.length,
    text: matched.length ? matched.join('\n') : '未匹配到包含该关键字的行',
  }
})

type ResponseDiagnostic = { label: string; tone: 'neutral' | 'warning' | 'danger' }

const responseDiagnostics = computed<ResponseDiagnostic[]>(() => {
  const result = apiTesting.lastResult
  if (!result) return []

  const diagnostics: ResponseDiagnostic[] = []
  if (result.contentType?.trim()) diagnostics.push({ label: result.contentType.trim(), tone: 'neutral' })
  if (result.bodyTruncated) diagnostics.push({ label: '响应已截断', tone: 'warning' })
  if (result.missingVariables?.length) {
    diagnostics.push({ label: `缺失变量：${result.missingVariables.join('、')}`, tone: 'warning' })
  }
  const okExtracted = (result.extractedVariables ?? []).filter((item) => item.ok)
  if (okExtracted.length) {
    diagnostics.push({ label: `已提取：${okExtracted.map((v) => v.name).join('、')}`, tone: 'neutral' })
  }
  if (result.error?.trim()) diagnostics.push({ label: `错误：${result.error.trim()}`, tone: 'danger' })
  return diagnostics
})

const timingTooltip = computed(() => {
  const t = apiTesting.lastResult?.timing
  if (!t) return ''
  return `DNS ${t.dnsMs}ms · TCP ${t.connectMs}ms · TLS ${t.tlsMs}ms · TTFB ${t.ttfbMs}ms · 下载 ${t.downloadMs}ms`
})

function triggerExpand(mode: 'expand' | 'collapse') {
  expandSignal.value = { mode, seq: (expandSignal.value?.seq ?? 0) + 1 }
}

function formatBytes(bytes: number) {
  if (!bytes) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

function formatTime(ts: number) {
  return new Date(ts).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
}
</script>

<template>
  <aside class="api-response-panel" aria-label="API 响应">
    <div v-if="currentRunning" class="api-loading-bar" aria-hidden="true" />

    <template v-if="apiTesting.lastResult || apiTesting.responseTab === 'history'">
      <header class="api-response-head">
        <div v-if="apiTesting.lastResult" class="api-response-status-bar">
          <div class="api-response-meta" :class="`is-${statusTone}`">
            <strong class="api-status-badge">{{ apiTesting.lastResult.statusCode || '--' }} {{ apiTesting.lastResult.statusText.replace(String(apiTesting.lastResult.statusCode), '').trim() }}</strong>
            <span v-if="apiTesting.lastResult.streaming" class="api-sse-pill">
              <Radio :size="11" />
              SSE
            </span>
            <span class="api-meta-chip" :title="timingTooltip">{{ apiTesting.lastResult.durationMs }} ms</span>
            <span class="api-meta-chip">{{ formatBytes(apiTesting.lastResult.bodySize) }}</span>
            <span
              v-if="apiTesting.lastResult.assertionResults.length"
              class="api-meta-chip"
              :class="apiTesting.lastResult.failed > 0 ? 'is-fail-chip' : 'is-pass-chip'"
            >
              断言 {{ apiTesting.lastResult.passed }}/{{ apiTesting.lastResult.assertionResults.length }}
            </span>
          </div>
          <div class="api-response-quick">
            <button type="button" class="api-icon-micro" title="保存响应到文件" aria-label="保存到文件" @click="apiTesting.saveResponseBodyToFile()">
              <Download :size="13" />
            </button>
            <button type="button" class="api-mini-link" title="复制响应内容" @click="apiTesting.copyResponseBody()">
              <Copy :size="12" />
              <span>复制</span>
            </button>
          </div>
        </div>
        <nav class="api-response-tabs" aria-label="响应内容">
          <button v-for="tab in responseTabs" :key="tab.id" :class="{ 'is-active': apiTesting.responseTab === tab.id }" @click="apiTesting.responseTab = tab.id">
            <span>{{ tab.label }}</span>
            <small v-if="tab.badge" class="api-tab-badge">{{ tab.badge }}</small>
          </button>
        </nav>
      </header>

      <div v-if="responseDiagnostics.length && apiTesting.responseTab !== 'history'" class="api-response-diagnostics" aria-label="响应诊断">
        <span v-for="diagnostic in responseDiagnostics" :key="`${diagnostic.tone}:${diagnostic.label}`" :class="`is-${diagnostic.tone}`">
          {{ diagnostic.label }}
        </span>
      </div>

      <section v-if="apiTesting.responseTab === 'history'" class="api-response-section">
        <div class="api-section-title">
          <span>会话历史（最近 {{ apiTesting.runHistory.length }} 次）</span>
          <button v-if="apiTesting.runHistory.length" type="button" class="api-mini-link" @click="apiTesting.clearRunHistory()">
            <Trash2 :size="12" />
            <span>清空</span>
          </button>
        </div>
        <div class="api-history-list">
          <button
            v-for="item in apiTesting.runHistory"
            :key="item.id"
            type="button"
            class="api-history-row"
            @click="apiTesting.selectHistoryItem(item)"
          >
            <span class="api-method-text" :class="`is-${item.result.method.toLowerCase()}`">{{ item.result.method || 'GET' }}</span>
            <strong>{{ item.requestName }}</strong>
            <span :class="item.result.ok && item.result.statusCode < 400 ? 'is-ok' : 'is-danger'">{{ item.result.statusCode || 'ERR' }}</span>
            <small>{{ item.result.durationMs }} ms</small>
            <small>{{ formatTime(item.timestamp) }}</small>
          </button>
          <div v-if="!apiTesting.runHistory.length" class="api-empty-row">暂无运行历史</div>
        </div>
      </section>

      <section v-else-if="apiTesting.responseTab === 'body' && apiTesting.lastResult" class="api-response-section">
        <div class="api-section-title">
          <div class="api-body-view-modes">
            <button v-if="isMediaResponse" type="button" :class="{ 'is-active': viewMode === 'media' }" @click="viewMode = 'media'">
              {{ isAudioResponse ? '音频播放' : '图片预览' }}
            </button>
            <button v-if="isSseResponse" type="button" :class="{ 'is-active': viewMode === 'sse' }" @click="viewMode = 'sse'">
              SSE 事件流 ({{ sseFrames.length }})
            </button>
            <button v-if="responseBody.kind === 'json'" type="button" :class="{ 'is-active': viewMode === 'tree' }" @click="viewMode = 'tree'">
              树形
            </button>
            <button v-if="responseBody.kind === 'json'" type="button" :class="{ 'is-active': viewMode === 'pretty' }" @click="viewMode = 'pretty'">
              源码
            </button>
            <button v-if="isHtmlResponse" type="button" :class="{ 'is-active': viewMode === 'html' }" @click="viewMode = 'html'">
              预览
            </button>
            <button type="button" :class="{ 'is-active': viewMode === 'raw' }" @click="viewMode = 'raw'">
              原始
            </button>
          </div>

          <div v-if="!isMediaResponse" class="api-response-search">
            <Search :size="12" />
            <input v-model="bodyFilter" type="text" placeholder="搜索响应..." aria-label="过滤响应内容" />
            <small v-if="filteredBodyState.active">{{ filteredBodyState.matchCount }} 行</small>
          </div>

          <div class="flex items-center gap-1 shrink-0">
            <template v-if="responseBody.kind === 'json' && viewMode === 'tree' && (!isLargeJson || forceJsonTree)">
              <button type="button" class="api-icon-micro" title="全部展开" aria-label="全部展开" @click="triggerExpand('expand')">
                <ChevronsUpDown :size="13" />
              </button>
              <button type="button" class="api-icon-micro" title="全部折叠" aria-label="全部折叠" @click="triggerExpand('collapse')">
                <ChevronsDownUp :size="13" />
              </button>
            </template>
            <button
              v-if="responseBody.kind === 'json' && isLargeJson && viewMode === 'tree'"
              type="button"
              class="api-mini-link"
              @click="forceJsonTree = !forceJsonTree"
            >
              {{ forceJsonTree ? '切换快速文本预览' : '仍以树形展开 (节点较多)' }}
            </button>
          </div>
        </div>

        <div v-if="viewMode === 'media' && isMediaResponse" class="api-media-preview">
          <div v-if="isAudioResponse" class="api-audio-card">
            <Volume2 :size="26" />
            <strong>{{ mediaMime }} · {{ formatBytes(apiTesting.lastResult.bodySize) }}</strong>
            <audio controls :src="mediaDataUrl" class="api-audio-player" />
            <FancunButton size="sm" variant="secondary" @click="apiTesting.saveResponseBodyToFile()">
              <Download :size="13" />
              保存音频文件
            </FancunButton>
          </div>
          <div v-else-if="isImageResponse" class="api-image-card">
            <img :src="mediaDataUrl" alt="响应图片预览" />
            <small>{{ mediaMime }} · {{ formatBytes(apiTesting.lastResult.bodySize) }}</small>
          </div>
        </div>

        <div v-else-if="viewMode === 'sse' && isSseResponse" class="api-sse-stream">
          <article v-for="frame in sseFrames" :key="frame.index" class="api-sse-frame">
            <header class="api-sse-frame-head">
              <span class="api-sse-index">#{{ frame.index }}</span>
              <strong class="api-sse-event">{{ frame.event }}</strong>
              <small v-if="frame.id">id: {{ frame.id }}</small>
              <button type="button" class="api-sse-copy" title="复制该事件数据" @click="apiTesting.copyText(frame.isJson ? frame.prettyJson : frame.data, '已复制事件数据')">
                <Copy :size="11" />
              </button>
            </header>
            <pre v-if="frame.isJson" class="api-sse-frame-body" v-html="highlightJsonHtml(frame.prettyJson)" />
            <pre v-else class="api-sse-frame-body">{{ frame.data }}</pre>
          </article>
          <div v-if="!sseFrames.length" class="api-empty-row">
            {{ apiTesting.lastResult.streaming ? 'SSE 连接已建立，等待服务端推送事件...' : '未解析到 SSE 事件帧' }}
          </div>
        </div>

        <iframe
          v-else-if="viewMode === 'html' && isHtmlResponse"
          class="api-html-preview"
          sandbox=""
          :srcdoc="apiTesting.lastResult.body"
          title="HTML 响应预览"
        />
        <pre v-else-if="filteredBodyState.active" class="api-response-body">{{ filteredBodyState.text }}</pre>
        <pre v-else-if="viewMode === 'raw'" class="api-response-body">{{ apiTesting.lastResult.body || '没有响应体' }}</pre>
        <div v-else-if="viewMode === 'pretty' && prettyHighlightedLines.length" class="api-pretty-code">
          <div v-for="(line, idx) in prettyHighlightedLines" :key="idx" class="api-pretty-line">
            <span class="api-pretty-ln">{{ idx + 1 }}</span>
            <span class="api-pretty-text" v-html="line || ' '" />
          </div>
        </div>
        <template v-else-if="responseBody.kind === 'json'">
          <pre v-if="isLargeJson && !forceJsonTree" class="api-response-body">{{ formattedLargeJsonText }}</pre>
          <ApiJsonViewer v-else class="api-json-viewer" :value="responseBody.value" :expand-signal="expandSignal" root />
        </template>
        <pre v-else class="api-response-body">{{ responseBody.text }}</pre>
      </section>

      <section v-else-if="apiTesting.responseTab === 'headers' && apiTesting.lastResult" class="api-response-section">
        <div class="api-section-title">
          <span>响应头</span>
          <small>{{ apiTesting.lastResult.headers.length }}</small>
        </div>
        <div class="api-response-headers">
          <div v-for="header in apiTesting.lastResult.headers" :key="header.id">
            <span>{{ header.name }}</span>
            <small>{{ header.value }}</small>
          </div>
          <div v-if="!apiTesting.lastResult.headers.length" class="api-empty-row">暂无响应头</div>
        </div>
      </section>

      <section v-else-if="apiTesting.responseTab === 'cookies' && apiTesting.lastResult" class="api-response-section">
        <div class="api-section-title">
          <span>Set-Cookie</span>
          <small>{{ parsedCookies.length }}</small>
        </div>
        <div class="api-grid-table">
          <div class="api-grid-head is-cookie-cols">
            <span>名称</span>
            <span>值</span>
            <span>Path / Domain</span>
            <span>属性</span>
          </div>
          <div v-for="(cookie, idx) in parsedCookies" :key="`${cookie.name}:${idx}`" class="api-grid-row is-cookie-cols">
            <span class="api-cookie-name">{{ cookie.name }}</span>
            <span class="api-cookie-val" :title="cookie.value">{{ cookie.value }}</span>
            <span class="api-cookie-meta">{{ cookie.path }}{{ cookie.domain ? ` · ${cookie.domain}` : '' }}</span>
            <span class="api-cookie-flags">
              <small v-if="cookie.httpOnly">HttpOnly</small>
              <small v-if="cookie.secure">Secure</small>
              <small v-if="cookie.sameSite">{{ cookie.sameSite }}</small>
            </span>
          </div>
          <div v-if="!parsedCookies.length" class="api-empty-row">响应未返回 Set-Cookie</div>
        </div>
      </section>

      <section v-else-if="apiTesting.responseTab === 'timeline' && apiTesting.lastResult" class="api-response-section">
        <div class="api-section-title">
          <span>实际发出的请求与耗时瀑布</span>
        </div>
        <div class="api-timeline-body">
          <div v-if="apiTesting.lastResult.timing" class="api-timing-waterfall">
            <div><span>DNS</span><strong>{{ apiTesting.lastResult.timing.dnsMs }} ms</strong></div>
            <div><span>TCP</span><strong>{{ apiTesting.lastResult.timing.connectMs }} ms</strong></div>
            <div><span>TLS</span><strong>{{ apiTesting.lastResult.timing.tlsMs }} ms</strong></div>
            <div><span>TTFB</span><strong>{{ apiTesting.lastResult.timing.ttfbMs }} ms</strong></div>
            <div><span>下载</span><strong>{{ apiTesting.lastResult.timing.downloadMs }} ms</strong></div>
            <div><span>总计</span><strong>{{ apiTesting.lastResult.timing.totalMs }} ms</strong></div>
          </div>
          <div class="api-timeline-block">
            <strong>{{ apiTesting.lastResult.method }} {{ apiTesting.lastResult.requestUrl }}</strong>
          </div>
          <div class="api-timeline-block">
            <span class="api-timeline-label">请求头 ({{ apiTesting.lastResult.sentHeaders?.length ?? 0 }})</span>
            <div class="api-response-headers">
              <div v-for="header in apiTesting.lastResult.sentHeaders ?? []" :key="header.id">
                <span>{{ header.name }}</span>
                <small>{{ header.value }}</small>
              </div>
              <div v-if="!(apiTesting.lastResult.sentHeaders?.length ?? 0)" class="api-empty-row">无自定义请求头</div>
            </div>
          </div>
          <div v-if="apiTesting.lastResult.sentBody" class="api-timeline-block">
            <span class="api-timeline-label">发送的正文</span>
            <pre class="api-response-body">{{ apiTesting.lastResult.sentBody }}</pre>
          </div>
          <div v-if="apiTesting.lastResult.extractedVariables?.length" class="api-timeline-block">
            <span class="api-timeline-label">后置变量提取</span>
            <div class="api-assertion-results">
              <div
                v-for="ext in apiTesting.lastResult.extractedVariables"
                :key="`${ext.scope}:${ext.name}`"
                class="api-assertion-result"
                :class="{ 'is-passed': ext.ok }"
              >
                <CheckCircle2 v-if="ext.ok" :size="15" />
                <XCircle v-else :size="15" />
                <span>{{ ext.name }} ({{ ext.scope === 'collection' ? '集合' : '环境' }})</span>
                <small>{{ ext.ok ? ext.value : ext.message }}</small>
              </div>
            </div>
          </div>
        </div>
      </section>

      <section v-else-if="apiTesting.lastResult" class="api-response-section">
        <div class="api-section-title">
          <span>断言结果</span>
          <small>{{ apiTesting.lastResult.passed }}/{{ apiTesting.lastResult.assertionResults.length }}</small>
        </div>
        <div class="api-assertion-results">
          <div v-for="assertion in apiTesting.lastResult.assertionResults" :key="assertion.id" class="api-assertion-result" :class="{ 'is-passed': assertion.passed }">
            <CheckCircle2 v-if="assertion.passed" :size="15" />
            <XCircle v-else :size="15" />
            <span>{{ assertion.kind }} {{ assertion.target || assertion.operator }}</span>
            <small>{{ assertion.actual || assertion.message }}</small>
          </div>
          <div v-if="!apiTesting.lastResult.assertionResults.length" class="api-empty-row">没有启用的断言</div>
        </div>
      </section>
    </template>

    <div v-else-if="currentRunning" class="api-empty-panel">
      <Clock3 :size="24" />
      <strong>{{ currentStopping ? '正在停止请求' : '正在接收响应' }} · {{ elapsedSeconds }}s</strong>
      <small v-if="apiTesting.requestTimeoutSeconds" class="text-xs text-[var(--muted)]">超时设置 {{ apiTesting.requestTimeoutSeconds }}s</small>
      <FancunButton size="sm" variant="secondary" :disabled="currentStopping" @click="apiTesting.stopSelectedRequest()">
        <Square :size="12" />
        停止请求
      </FancunButton>
    </div>

    <div v-else class="api-empty-panel">
      <div class="api-empty-card">
        <FileText :size="24" />
        <strong>准备就绪</strong>
        <p>点击发送或按快捷键执行当前接口，响应、耗时瀑布、SSE 事件流与音频/图片将展示在这里</p>
        <div class="api-empty-cta">
          <FancunButton v-if="apiTesting.selectedRequest" size="sm" variant="primary" @click="apiTesting.runSelectedRequest()">
            <Send :size="13" />
            立即发送
          </FancunButton>
          <FancunButton v-if="apiTesting.runHistory.length" size="sm" variant="secondary" @click="apiTesting.responseTab = 'history'">
            历史记录 ({{ apiTesting.runHistory.length }})
          </FancunButton>
        </div>
        <div class="api-shortcut-grid">
          <div><kbd>Ctrl+Enter</kbd><span>发送请求</span></div>
          <div><kbd>Ctrl+S</kbd><span>保存集合</span></div>
          <div><kbd>Ctrl+K</kbd><span>搜索接口</span></div>
          <div><kbd>Ctrl+L</kbd><span>聚焦地址栏</span></div>
        </div>
      </div>
    </div>
  </aside>
</template>
