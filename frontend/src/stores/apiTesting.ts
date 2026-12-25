import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import { Clipboard, Dialogs } from '@wailsio/runtime'
import {
  commitPushAPIGit,
  configureAPIGit,
  createAPICollection,
  defaultAPIAuth,
  defaultAPIRequestSettings,
  deleteAPICollection,
  exportAPICollection,
  extractParamsFromUrl,
  generateCurlCommand,
  generateFetchSnippet,
  getAPIGitStatus,
  getAPIRunSnapshot,
  getAPITestingStatus,
  importAPIRequests,
  newAPIAssertion,
  newAPIEnvironment,
  newAPIFormField,
  newAPIHeader,
  newAPIParam,
  newAPIRequest,
  newAPIVarExtract,
  newAPIVariable,
  previewResolvedUrl,
  pullAPIGit,
  runAPICollection,
  runAPIRequest,
  saveAPIResponseBinary,
  saveAPIResponseBody,
  setActiveAPICollection,
  stopAPIRequest,
  syncUrlQueryWithParams,
  upsertAPICollection,
} from '../services/apiTestingApi'
import type {
  APIAssertion,
  APIAuthConfig,
  APICollection,
  APICollectionRunResult,
  APIEnvironment,
  APIExtractedVariable,
  APIFormField,
  APIGitStatus,
  APIHeader,
  APIParam,
  APIRequest,
  APIRequestSettings,
  APIRunHistoryItem,
  APIRunResult,
  APITestingStatus,
  APIVarExtract,
  APIVariable,
} from '../types/fancun'

export type APIEditorTab = 'params' | 'auth' | 'headers' | 'body' | 'variables' | 'assertions' | 'settings' | 'docs'
export type APIResponseTab = 'body' | 'headers' | 'cookies' | 'assertions' | 'timeline' | 'history'

const ARMED_TIMEOUT_MS = 5000
const MAX_RUN_HISTORY = 30

export const useAPITestingStore = defineStore('api-testing', () => {
  const status = ref<APITestingStatus | null>(null)
  const draftCollection = ref<APICollection | null>(null)
  const selectedCollectionId = ref('')
  const selectedRequestId = ref('')
  const selectedEnvironmentId = ref('')
  const editorTab = ref<APIEditorTab>('params')
  const responseTab = ref<APIResponseTab>('body')
  const lastResult = shallowRef<APIRunResult | null>(null)
  const responseByRequestId = shallowRef<Record<string, APIRunResult>>({})
  const openRequestIds = ref<string[]>([])
  const feedback = ref('')
  const feedbackTone = ref<'success' | 'danger'>('success')
  const saveFeedback = ref('')
  const saveFeedbackTone = ref<'success' | 'danger'>('success')
  const loadError = ref('')
  const isLoading = ref(false)
  const isSaving = ref(false)
  const runningRequestIds = ref<Record<string, boolean>>({})
  const stoppingRequestIds = ref<Record<string, boolean>>({})
  const runIdByRequestId = ref<Record<string, string>>({})
  const runStartedAtByRequestId = ref<Record<string, number>>({})
  const requestTimeoutSeconds = ref(30)
  const isImporting = ref(false)
  const isGitSyncing = ref(false)
  const isDirty = ref(false)
  const isEnvironmentPanelOpen = ref(false)
  const envDeleteArmedId = ref('')
  const gitStatus = ref<APIGitStatus | null>(null)
  const searchQuery = ref('')
  // ponytail: in-memory session history capped at 30 entries; persist to SQLite if cross-restart history is needed.
  const runHistory = shallowRef<APIRunHistoryItem[]>([])
  const isRunnerOpen = ref(false)
  const isCodeModalOpen = ref(false)
  const runnerFolder = ref('')
  const isCollectionRunning = ref(false)
  const collectionRunResult = shallowRef<APICollectionRunResult | null>(null)
  const snapshotTimers = new Map<string, number>()
  const snapshotDelayTimers = new Map<string, number>()
  const lastSnapshotMetaByRunId = new Map<string, { bodySize: number; statusCode: number; running: boolean }>()
  let feedbackTimer: number | undefined
  let saveFeedbackTimer: number | undefined
  let envDeleteArmedTimer: number | undefined

  const isRunning = computed(() => Boolean(selectedRequestId.value && runningRequestIds.value[selectedRequestId.value]))
  const isStopping = computed(() => Boolean(selectedRequestId.value && stoppingRequestIds.value[selectedRequestId.value]))
  const currentRunId = computed(() => (selectedRequestId.value ? runIdByRequestId.value[selectedRequestId.value] ?? '' : ''))
  const currentRunStartedAt = computed(() => (selectedRequestId.value ? runStartedAtByRequestId.value[selectedRequestId.value] ?? 0 : 0))

  function isRequestRunning(requestId: string) {
    return Boolean(requestId && runningRequestIds.value[requestId])
  }

  function isRequestStopping(requestId: string) {
    return Boolean(requestId && stoppingRequestIds.value[requestId])
  }

  const collections = computed(() => status.value?.collections ?? [])
  const treeCollections = computed(() => {
    if (!draftCollection.value) return collections.value
    const replaced = collections.value.map((collection) => (collection.id === draftCollection.value?.id ? draftCollection.value : collection))
    if (replaced.some((collection) => collection.id === draftCollection.value?.id)) return replaced
    return [...replaced, draftCollection.value]
  })
  const requestCount = computed(() => treeCollections.value.reduce((total, collection) => total + collection.requests.length, 0))
  const selectedRequest = computed(() => draftCollection.value?.requests.find((request) => request.id === selectedRequestId.value) ?? null)
  const openRequests = computed(() => {
    const requests = draftCollection.value?.requests ?? []
    const openIds = new Set(openRequestIds.value)
    return requests.filter((request) => openIds.has(request.id))
  })
  const selectedEnvironment = computed(
    () => draftCollection.value?.environments.find((environment) => environment.id === selectedEnvironmentId.value) ?? null,
  )
  const activeVariablesMap = computed<Record<string, string>>(() => {
    const vars: Record<string, string> = {}
    for (const variable of draftCollection.value?.variables ?? []) {
      if (variable.enabled && variable.name.trim()) vars[variable.name.trim()] = variable.value
    }
    for (const variable of selectedEnvironment.value?.variables ?? []) {
      if (variable.enabled && variable.name.trim()) vars[variable.name.trim()] = variable.value
    }
    return vars
  })
  const resolvedUrlPreview = computed(() => {
    const req = selectedRequest.value
    if (!req?.url?.trim()) return ''
    return previewResolvedUrl(req.url, req.params ?? [], activeVariablesMap.value)
  })
  const dirtyRequestIds = computed<Set<string>>(() => {
    const set = new Set<string>()
    if (!isDirty.value || !draftCollection.value) return set
    const saved = status.value?.collections.find((c) => c.id === draftCollection.value?.id)
    const savedById = new Map((saved?.requests ?? []).map((r) => [r.id, r]))
    for (const req of draftCollection.value.requests) {
      const prev = savedById.get(req.id)
      if (!prev || JSON.stringify({ ...prev, updatedAt: 0 }) !== JSON.stringify({ ...req, updatedAt: 0 })) {
        set.add(req.id)
      }
    }
    return set
  })
  const enabledAssertionCount = computed(() => selectedRequest.value?.assertions.filter((assertion) => assertion.enabled).length ?? 0)
  const resultTone = computed(() => {
    if (!lastResult.value) return 'idle'
    if (!lastResult.value.ok) return 'error'
    return lastResult.value.failed > 0 ? 'failed' : 'passed'
  })

  async function load() {
    isLoading.value = true
    loadError.value = ''
    try {
      status.value = await getAPITestingStatus()
      selectCollection(status.value.activeCollectionId || status.value.collections[0]?.id || '')
      if (status.value.lastLoadError) {
        loadError.value = status.value.lastLoadError
        showFeedback(status.value.lastLoadError, 'danger')
      }
    } catch (error) {
      loadError.value = formatError(error, 'API 测试加载失败')
      showFeedback(loadError.value, 'danger')
    } finally {
      isLoading.value = false
    }
  }

  function selectCollection(id: string) {
    const collection = status.value?.collections.find((item) => item.id === id) ?? status.value?.collections[0]
    if (!collection) return
    selectedCollectionId.value = collection.id
    draftCollection.value = clone(collection)
    selectedRequestId.value = draftCollection.value.activeRequestId || draftCollection.value.requests[0]?.id || ''
    openRequestIds.value = selectedRequestId.value ? [selectedRequestId.value] : []
    selectedEnvironmentId.value = draftCollection.value.activeEnvironmentId || draftCollection.value.environments[0]?.id || ''
    isDirty.value = false
    lastResult.value = selectedRequestId.value ? responseByRequestId.value[selectedRequestId.value] ?? null : null
    gitStatus.value = null
    if (status.value && status.value.activeCollectionId !== collection.id) {
      status.value.activeCollectionId = collection.id
      void setActiveAPICollection(collection.id)
    }
    if (draftCollection.value.git?.path) void refreshGitStatus()
  }

  function selectRequest(id: string) {
    if (!draftCollection.value?.requests.some((request) => request.id === id)) return
    openRequestTab(id)
    selectedRequestId.value = id
    draftCollection.value.activeRequestId = id
    lastResult.value = responseByRequestId.value[id] ?? null
  }

  function openRequestTab(id: string) {
    if (!draftCollection.value?.requests.some((request) => request.id === id)) return
    if (!openRequestIds.value.includes(id)) {
      openRequestIds.value = [...openRequestIds.value, id]
    }
  }

  function closeRequestTab(id: string) {
    const index = openRequestIds.value.indexOf(id)
    if (index < 0) return
    const next = openRequestIds.value.filter((item) => item !== id)
    openRequestIds.value = next
    if (selectedRequestId.value !== id) return
    const fallback = next[index] ?? next[index - 1] ?? ''
    selectedRequestId.value = fallback
    if (draftCollection.value) draftCollection.value.activeRequestId = fallback
    lastResult.value = fallback ? responseByRequestId.value[fallback] ?? null : null
  }

  function closeOtherRequestTabs(id: string) {
    if (!draftCollection.value?.requests.some((request) => request.id === id)) return
    openRequestIds.value = [id]
    selectedRequestId.value = id
    draftCollection.value.activeRequestId = id
    lastResult.value = responseByRequestId.value[id] ?? null
  }

  function closeAllRequestTabs() {
    openRequestIds.value = []
    selectedRequestId.value = ''
    if (draftCollection.value) draftCollection.value.activeRequestId = ''
    lastResult.value = null
  }

  function closeTabsToRight(id: string) {
    const index = openRequestIds.value.indexOf(id)
    if (index < 0) return
    const closing = new Set(openRequestIds.value.slice(index + 1))
    openRequestIds.value = openRequestIds.value.slice(0, index + 1)
    if (closing.has(selectedRequestId.value)) {
      selectedRequestId.value = id
      if (draftCollection.value) draftCollection.value.activeRequestId = id
      lastResult.value = responseByRequestId.value[id] ?? null
    }
  }

  function selectEnvironment(id: string) {
    if (!draftCollection.value?.environments.some((environment) => environment.id === id)) return
    selectedEnvironmentId.value = id
    draftCollection.value.activeEnvironmentId = id
    touchDraft()
  }

  async function createCollection() {
    try {
      const nextStatus = await createAPICollection()
      status.value = nextStatus
      if (nextStatus.lastSaveError) {
        showFeedback(`创建失败：${nextStatus.lastSaveError}`, 'danger')
        return
      }
      selectCollection(nextStatus.activeCollectionId)
      showFeedback('集合已创建', 'success')
    } catch (error) {
      showFeedback(`创建失败：${formatError(error, '创建集合失败')}`, 'danger')
    }
  }

  async function removeCurrentCollection() {
    if (!draftCollection.value || collections.value.length <= 1) {
      showFeedback('至少保留一个集合', 'danger')
      return
    }
    try {
      const nextStatus = await deleteAPICollection(draftCollection.value.id)
      status.value = nextStatus
      if (nextStatus.lastSaveError) {
        showFeedback(`删除失败：${nextStatus.lastSaveError}`, 'danger')
        return
      }
      selectCollection(nextStatus.activeCollectionId)
      showFeedback('集合已删除', 'success')
    } catch (error) {
      showFeedback(`删除失败：${formatError(error, '删除集合失败')}`, 'danger')
    }
  }

  async function saveCollection(): Promise<boolean> {
    if (!draftCollection.value) return false
    const id = draftCollection.value.id
    const previousOpenIds = [...openRequestIds.value]
    const previousRequestId = selectedRequestId.value
    const previousEnvironmentId = selectedEnvironmentId.value
    isSaving.value = true
    try {
      const nextStatus = await upsertAPICollection(clone(draftCollection.value))
      status.value = nextStatus
      if (nextStatus.lastSaveError) {
        const message = `保存失败：${nextStatus.lastSaveError}`
        showSaveFeedback(message, 'danger')
        showFeedback(message, 'danger')
        return false
      }
      restoreDraftAfterSave(id, previousRequestId, previousOpenIds, previousEnvironmentId)
      isDirty.value = false
      showSaveFeedback('保存成功', 'success')
      showFeedback('保存成功', 'success')
      return true
    } catch (error) {
      const message = `保存失败：${formatError(error, '保存集合失败')}`
      showSaveFeedback(message, 'danger')
      showFeedback(message, 'danger')
      return false
    } finally {
      isSaving.value = false
    }
  }

  function restoreDraftAfterSave(collectionId: string, requestId: string, openIds: string[], environmentId: string) {
    const saved = status.value?.collections.find((collection) => collection.id === collectionId)
    if (!saved) {
      selectCollection(collectionId)
      return
    }
    selectedCollectionId.value = saved.id
    draftCollection.value = clone(saved)
    const requestIds = new Set(draftCollection.value.requests.map((request) => request.id))
    openRequestIds.value = openIds.filter((id) => requestIds.has(id))
    if (!openRequestIds.value.length && requestId && requestIds.has(requestId)) {
      openRequestIds.value = [requestId]
    }
    selectedRequestId.value = requestId && requestIds.has(requestId) ? requestId : openRequestIds.value[0] ?? draftCollection.value.activeRequestId ?? ''
    if (selectedRequestId.value) openRequestTab(selectedRequestId.value)
    draftCollection.value.activeRequestId = selectedRequestId.value
    selectedEnvironmentId.value = draftCollection.value.environments.some((environment) => environment.id === environmentId)
      ? environmentId
      : draftCollection.value.activeEnvironmentId || draftCollection.value.environments[0]?.id || ''
    draftCollection.value.activeEnvironmentId = selectedEnvironmentId.value
    lastResult.value = selectedRequestId.value ? responseByRequestId.value[selectedRequestId.value] ?? null : null
    gitStatus.value = null
    if (draftCollection.value.git?.path) void refreshGitStatus()
  }

  async function configureGit(path: string, remote: string) {
    if (!draftCollection.value) return
    isGitSyncing.value = true
    const collectionId = draftCollection.value.id
    const previousOpenIds = [...openRequestIds.value]
    const previousRequestId = selectedRequestId.value
    const previousEnvironmentId = selectedEnvironmentId.value
    try {
      const result = await configureAPIGit(collectionId, path, remote)
      gitStatus.value = result
      status.value = await getAPITestingStatus()
      restoreDraftAfterSave(collectionId, previousRequestId, previousOpenIds, previousEnvironmentId)
      showFeedback(result.ok ? result.message : result.error || result.message, result.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, '配置 Git 同步失败'), 'danger')
    } finally {
      isGitSyncing.value = false
    }
  }

  async function refreshGitStatus() {
    if (!draftCollection.value?.git?.path) {
      gitStatus.value = null
      return
    }
    isGitSyncing.value = true
    try {
      gitStatus.value = await getAPIGitStatus(draftCollection.value.id)
    } catch (error) {
      showFeedback(formatError(error, '读取 Git 状态失败'), 'danger')
    } finally {
      isGitSyncing.value = false
    }
  }

  async function pullGit() {
    if (!draftCollection.value?.git?.path) return
    isGitSyncing.value = true
    const collectionId = draftCollection.value.id
    const previousOpenIds = [...openRequestIds.value]
    const previousRequestId = selectedRequestId.value
    const previousEnvironmentId = selectedEnvironmentId.value
    try {
      const result = await pullAPIGit(collectionId)
      gitStatus.value = result
      status.value = await getAPITestingStatus()
      restoreDraftAfterSave(collectionId, previousRequestId, previousOpenIds, previousEnvironmentId)
      showFeedback(result.ok ? result.message : result.error || result.message, result.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, 'Git 拉取失败'), 'danger')
    } finally {
      isGitSyncing.value = false
    }
  }

  async function commitPushGit(message: string) {
    if (!draftCollection.value?.git?.path) return
    isGitSyncing.value = true
    const collectionId = draftCollection.value.id
    try {
      const saved = await saveCollection()
      if (!saved) return
      const result = await commitPushAPIGit(collectionId, message)
      gitStatus.value = result
      showFeedback(result.ok ? result.message : result.error || result.message, result.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, 'Git 提交推送失败'), 'danger')
    } finally {
      isGitSyncing.value = false
    }
  }

  function updateCollectionName(name: string) {
    if (!draftCollection.value) return
    draftCollection.value.name = name
    touchDraft()
  }

  function createRequest(folder = '', fields: Partial<Omit<APIRequest, 'id' | 'updatedAt'>> = {}) {
    if (!draftCollection.value) return
    const request = newAPIRequest()
    request.folder = folder
    Object.assign(request, fields, { updatedAt: now() })
    draftCollection.value.requests.push(request)
    selectedRequestId.value = request.id
    openRequestTab(request.id)
    draftCollection.value.activeRequestId = request.id
    lastResult.value = null
    touchDraft()
  }

  function duplicateRequest(requestId = selectedRequestId.value) {
    if (!draftCollection.value) return
    const source = draftCollection.value.requests.find((request) => request.id === requestId)
    if (!source) return
    const copy = clone(source)
    copy.id = newAPIRequest().id
    copy.name = `${copy.name} 副本`
    copy.updatedAt = now()
    draftCollection.value.requests.push(copy)
    selectedRequestId.value = copy.id
    openRequestTab(copy.id)
    draftCollection.value.activeRequestId = copy.id
    lastResult.value = null
    touchDraft()
  }

  function removeRequest(requestId = selectedRequestId.value) {
    if (!draftCollection.value) return
    if (!draftCollection.value.requests.some((request) => request.id === requestId)) return
    if (draftCollection.value.requests.length <= 1) {
      showFeedback('至少保留一个请求')
      return
    }
    draftCollection.value.requests = draftCollection.value.requests.filter((request) => request.id !== requestId)
    const nextOpen = openRequestIds.value.filter((id) => id !== requestId && draftCollection.value?.requests.some((request) => request.id === id))
    openRequestIds.value = nextOpen
    selectedRequestId.value = nextOpen[0] ?? draftCollection.value.requests[0]?.id ?? ''
    if (selectedRequestId.value) openRequestTab(selectedRequestId.value)
    draftCollection.value.activeRequestId = selectedRequestId.value
    clearResponseForRequest(requestId)
    lastResult.value = selectedRequestId.value ? responseByRequestId.value[selectedRequestId.value] ?? null : null
    touchDraft()
  }

  function removeSelectedRequest() {
    removeRequest()
  }

  function renameRequest(requestId: string, name: string) {
    if (!draftCollection.value) return
    const request = draftCollection.value.requests.find((item) => item.id === requestId)
    const next = name.trim()
    if (!request || !next) return
    request.name = next
    request.updatedAt = now()
    touchDraft()
  }

  function moveRequestToFolder(requestId: string, folder: string) {
    if (!draftCollection.value) return
    const request = draftCollection.value.requests.find((item) => item.id === requestId)
    if (!request) return
    request.folder = folder.trim()
    request.updatedAt = now()
    touchDraft()
  }

  function renameFolder(currentName: string, nextName: string) {
    if (!draftCollection.value) return
    const current = currentName.trim()
    const next = nextName.trim()
    if (!current || !next || current === next) return
    for (const request of draftCollection.value.requests) {
      if ((request.folder || '未分组') === current) {
        request.folder = next === '未分组' ? '' : next
        request.updatedAt = now()
      }
    }
    touchDraft()
  }

  function updateRequest(fields: Partial<Pick<APIRequest, 'name' | 'folder' | 'method' | 'url' | 'bodyType' | 'body' | 'graphqlVariables' | 'notes'>>) {
    if (!selectedRequest.value) return
    Object.assign(selectedRequest.value, fields, { updatedAt: now() })
    clearResponseForRequest(selectedRequest.value.id)
    lastResult.value = null
    touchDraft()
  }

  function updateRequestUrlLive(rawUrl: string) {
    if (!selectedRequest.value) return
    selectedRequest.value.url = rawUrl
    selectedRequest.value.updatedAt = now()
    // Auto-sync query params & :path/{path} params directly from URL (Bruno bidirectional sync).
    const parsed = extractParamsFromUrl(rawUrl, selectedRequest.value.params)
    const disabledQueries = selectedRequest.value.params.filter((p) => p.type !== 'path' && !p.enabled)
    const hasQueryInUrl = rawUrl.includes('?')
    const nextParams: APIParam[] = []
    for (const p of parsed.params) {
      if (p.type === 'path') nextParams.push(p)
    }
    if (hasQueryInUrl) {
      for (const p of parsed.params) {
        if (p.type !== 'path') nextParams.push(p)
      }
      for (const d of disabledQueries) nextParams.push(d)
    } else {
      for (const d of disabledQueries) nextParams.push(d)
    }
    selectedRequest.value.params = nextParams
    clearResponseForRequest(selectedRequest.value.id)
    lastResult.value = null
    touchDraft()
  }

  function addCollectionHeader(initial?: Partial<APIHeader>) {
    if (!draftCollection.value) return
    if (!draftCollection.value.headers) draftCollection.value.headers = []
    draftCollection.value.headers.push({ ...newAPIHeader(), ...(initial ?? {}) })
    touchDraft()
  }

  function updateCollectionHeader(index: number, fields: Partial<APIHeader>) {
    const header = draftCollection.value?.headers?.[index]
    if (!header) return
    Object.assign(header, fields)
    touchDraft()
  }

  function removeCollectionHeader(index: number) {
    draftCollection.value?.headers?.splice(index, 1)
    touchDraft()
  }

  function updateRequestAuth(fields: Partial<APIAuthConfig>) {
    if (!selectedRequest.value) return
    selectedRequest.value.auth = { ...defaultAPIAuth('none'), ...(selectedRequest.value.auth ?? {}), ...fields }
    selectedRequest.value.updatedAt = now()
    touchDraft()
  }

  function updateCollectionAuth(fields: Partial<APIAuthConfig>) {
    if (!draftCollection.value) return
    draftCollection.value.auth = { ...defaultAPIAuth('none'), ...(draftCollection.value.auth ?? {}), ...fields }
    touchDraft()
  }

  function updateRequestSettings(fields: Partial<APIRequestSettings>) {
    if (!selectedRequest.value) return
    selectedRequest.value.settings = { ...defaultAPIRequestSettings(), ...(selectedRequest.value.settings ?? {}), ...fields }
    selectedRequest.value.updatedAt = now()
    touchDraft()
  }

  function addFormField(type: 'text' | 'file' = 'text', initial?: Partial<APIFormField>) {
    if (!selectedRequest.value) return
    if (!selectedRequest.value.formFields) selectedRequest.value.formFields = []
    selectedRequest.value.formFields.push({ ...newAPIFormField(type), ...(initial ?? {}) })
    touchDraft()
  }

  function updateFormField(index: number, fields: Partial<APIFormField>) {
    const field = selectedRequest.value?.formFields?.[index]
    if (!field) return
    Object.assign(field, fields)
    touchDraft()
  }

  function removeFormField(index: number) {
    selectedRequest.value?.formFields?.splice(index, 1)
    touchDraft()
  }

  async function pickFormFieldFile(index: number) {
    const field = selectedRequest.value?.formFields?.[index]
    if (!field) return
    try {
      const selected = await Dialogs.OpenFile({ Title: '选择上传文件', ButtonText: '选择' })
      const path = Array.isArray(selected) ? selected[0] : selected
      if (!path) return
      field.type = 'file'
      field.value = path
      touchDraft()
    } catch (error) {
      showFeedback(formatError(error, '选择文件失败'), 'danger')
    }
  }

  function addVarExtract(initial?: Partial<APIVarExtract>) {
    if (!selectedRequest.value) return
    if (!selectedRequest.value.vars) selectedRequest.value.vars = []
    selectedRequest.value.vars.push({ ...newAPIVarExtract(), ...(initial ?? {}) })
    touchDraft()
  }

  function updateVarExtract(index: number, fields: Partial<APIVarExtract>) {
    const item = selectedRequest.value?.vars?.[index]
    if (!item) return
    Object.assign(item, fields)
    touchDraft()
  }

  function removeVarExtract(index: number) {
    selectedRequest.value?.vars?.splice(index, 1)
    touchDraft()
  }

  function formatRequestJsonBody(target: 'body' | 'graphqlVariables' = 'body') {
    if (!selectedRequest.value) return
    const raw = (target === 'graphqlVariables' ? selectedRequest.value.graphqlVariables : selectedRequest.value.body) || ''
    if (!raw.trim()) return
    try {
      const formatted = JSON.stringify(JSON.parse(raw), null, 2)
      if (target === 'graphqlVariables') {
        selectedRequest.value.graphqlVariables = formatted
      } else {
        selectedRequest.value.body = formatted
      }
      touchDraft()
      showFeedback('JSON 已格式化', 'success')
    } catch {
      showFeedback('JSON 格式有误，无法格式化', 'danger')
    }
  }

  function syncParamsFromUrl() {
    if (!selectedRequest.value) return
    const parsed = extractParamsFromUrl(selectedRequest.value.url, selectedRequest.value.params)
    selectedRequest.value.url = parsed.url
    selectedRequest.value.params = parsed.params
    selectedRequest.value.updatedAt = now()
    touchDraft()
    showFeedback(`已解析 ${parsed.params.length} 个参数`, 'success')
  }

  function addHeader(initial?: Partial<APIHeader>) {
    selectedRequest.value?.headers.push({ ...newAPIHeader(), ...(initial ?? {}) })
    touchDraft()
  }

  function updateHeader(index: number, fields: Partial<APIHeader>) {
    const header = selectedRequest.value?.headers[index]
    if (!header) return
    Object.assign(header, fields)
    touchDraft()
  }

  function removeHeader(index: number) {
    selectedRequest.value?.headers.splice(index, 1)
    touchDraft()
  }

  function addParam(initial?: Partial<APIParam>) {
    if (!selectedRequest.value) return
    selectedRequest.value.params.push({ ...newAPIParam(), ...(initial ?? {}) })
    if (initial?.type !== 'path' && initial?.name?.trim()) {
      selectedRequest.value.url = syncUrlQueryWithParams(selectedRequest.value.url, selectedRequest.value.params)
    }
    touchDraft()
  }

  function updateParam(index: number, fields: Partial<APIParam>) {
    const param = selectedRequest.value?.params[index]
    if (!param || !selectedRequest.value) return
    Object.assign(param, fields)
    if (param.type !== 'path') {
      selectedRequest.value.url = syncUrlQueryWithParams(selectedRequest.value.url, selectedRequest.value.params)
    }
    touchDraft()
  }

  function removeParam(index: number) {
    if (!selectedRequest.value) return
    const removed = selectedRequest.value.params.splice(index, 1)[0]
    if (removed && removed.type !== 'path') {
      selectedRequest.value.url = syncUrlQueryWithParams(selectedRequest.value.url, selectedRequest.value.params)
    }
    touchDraft()
  }

  function addCollectionVariable(initial?: Partial<APIVariable>) {
    draftCollection.value?.variables.push({ ...newAPIVariable(), ...(initial ?? {}) })
    touchDraft()
  }

  function updateCollectionVariable(index: number, fields: Partial<APIVariable>) {
    const variable = draftCollection.value?.variables[index]
    if (!variable) return
    Object.assign(variable, fields)
    touchDraft()
  }

  function removeCollectionVariable(index: number) {
    draftCollection.value?.variables.splice(index, 1)
    touchDraft()
  }

  function createEnvironment() {
    if (!draftCollection.value) return
    const environment = newAPIEnvironment()
    draftCollection.value.environments.push(environment)
    selectedEnvironmentId.value = environment.id
    draftCollection.value.activeEnvironmentId = environment.id
    isEnvironmentPanelOpen.value = true
    touchDraft()
  }

  function duplicateEnvironment() {
    if (!draftCollection.value || !selectedEnvironment.value) return
    const copy = clone(selectedEnvironment.value)
    copy.id = newAPIEnvironment().id
    copy.name = `${copy.name} 副本`
    copy.updatedAt = now()
    copy.variables = copy.variables.map((variable) => ({ ...variable, id: newAPIVariable().id }))
    draftCollection.value.environments.push(copy)
    selectedEnvironmentId.value = copy.id
    draftCollection.value.activeEnvironmentId = copy.id
    isEnvironmentPanelOpen.value = true
    touchDraft()
  }

  function updateEnvironment(fields: Partial<Pick<APIEnvironment, 'name'>>) {
    if (!selectedEnvironment.value) return
    Object.assign(selectedEnvironment.value, fields, { updatedAt: now() })
    touchDraft()
  }

  function removeSelectedEnvironment() {
    if (!draftCollection.value || !selectedEnvironment.value) return
    if (draftCollection.value.environments.length <= 1) {
      showFeedback('至少保留一个环境', 'danger')
      return
    }
    disarmEnvDelete()
    draftCollection.value.environments = draftCollection.value.environments.filter((environment) => environment.id !== selectedEnvironmentId.value)
    selectedEnvironmentId.value = draftCollection.value.environments[0]?.id ?? ''
    draftCollection.value.activeEnvironmentId = selectedEnvironmentId.value
    touchDraft()
  }

  function confirmRemoveSelectedEnvironment() {
    if (!draftCollection.value || !selectedEnvironment.value) return
    if (draftCollection.value.environments.length <= 1) {
      showFeedback('至少保留一个环境', 'danger')
      return
    }
    if (envDeleteArmedId.value !== selectedEnvironment.value.id) {
      armEnvDelete(selectedEnvironment.value.id)
      showFeedback('再次点击确认删除环境', 'danger')
      return
    }
    removeSelectedEnvironment()
  }

  function armEnvDelete(id: string) {
    disarmEnvDelete()
    envDeleteArmedId.value = id
    envDeleteArmedTimer = window.setTimeout(() => {
      envDeleteArmedTimer = undefined
      if (envDeleteArmedId.value === id) envDeleteArmedId.value = ''
    }, ARMED_TIMEOUT_MS)
  }

  function disarmEnvDelete() {
    envDeleteArmedId.value = ''
    if (envDeleteArmedTimer !== undefined) {
      window.clearTimeout(envDeleteArmedTimer)
      envDeleteArmedTimer = undefined
    }
  }

  function addEnvironmentVariable() {
    selectedEnvironment.value?.variables.push(newAPIVariable())
    touchDraft()
  }

  function updateEnvironmentVariable(index: number, fields: Partial<APIVariable>) {
    const variable = selectedEnvironment.value?.variables[index]
    if (!variable) return
    Object.assign(variable, fields)
    touchDraft()
  }

  function removeEnvironmentVariable(index: number) {
    selectedEnvironment.value?.variables.splice(index, 1)
    touchDraft()
  }

  function openEnvironmentPanel() {
    isEnvironmentPanelOpen.value = true
  }

  function closeEnvironmentPanel() {
    disarmEnvDelete()
    isEnvironmentPanelOpen.value = false
  }

  function addAssertion(initial?: Partial<APIAssertion>) {
    selectedRequest.value?.assertions.push({ ...newAPIAssertion(), ...(initial ?? {}) })
    touchDraft()
  }

  function updateAssertion(index: number, fields: Partial<APIAssertion>) {
    const assertion = selectedRequest.value?.assertions[index]
    if (!assertion) return
    Object.assign(assertion, fields)
    touchDraft()
  }

  function removeAssertion(index: number) {
    selectedRequest.value?.assertions.splice(index, 1)
    touchDraft()
  }

  async function runSelectedRequest(timeoutOverride?: number) {
    if (!draftCollection.value || !selectedRequest.value) return
    const request = clone(selectedRequest.value)
    const requestId = request.id
    if (isRequestRunning(requestId)) return
    const runId = newRunId()
    const stream = shouldKeepConnectionOpen(request)
    const timeoutSeconds = stream ? 0 : Math.max(1, Math.round(timeoutOverride ?? requestTimeoutSeconds.value ?? 30))

    runningRequestIds.value = { ...runningRequestIds.value, [requestId]: true }
    stoppingRequestIds.value = { ...stoppingRequestIds.value, [requestId]: false }
    runIdByRequestId.value = { ...runIdByRequestId.value, [requestId]: runId }
    runStartedAtByRequestId.value = { ...runStartedAtByRequestId.value, [requestId]: Date.now() }

    clearResponseForRequest(requestId)
    if (selectedRequestId.value === requestId) {
      lastResult.value = null
    }
    startRunSnapshotPolling(runId, requestId)
    try {
      const result = await runAPIRequest({
        collectionId: draftCollection.value.id,
        environmentId: selectedEnvironmentId.value,
        request,
        timeoutSeconds,
        runId,
        stream,
        variables: { ...activeVariablesMap.value },
        collectionAuth: draftCollection.value.auth ? clone(draftCollection.value.auth) : undefined,
        collectionHeaders: draftCollection.value.headers ? clone(draftCollection.value.headers) : undefined,
      })
      setResponseForRequest(requestId, result)
      applyExtractedVariablesToDraft(result.extractedVariables)
      pushRunHistory(requestId, request.name, result)
      showFeedback(result.message || (result.ok ? '请求完成' : '请求失败'), result.ok ? 'success' : 'danger')
    } catch (error) {
      const message = formatError(error, '请求发送失败')
      setResponseForRequest(requestId, {
        ok: false,
        message,
        method: request.method,
        requestUrl: request.url,
        statusCode: 0,
        statusText: '',
        durationMs: Math.max(0, Date.now() - (runStartedAtByRequestId.value[requestId] ?? Date.now())),
        headers: [],
        body: '',
        bodySize: 0,
        bodyTruncated: false,
        contentType: '',
        assertionResults: [],
        passed: 0,
        failed: 0,
        error: message,
      })
      showFeedback(message, 'danger')
    } finally {
      stopRunSnapshotPolling(runId)
      const nextRunning = { ...runningRequestIds.value }
      delete nextRunning[requestId]
      runningRequestIds.value = nextRunning

      const nextStopping = { ...stoppingRequestIds.value }
      delete nextStopping[requestId]
      stoppingRequestIds.value = nextStopping

      const nextRunIds = { ...runIdByRequestId.value }
      if (nextRunIds[requestId] === runId) {
        delete nextRunIds[requestId]
      }
      runIdByRequestId.value = nextRunIds

      const nextStartedAt = { ...runStartedAtByRequestId.value }
      delete nextStartedAt[requestId]
      runStartedAtByRequestId.value = nextStartedAt
    }
  }

  async function stopSelectedRequest() {
    const requestId = selectedRequestId.value
    const runId = requestId ? runIdByRequestId.value[requestId] : ''
    if (!requestId || !runId || isRequestStopping(requestId)) return
    stoppingRequestIds.value = { ...stoppingRequestIds.value, [requestId]: true }
    try {
      const result = await stopAPIRequest(runId)
      showFeedback(result.message, result.ok ? 'success' : 'danger')
      if (!result.ok) {
        stoppingRequestIds.value = { ...stoppingRequestIds.value, [requestId]: false }
      }
    } catch (error) {
      stoppingRequestIds.value = { ...stoppingRequestIds.value, [requestId]: false }
      showFeedback(formatError(error, '停止请求失败'), 'danger')
    }
  }

  function startRunSnapshotPolling(runId: string, requestId: string) {
    stopRunSnapshotPolling(runId)
    const poll = async () => {
      if (runIdByRequestId.value[requestId] !== runId) return
      try {
        const snapshot = await getAPIRunSnapshot(runId)
        if (runIdByRequestId.value[requestId] !== runId) return
        if (snapshot.ok && snapshot.running && snapshot.result.requestUrl) {
          const prevMeta = lastSnapshotMetaByRunId.get(runId)
          if (
            !prevMeta ||
            prevMeta.bodySize !== snapshot.result.bodySize ||
            prevMeta.statusCode !== snapshot.result.statusCode ||
            prevMeta.running !== snapshot.running
          ) {
            lastSnapshotMetaByRunId.set(runId, {
              bodySize: snapshot.result.bodySize,
              statusCode: snapshot.result.statusCode,
              running: snapshot.running,
            })
            setResponseForRequest(requestId, snapshot.result)
          }
        }
      } catch {
        // Snapshot polling failures are non-fatal while main Run() is active.
      }
    }
    const delayTimer = window.setTimeout(() => {
      snapshotDelayTimers.delete(runId)
      if (runIdByRequestId.value[requestId] !== runId) return
      void poll()
      const timer = window.setInterval(() => {
        void poll()
      }, 300)
      snapshotTimers.set(runId, timer)
    }, 200)
    snapshotDelayTimers.set(runId, delayTimer)
  }

  function stopRunSnapshotPolling(runId?: string) {
    if (runId) {
      const delayTimer = snapshotDelayTimers.get(runId)
      if (delayTimer !== undefined) {
        window.clearTimeout(delayTimer)
        snapshotDelayTimers.delete(runId)
      }
      const timer = snapshotTimers.get(runId)
      if (timer !== undefined) {
        window.clearInterval(timer)
        snapshotTimers.delete(runId)
      }
      lastSnapshotMetaByRunId.delete(runId)
      return
    }
    for (const delayTimer of snapshotDelayTimers.values()) {
      window.clearTimeout(delayTimer)
    }
    snapshotDelayTimers.clear()
    for (const timer of snapshotTimers.values()) {
      window.clearInterval(timer)
    }
    snapshotTimers.clear()
    lastSnapshotMetaByRunId.clear()
  }

  function setResponseForRequest(requestId: string, result: APIRunResult) {
    responseByRequestId.value = { ...responseByRequestId.value, [requestId]: result }
    if (selectedRequestId.value === requestId) {
      lastResult.value = result
    }
  }

  function clearResponseForRequest(requestId: string) {
    if (!responseByRequestId.value[requestId]) return
    const next = { ...responseByRequestId.value }
    delete next[requestId]
    responseByRequestId.value = next
  }

  async function importRequests() {
    if (!draftCollection.value) return
    isImporting.value = true
    try {
      const selected = await Dialogs.OpenFile({
        Title: '导入请求',
        ButtonText: '导入',
        Filters: [
          { DisplayName: 'API 集合 / 请求', Pattern: '*.json;*.postman_collection.json;*.bru' },
          { DisplayName: '所有文件', Pattern: '*.*' },
        ],
      })
      const path = Array.isArray(selected) ? selected[0] : selected
      if (!path) {
        showFeedback('已取消导入')
        return
      }
      const result = await importAPIRequests(path, draftCollection.value.id)
      status.value = result.status
      selectCollection(result.status.activeCollectionId || draftCollection.value.id)
      showFeedback(result.ok ? result.message : result.error || result.message, result.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(error instanceof Error ? error.message : '导入失败', 'danger')
    } finally {
      isImporting.value = false
    }
  }

  async function copyTextWithFallback(text: string, successLabel: string, failLabel: string) {
    try {
      await Clipboard.SetText(text)
      showFeedback(successLabel, 'success')
    } catch {
      try {
        await navigator.clipboard?.writeText(text)
        showFeedback(successLabel, 'success')
      } catch (error) {
        showFeedback(formatError(error, failLabel), 'danger')
      }
    }
  }

  async function copyResponseBody() {
    const text = lastResult.value?.body ?? ''
    if (!text) {
      showFeedback('没有可复制的响应体', 'danger')
      return
    }
    await copyTextWithFallback(text, '响应体已复制', '复制响应体失败')
  }

  async function copyRequestAsCurl(requestId = selectedRequestId.value) {
    const req = draftCollection.value?.requests.find((item) => item.id === requestId)
    if (!req) return
    const cmd = generateCurlCommand(req, activeVariablesMap.value, draftCollection.value?.auth)
    await copyTextWithFallback(cmd, '已复制 cURL 命令', '复制 cURL 失败')
  }

  async function copyRequestAsFetch(requestId = selectedRequestId.value) {
    const req = draftCollection.value?.requests.find((item) => item.id === requestId)
    if (!req) return
    const code = generateFetchSnippet(req, activeVariablesMap.value, draftCollection.value?.auth)
    await copyTextWithFallback(code, '已复制 fetch 代码', '复制 fetch 失败')
  }

  async function exportCurrentCollection() {
    if (!draftCollection.value) return
    if (isDirty.value) {
      const saved = await saveCollection()
      if (!saved) return
    }
    try {
      const saveFile = (Dialogs as { SaveFile?: (opts: Record<string, unknown>) => Promise<string> }).SaveFile
      if (!saveFile) {
        showFeedback('当前环境不支持导出文件', 'danger')
        return
      }
      const safeName = (draftCollection.value.name || 'collection').replace(/[\\/:*?"<>|]/g, '_')
      const target = await saveFile({
        Title: '导出 API 集合',
        Filename: `${safeName}.json`,
        ButtonText: '导出',
        Filters: [{ DisplayName: 'JSON 文件', Pattern: '*.json' }],
      })
      if (!target) return
      const res = await exportAPICollection(draftCollection.value.id, target)
      showFeedback(res.ok ? res.message : res.error || res.message, res.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, '导出集合失败'), 'danger')
    }
  }

  async function saveResponseBodyToFile() {
    const base64 = lastResult.value?.bodyBase64 ?? ''
    const body = lastResult.value?.body ?? ''
    if (!base64 && !body) {
      showFeedback('没有可保存的响应体', 'danger')
      return
    }
    try {
      const saveFile = (Dialogs as { SaveFile?: (opts: Record<string, unknown>) => Promise<string> }).SaveFile
      if (!saveFile) {
        showFeedback('当前环境不支持保存文件', 'danger')
        return
      }
      const ct = (lastResult.value?.contentType || '').toLowerCase()
      const ext = ct.includes('audio/mpeg')
        ? 'mp3'
        : ct.includes('audio/wav')
          ? 'wav'
          : ct.includes('audio/ogg')
            ? 'ogg'
            : ct.includes('image/png')
              ? 'png'
              : ct.includes('image/jpeg')
                ? 'jpg'
                : ct.includes('image/webp')
                  ? 'webp'
                  : ct.includes('json')
                    ? 'json'
                    : ct.includes('xml')
                      ? 'xml'
                      : ct.includes('html')
                        ? 'html'
                        : 'txt'
      const target = await saveFile({
        Title: '保存响应内容',
        Filename: `response.${ext}`,
        ButtonText: '保存',
      })
      if (!target) return
      const res = base64 ? await saveAPIResponseBinary(target, base64) : await saveAPIResponseBody(target, body)
      showFeedback(res.ok ? res.message : res.error || res.message, res.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, '保存响应失败'), 'danger')
    }
  }

  function applyExtractedVariablesToDraft(extracted?: APIExtractedVariable[]) {
    if (!draftCollection.value || !extracted?.length) return
    const valid = extracted.filter((item) => item.ok && item.name.trim())
    if (!valid.length) return
    for (const item of valid) {
      const targetList =
        item.scope === 'collection' || !selectedEnvironment.value
          ? draftCollection.value.variables
          : selectedEnvironment.value.variables
      const existing = targetList.find((v) => v.name.trim() === item.name.trim())
      if (existing) {
        existing.value = item.value
        existing.enabled = true
      } else {
        targetList.push({ ...newAPIVariable(), name: item.name.trim(), value: item.value, enabled: true })
      }
    }
  }

  function pushRunHistory(requestId: string, requestName: string, result: APIRunResult) {
    const entry: APIRunHistoryItem = {
      id: newRunId(),
      requestId,
      requestName,
      timestamp: Date.now(),
      result,
    }
    runHistory.value = [entry, ...runHistory.value].slice(0, MAX_RUN_HISTORY)
  }

  function selectHistoryItem(item: APIRunHistoryItem) {
    if (draftCollection.value?.requests.some((r) => r.id === item.requestId)) {
      selectRequest(item.requestId)
    }
    lastResult.value = item.result
    responseTab.value = 'body'
  }

  function clearRunHistory() {
    runHistory.value = []
  }

  function openRunner(folder = '') {
    runnerFolder.value = folder
    collectionRunResult.value = null
    isRunnerOpen.value = true
  }

  function closeRunner() {
    isRunnerOpen.value = false
  }

  function openCodeModal() {
    if (!selectedRequest.value) return
    isCodeModalOpen.value = true
  }

  function closeCodeModal() {
    isCodeModalOpen.value = false
  }

  function setInlineVariable(name: string, value: string, scope: 'environment' | 'collection' = 'environment') {
    const trimmed = name.trim()
    if (!draftCollection.value || !trimmed) return
    const target =
      scope === 'collection' || !selectedEnvironment.value
        ? draftCollection.value.variables
        : selectedEnvironment.value.variables
    const existing = target.find((v) => v.name.trim() === trimmed)
    if (existing) {
      existing.value = value
      existing.enabled = true
    } else {
      target.push({ ...newAPIVariable(), name: trimmed, value, enabled: true })
    }
    touchDraft()
    showFeedback(`已更新变量 {{${trimmed}}}`, 'success')
  }

  function addAssertionFromJsonPath(path: string, expected: string) {
    if (!selectedRequest.value || !path) return
    selectedRequest.value.assertions.push({
      ...newAPIAssertion(),
      kind: 'json',
      target: path,
      operator: expected === '' ? 'exists' : 'equals',
      expected,
      enabled: true,
    })
    touchDraft()
    showFeedback(`已添加断言：${path}`, 'success')
  }

  function addVarExtractFromJsonPath(path: string) {
    if (!selectedRequest.value || !path) return
    if (!selectedRequest.value.vars) selectedRequest.value.vars = []
    const suggested = path.split('.').pop()?.replace(/\[\d+\]/g, '') || 'extractedVar'
    selectedRequest.value.vars.push({
      ...newAPIVarExtract(),
      name: suggested,
      source: 'json',
      target: path,
      scope: 'environment',
      enabled: true,
    })
    touchDraft()
    editorTab.value = 'variables'
    showFeedback(`已添加后置提取：${suggested} ← ${path}`, 'success')
  }

  function setHeadersFromBulk(text: string) {
    if (!selectedRequest.value) return
    const next: APIHeader[] = []
    for (const rawLine of text.replace(/\r\n/g, '\n').split('\n')) {
      const trimmed = rawLine.trim()
      if (!trimmed) continue
      const enabled = !trimmed.startsWith('//') && !trimmed.startsWith('#')
      const line = enabled ? trimmed : trimmed.replace(/^(\/\/|#)\s*/, '')
      const colon = line.indexOf(':')
      if (colon <= 0) continue
      next.push({ ...newAPIHeader(), name: line.slice(0, colon).trim(), value: line.slice(colon + 1).trim(), enabled })
    }
    selectedRequest.value.headers = next
    touchDraft()
  }

  function setParamsFromBulk(text: string) {
    if (!selectedRequest.value) return
    const pathParams = selectedRequest.value.params.filter((p) => p.type === 'path')
    const next: APIParam[] = [...pathParams]
    for (const rawLine of text.replace(/\r\n/g, '\n').split('\n')) {
      const trimmed = rawLine.trim()
      if (!trimmed) continue
      const enabled = !trimmed.startsWith('//') && !trimmed.startsWith('#')
      const line = enabled ? trimmed : trimmed.replace(/^(\/\/|#)\s*/, '')
      const sep = line.includes(':') ? ':' : '='
      const idx = line.indexOf(sep)
      if (idx <= 0) continue
      next.push({ ...newAPIParam(), type: 'query', name: line.slice(0, idx).trim(), value: line.slice(idx + 1).trim(), enabled })
    }
    selectedRequest.value.params = next
    touchDraft()
  }

  async function copyText(text: string, label = '已复制') {
    await copyTextWithFallback(text, label, '复制失败')
  }

  async function runCollectionOrFolder(folder = runnerFolder.value, stopOnFailure = false) {
    if (!draftCollection.value || isCollectionRunning.value) return
    if (isDirty.value) {
      const saved = await saveCollection()
      if (!saved) return
    }
    isCollectionRunning.value = true
    runnerFolder.value = folder
    try {
      const result = await runAPICollection({
        collectionId: draftCollection.value.id,
        environmentId: selectedEnvironmentId.value,
        folder,
        timeoutSeconds: Math.max(1, Math.round(requestTimeoutSeconds.value ?? 30)),
        stopOnFailure,
        variables: { ...activeVariablesMap.value },
        collectionAuth: draftCollection.value.auth ? clone(draftCollection.value.auth) : undefined,
      })
      collectionRunResult.value = result
      applyExtractedVariablesToDraft(result.extractedVariables)
      showFeedback(result.message, result.ok ? 'success' : 'danger')
    } catch (error) {
      showFeedback(formatError(error, '批量运行失败'), 'danger')
    } finally {
      isCollectionRunning.value = false
    }
  }

  function touchDraft() {
    if (draftCollection.value) {
      draftCollection.value.updatedAt = now()
    }
    isDirty.value = true
  }

  function showFeedback(message: string, tone: 'success' | 'danger' = 'success') {
    if (!message) return
    if (feedbackTimer !== undefined) {
      window.clearTimeout(feedbackTimer)
      feedbackTimer = undefined
    }
    feedback.value = message
    feedbackTone.value = tone
    const duration = tone === 'danger' ? 5000 : 2000
    feedbackTimer = window.setTimeout(() => {
      feedbackTimer = undefined
      if (feedback.value === message) feedback.value = ''
    }, duration)
  }

  function showSaveFeedback(message: string, tone: 'success' | 'danger' = 'success') {
    if (!message) return
    if (saveFeedbackTimer !== undefined) {
      window.clearTimeout(saveFeedbackTimer)
      saveFeedbackTimer = undefined
    }
    saveFeedback.value = message
    saveFeedbackTone.value = tone
    const duration = tone === 'danger' ? 5000 : 2200
    saveFeedbackTimer = window.setTimeout(() => {
      saveFeedbackTimer = undefined
      if (saveFeedback.value === message) saveFeedback.value = ''
    }, duration)
  }

  return {
    status,
    draftCollection,
    selectedCollectionId,
    selectedRequestId,
    selectedEnvironmentId,
    editorTab,
    responseTab,
    lastResult,
    openRequestIds,
    feedback,
    feedbackTone,
    saveFeedback,
    saveFeedbackTone,
    loadError,
    isLoading,
    isSaving,
    isRunning,
    isStopping,
    runningRequestIds,
    stoppingRequestIds,
    runIdByRequestId,
    runStartedAtByRequestId,
    currentRunId,
    currentRunStartedAt,
    requestTimeoutSeconds,
    isRequestRunning,
    isRequestStopping,
    isImporting,
    isGitSyncing,
    isDirty,
    isEnvironmentPanelOpen,
    envDeleteArmedId,
    gitStatus,
    searchQuery,
    runHistory,
    isRunnerOpen,
    isCodeModalOpen,
    runnerFolder,
    isCollectionRunning,
    collectionRunResult,
    collections,
    treeCollections,
    requestCount,
    selectedRequest,
    openRequests,
    selectedEnvironment,
    activeVariablesMap,
    resolvedUrlPreview,
    dirtyRequestIds,
    enabledAssertionCount,
    resultTone,
    load,
    selectCollection,
    selectRequest,
    closeRequestTab,
    closeOtherRequestTabs,
    closeAllRequestTabs,
    closeTabsToRight,
    selectEnvironment,
    createCollection,
    removeCurrentCollection,
    saveCollection,
    configureGit,
    refreshGitStatus,
    pullGit,
    commitPushGit,
    updateCollectionName,
    createRequest,
    duplicateRequest,
    removeRequest,
    removeSelectedRequest,
    renameRequest,
    moveRequestToFolder,
    renameFolder,
    updateRequest,
    updateRequestUrlLive,
    addCollectionHeader,
    updateCollectionHeader,
    removeCollectionHeader,
    updateRequestAuth,
    updateCollectionAuth,
    updateRequestSettings,
    addFormField,
    updateFormField,
    removeFormField,
    pickFormFieldFile,
    addVarExtract,
    updateVarExtract,
    removeVarExtract,
    formatRequestJsonBody,
    syncParamsFromUrl,
    addHeader,
    updateHeader,
    removeHeader,
    addParam,
    updateParam,
    removeParam,
    addCollectionVariable,
    updateCollectionVariable,
    removeCollectionVariable,
    createEnvironment,
    duplicateEnvironment,
    updateEnvironment,
    removeSelectedEnvironment,
    confirmRemoveSelectedEnvironment,
    addEnvironmentVariable,
    updateEnvironmentVariable,
    removeEnvironmentVariable,
    openEnvironmentPanel,
    closeEnvironmentPanel,
    addAssertion,
    updateAssertion,
    removeAssertion,
    runSelectedRequest,
    stopSelectedRequest,
    importRequests,
    copyResponseBody,
    copyRequestAsCurl,
    copyRequestAsFetch,
    exportCurrentCollection,
    saveResponseBodyToFile,
    openRunner,
    closeRunner,
    openCodeModal,
    closeCodeModal,
    setInlineVariable,
    addAssertionFromJsonPath,
    addVarExtractFromJsonPath,
    setHeadersFromBulk,
    setParamsFromBulk,
    copyText,
    runCollectionOrFolder,
    selectHistoryItem,
    clearRunHistory,
  }
})

function formatError(error: unknown, fallback: string) {
  if (error instanceof Error && error.message.trim()) return error.message.trim()
  if (typeof error === 'string' && error.trim()) return error.trim()
  return fallback
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function now() {
  return Math.floor(Date.now() / 1000)
}

function newRunId() {
  return `run-${Date.now()}-${Math.random().toString(16).slice(2)}`
}

function shouldKeepConnectionOpen(request: APIRequest) {
  const url = request.url.toLowerCase()
  if (/(^|[/?&#._-])(sse|stream)([/?&#._-]|$)|event-stream/i.test(url)) return true
  return request.headers.some((header) => {
    const name = header.name.trim().toLowerCase()
    const value = header.value.trim().toLowerCase()
    return header.enabled && name === 'accept' && value.includes('event-stream')
  })
}
