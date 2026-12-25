import type {
  APIAssertion,
  APIAssertionResult,
  APIAuthConfig,
  APICollection,
  APICollectionRunItem,
  APICollectionRunRequest,
  APICollectionRunResult,
  APIEnvironment,
  APIExportResult,
  APIExtractedVariable,
  APIFormField,
  APIHeader,
  APIGitStatus,
  APIImportResult,
  APIParam,
  APIRequest,
  APIRequestSettings,
  APIRunRequest,
  APIRunResult,
  APIRunSnapshot,
  APIRunStopResult,
  APITestingStatus,
  APIVarExtract,
  APIVariable,
} from '../types/fancun'
import { formatRpcError, isDesktopRuntime } from './runtimeEnv'

async function tryAPITestingBinding() {
  try {
    // @ts-expect-error Wails generates JavaScript bindings without TypeScript declarations.
    return await import('../../bindings/fancun/internal/apitesting/service.js')
  } catch {
    return null
  }
}

const fallbackCollectionId = 'col-fallback'
const fallbackEnvironmentId = 'env-fallback'
const fallbackRequestId = 'req-fallback'
const fallbackRunControllers = new Map<string, AbortController>()
const fallbackRunSnapshots = new Map<string, APIRunSnapshot>()

let fallbackStatus: APITestingStatus = normalizeStatus({
  path: 'browser-memory',
  databasePath: '',
  activeCollectionId: fallbackCollectionId,
  collectionCount: 1,
  requestCount: 1,
  collections: [
    {
      id: fallbackCollectionId,
      name: '默认集合',
      variables: [{ id: id('var'), name: 'baseUrl', value: 'https://httpbin.org', enabled: true }],
      environments: [
        {
          id: fallbackEnvironmentId,
          name: '默认环境',
          variables: [
            { id: id('var'), name: 'traceId', value: 'fancun-{{$timestamp}}', enabled: false },
            { id: id('var'), name: 'apiKey', value: '', enabled: false, secret: true },
          ],
        },
      ],
      requests: [
        {
          id: fallbackRequestId,
          name: 'GET 示例',
          folder: '示例',
          method: 'GET',
          url: '{{baseUrl}}/get',
          bodyType: 'none',
          body: '',
          params: [{ id: id('param'), name: 'show_env', value: '1', type: 'query', enabled: true }],
          headers: [{ id: id('hdr'), name: 'Accept', value: 'application/json', enabled: true }],
          assertions: [
            { id: id('ast'), kind: 'status', target: '', operator: 'equals', expected: '200', enabled: true },
            { id: id('ast'), kind: 'json', target: 'url', operator: 'contains', expected: '/get', enabled: true },
          ],
          updatedAt: Math.floor(Date.now() / 1000),
        },
      ],
      activeEnvironmentId: fallbackEnvironmentId,
      activeRequestId: fallbackRequestId,
      updatedAt: Math.floor(Date.now() / 1000),
    },
  ],
})

export async function getAPITestingStatus(): Promise<APITestingStatus> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      const status = normalizeStatus(await binding.Status())
      if (status.collections.length || isDesktopRuntime()) {
        return status
      }
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '读取 API 测试状态失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return clone(fallbackStatus)
}

export async function upsertAPICollection(collection: APICollection): Promise<APITestingStatus> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      return normalizeStatus(await binding.UpsertCollection(collection))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '保存 API 集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  const next = normalizeCollection(collection)
  const index = fallbackStatus.collections.findIndex((item) => item.id === next.id)
  if (index >= 0) {
    fallbackStatus.collections[index] = next
  } else {
    fallbackStatus.collections.push(next)
  }
  fallbackStatus.activeCollectionId ||= next.id
  refreshFallbackCounts()
  return clone(fallbackStatus)
}

export async function createAPICollection(): Promise<APITestingStatus> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      return normalizeStatus(await binding.NewCollection())
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '创建 API 集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  const collection = normalizeCollection({
    id: id('col'),
    name: '新 API 集合',
    variables: [{ id: id('var'), name: 'baseUrl', value: 'https://example.com', enabled: true }],
    environments: [{ id: id('env'), name: '默认环境', variables: [] }],
    requests: [newAPIRequest()],
    activeEnvironmentId: '',
    activeRequestId: '',
    updatedAt: Math.floor(Date.now() / 1000),
  })
  fallbackStatus.collections.push(collection)
  fallbackStatus.activeCollectionId = collection.id
  refreshFallbackCounts()
  return clone(fallbackStatus)
}

export async function deleteAPICollection(collectionId: string): Promise<APITestingStatus> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      return normalizeStatus(await binding.RemoveCollection(collectionId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '删除 API 集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  fallbackStatus.collections = fallbackStatus.collections.filter((collection) => collection.id !== collectionId)
  if (!fallbackStatus.collections.length) {
    fallbackStatus.collections = [fallbackDefaultCollection()]
  }
  if (!fallbackStatus.collections.some((collection) => collection.id === fallbackStatus.activeCollectionId)) {
    fallbackStatus.activeCollectionId = fallbackStatus.collections[0]?.id ?? ''
  }
  refreshFallbackCounts()
  return clone(fallbackStatus)
}

export async function setActiveAPICollection(collectionId: string): Promise<APITestingStatus> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      return normalizeStatus(await binding.SetActiveCollection(collectionId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '切换 API 集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  if (fallbackStatus.collections.some((collection) => collection.id === collectionId)) {
    fallbackStatus.activeCollectionId = collectionId
  }
  return clone(fallbackStatus)
}

export async function runAPIRequest(request: APIRunRequest): Promise<APIRunResult> {
  const binding = await tryAPITestingBinding()
  if (binding) {
    try {
      return normalizeRunResult(await binding.Run(request))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '发送 API 请求失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return fallbackRun(request)
}

export async function stopAPIRequest(runId: string): Promise<APIRunStopResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.StopRun) {
    try {
      return normalizeRunStopResult(await binding.StopRun(runId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '停止 API 请求失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  const controller = fallbackRunControllers.get(runId)
  if (!controller) {
    return { ok: false, message: '请求已结束' }
  }
  controller.abort()
  fallbackRunControllers.delete(runId)
  return { ok: true, message: '正在停止请求' }
}

export async function getAPIRunSnapshot(runId: string): Promise<APIRunSnapshot> {
  const binding = await tryAPITestingBinding()
  if (binding?.RunSnapshot) {
    try {
      return normalizeRunSnapshot(await binding.RunSnapshot(runId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '获取请求快照失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return fallbackRunSnapshots.get(runId) ?? normalizeRunSnapshot({ ok: false, running: false, message: '请求已结束' })
}

export async function importAPIRequests(path: string, collectionId: string): Promise<APIImportResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.ImportRequests) {
    try {
      return normalizeImportResult(await binding.ImportRequests(path, collectionId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '导入 API 请求失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return {
    ok: false,
    message: '当前环境不支持文件导入',
    importedCount: 0,
    status: clone(fallbackStatus),
  }
}

export async function runAPICollection(request: APICollectionRunRequest): Promise<APICollectionRunResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.RunCollection) {
    try {
      return normalizeCollectionRunResult(await binding.RunCollection(request))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '批量运行集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return fallbackRunCollection(request)
}

export async function exportAPICollection(collectionId: string, path: string): Promise<APIExportResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.ExportCollection) {
    try {
      return normalizeExportResult(await binding.ExportCollection(collectionId, path))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '导出 API 集合失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持文件导出' }
}

export async function saveAPIResponseBody(path: string, content: string): Promise<APIExportResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.SaveResponseBody) {
    try {
      return normalizeExportResult(await binding.SaveResponseBody(path, content))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '保存响应文件失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持保存文件' }
}

export async function saveAPIResponseBinary(path: string, contentBase64: string): Promise<APIExportResult> {
  const binding = await tryAPITestingBinding()
  if (binding?.SaveResponseBinary) {
    try {
      return normalizeExportResult(await binding.SaveResponseBinary(path, contentBase64))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '保存媒体文件失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持保存文件' }
}

export async function configureAPIGit(collectionId: string, path: string, remote: string): Promise<APIGitStatus> {
  const binding = await tryAPITestingBinding()
  if (binding?.ConfigureGit) {
    try {
      return normalizeGitStatus(await binding.ConfigureGit(collectionId, path, remote))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '配置 Git 同步失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持 Git 同步', dirty: false }
}

export async function getAPIGitStatus(collectionId: string): Promise<APIGitStatus> {
  const binding = await tryAPITestingBinding()
  if (binding?.GitStatus) {
    try {
      return normalizeGitStatus(await binding.GitStatus(collectionId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '读取 Git 状态失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持 Git 同步', dirty: false }
}

export async function pullAPIGit(collectionId: string): Promise<APIGitStatus> {
  const binding = await tryAPITestingBinding()
  if (binding?.GitPull) {
    try {
      return normalizeGitStatus(await binding.GitPull(collectionId))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '拉取 Git 更新失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持 Git 同步', dirty: false }
}

export async function commitPushAPIGit(collectionId: string, message: string): Promise<APIGitStatus> {
  const binding = await tryAPITestingBinding()
  if (binding?.GitCommitPush) {
    try {
      return normalizeGitStatus(await binding.GitCommitPush(collectionId, message))
    } catch (error) {
      if (isDesktopRuntime()) {
        throw new Error(formatRpcError(error, '提交推送 Git 失败'))
      }
    }
  }
  if (isDesktopRuntime()) {
    throw new Error('API 测试服务绑定不可用')
  }
  return { ok: false, message: '当前环境不支持 Git 同步', dirty: false }
}

export function newAPIRequest(): APIRequest {
  return {
    id: id('req'),
    name: '新请求',
    folder: '',
    method: 'GET',
    url: '{{baseUrl}}/resource',
    bodyType: 'none',
    body: '',
    params: [],
    headers: [{ id: id('hdr'), name: 'Accept', value: 'application/json', enabled: true }],
    assertions: [{ id: id('ast'), kind: 'status', target: '', operator: 'equals', expected: '200', enabled: true }],
    updatedAt: Math.floor(Date.now() / 1000),
  }
}

export function parseCurlRequest(source: string): Partial<Pick<APIRequest, 'name' | 'method' | 'url' | 'bodyType' | 'body' | 'params' | 'headers'>> {
  const tokens = tokenizeCurl(source)
  if (!tokens.length) throw new Error('请输入 cURL')
  let index = tokens[0]?.toLowerCase() === 'curl' ? 1 : 0
  let method = ''
  let rawUrl = ''
  let useDataAsQuery = false
  const headers: APIHeader[] = []
  const bodyParts: string[] = []
  const queryParts: string[] = []

  const nextValue = (token: string) => {
    const equalIndex = token.indexOf('=')
    if (equalIndex > 0) return token.slice(equalIndex + 1)
    index += 1
    return tokens[index] ?? ''
  }

  for (; index < tokens.length; index += 1) {
    const token = tokens[index]
    if (!token || token === '--') continue
    if (token === '-X' || token === '--request' || token.startsWith('--request=')) {
      method = nextValue(token).toUpperCase()
      continue
    }
    if (token.startsWith('-X') && token.length > 2) {
      method = token.slice(2).toUpperCase()
      continue
    }
    if (token === '--url' || token.startsWith('--url=')) {
      rawUrl = nextValue(token)
      continue
    }
    if (token === '-H' || token === '--header' || token.startsWith('--header=')) {
      const header = parseCurlHeader(nextValue(token))
      if (header) headers.push(header)
      continue
    }
    if (token.startsWith('-H') && token.length > 2) {
      const header = parseCurlHeader(token.slice(2))
      if (header) headers.push(header)
      continue
    }
    if (token === '-A' || token === '--user-agent' || token.startsWith('--user-agent=')) {
      const value = nextValue(token)
      if (value) headers.push({ id: id('hdr'), name: 'User-Agent', value, enabled: true })
      continue
    }
    if (token === '-e' || token === '--referer' || token.startsWith('--referer=')) {
      const value = nextValue(token)
      if (value) headers.push({ id: id('hdr'), name: 'Referer', value, enabled: true })
      continue
    }
    if (token === '-b' || token === '--cookie' || token.startsWith('--cookie=')) {
      const value = nextValue(token)
      if (value.includes('=')) headers.push({ id: id('hdr'), name: 'Cookie', value, enabled: true })
      continue
    }
    if (token === '-u' || token === '--user' || token.startsWith('--user=')) {
      const value = nextValue(token)
      if (value) headers.push({ id: id('hdr'), name: 'Authorization', value: `Basic ${btoa(value)}`, enabled: true })
      continue
    }
    if (curlOptionHasValue(token)) {
      nextValue(token)
      continue
    }
    if (token === '-G' || token === '--get') {
      useDataAsQuery = true
      continue
    }
    if (
      token === '-d' ||
      token === '--data' ||
      token === '--data-raw' ||
      token === '--data-binary' ||
      token === '--data-ascii' ||
      token === '--data-urlencode' ||
      token.startsWith('--data=') ||
      token.startsWith('--data-raw=') ||
      token.startsWith('--data-binary=') ||
      token.startsWith('--data-ascii=') ||
      token.startsWith('--data-urlencode=')
    ) {
      const value = nextValue(token)
      if (useDataAsQuery) {
        queryParts.push(value)
      } else {
        bodyParts.push(value)
      }
      continue
    }
    if (token.startsWith('-d') && token.length > 2) {
      const value = token.slice(2)
      if (useDataAsQuery) {
        queryParts.push(value)
      } else {
        bodyParts.push(value)
      }
      continue
    }
    if (token === '-F' || token === '--form' || token === '--form-string' || token.startsWith('--form=') || token.startsWith('--form-string=')) {
      bodyParts.push(nextValue(token))
      continue
    }
    if (token === '-I' || token === '--head') {
      method = 'HEAD'
      continue
    }
    if (!token.startsWith('-') && !rawUrl) {
      rawUrl = token
    }
  }

  rawUrl = rawUrl.trim()
  if (!rawUrl) throw new Error('未找到请求 URL')
  if (!method) method = bodyParts.length ? 'POST' : 'GET'

  const splitUrl = splitCurlUrl(rawUrl)
  const dataQueryParts = useDataAsQuery ? [...queryParts, ...bodyParts] : queryParts
  const params = [...splitUrl.params, ...dataQueryParts.flatMap(parseCurlParams)].filter((param) => param.name)
  const body = useDataAsQuery ? '' : bodyParts.join('&')
  const bodyType = body ? inferCurlBodyType(headers, body) : 'none'
  return {
    name: requestNameFromUrl(method, splitUrl.url),
    method,
    url: splitUrl.url,
    headers,
    params,
    bodyType,
    body,
  }
}

export function newAPIHeader(): APIHeader {
  return { id: id('hdr'), name: '', value: '', enabled: true }
}

export function newAPIParam(): APIParam {
  return { id: id('param'), name: '', value: '', type: 'query', enabled: true }
}

export function newAPIVariable(): APIVariable {
  return { id: id('var'), name: '', value: '', enabled: true }
}

export function newAPIEnvironment(): APIEnvironment {
  return { id: id('env'), name: '新环境', variables: [], updatedAt: Math.floor(Date.now() / 1000) }
}

export function newAPIAssertion(): APIAssertion {
  return { id: id('ast'), kind: 'status', target: '', operator: 'equals', expected: '200', enabled: true }
}

export function newAPIFormField(type: 'text' | 'file' = 'text'): APIFormField {
  return { id: id('fld'), name: '', value: '', type, enabled: true }
}

export function newAPIVarExtract(): APIVarExtract {
  return { id: id('ext'), name: '', source: 'json', target: '', scope: 'environment', enabled: true }
}

export function defaultAPIAuth(type: APIAuthConfig['type'] = 'inherit'): APIAuthConfig {
  return { type, token: '', username: '', password: '', key: '', value: '', in: 'header' }
}

export function defaultAPIRequestSettings(): APIRequestSettings {
  return { followRedirects: true, insecureSkipVerify: false }
}

export function extractParamsFromUrl(rawUrl: string, existing: APIParam[]): { url: string; params: APIParam[] } {
  const hashIdx = rawUrl.indexOf('#')
  const hash = hashIdx >= 0 ? rawUrl.slice(hashIdx) : ''
  const withoutHash = hashIdx >= 0 ? rawUrl.slice(0, hashIdx) : rawUrl
  const queryIdx = withoutHash.indexOf('?')
  const baseUrl = queryIdx >= 0 ? `${withoutHash.slice(0, queryIdx)}${hash}` : rawUrl
  const queryStr = queryIdx >= 0 ? withoutHash.slice(queryIdx + 1) : ''

  const next: APIParam[] = []
  const existingPathByName = new Map<string, APIParam>()
  for (const param of existing) {
    if (param.type === 'path' && param.name.trim()) {
      existingPathByName.set(param.name.trim(), param)
    }
  }

  // Detect :param and {param} placeholders in path (skip {{var}} templates).
  const strippedTemplates = baseUrl.replace(/\{\{[^}]+\}\}/g, '')
  const pathPart = strippedTemplates.replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]*/i, '')
  const seenPath = new Set<string>()
  const pathRegex = /:([A-Za-z_][A-Za-z0-9_-]*)|\{([A-Za-z_][A-Za-z0-9_-]*)\}/g
  for (const match of pathPart.matchAll(pathRegex)) {
    const name = (match[1] || match[2] || '').trim()
    if (!name || seenPath.has(name)) continue
    seenPath.add(name)
    const prev = existingPathByName.get(name)
    next.push(prev ? { ...prev } : { id: id('param'), name, value: '', type: 'path', enabled: true })
  }
  for (const param of existing) {
    if (param.type === 'path' && param.name.trim() && !seenPath.has(param.name.trim())) {
      next.push({ ...param })
    }
  }

  if (queryStr) {
    for (const parsed of parseCurlParams(queryStr)) {
      if (parsed.name) next.push(parsed)
    }
  } else {
    for (const param of existing) {
      if (param.type !== 'path') next.push({ ...param })
    }
  }

  return { url: baseUrl, params: next }
}

export function previewResolvedUrl(rawUrl: string, params: APIParam[], variables: Record<string, string>): string {
  return resolveRequestUrl(rawUrl, params, variables)
}

function resolveEffectiveClientAuth(reqAuth?: APIAuthConfig, colAuth?: APIAuthConfig): APIAuthConfig | null {
  const type = (reqAuth?.type || 'none').toLowerCase()
  if (type === 'none') return null
  if (type === 'inherit') {
    const cType = (colAuth?.type || 'none').toLowerCase()
    if (cType === 'none' || cType === 'inherit') return null
    return colAuth ?? null
  }
  return reqAuth ?? null
}

function shellQuoteSingle(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`
}

export function generateCurlCommand(request: APIRequest, variables: Record<string, string> = {}, collectionAuth?: APIAuthConfig): string {
  const method = (request.method || 'GET').toUpperCase()
  let resolvedUrl = resolveRequestUrl(request.url, request.params ?? [], variables)
  const headers = (request.headers ?? [])
    .filter((h) => h.enabled && h.name.trim())
    .map((h) => ({ name: applyVariables(h.name, variables), value: applyVariables(h.value, variables) }))

  const hasHeader = (name: string) => headers.some((h) => h.name.toLowerCase() === name.toLowerCase())
  const auth = resolveEffectiveClientAuth(request.auth, collectionAuth)
  if (auth) {
    if (auth.type === 'bearer' && auth.token && !hasHeader('Authorization')) {
      headers.push({ name: 'Authorization', value: `Bearer ${applyVariables(auth.token, variables)}` })
    } else if (auth.type === 'basic' && (auth.username || auth.password) && !hasHeader('Authorization')) {
      const creds = `${applyVariables(auth.username || '', variables)}:${applyVariables(auth.password || '', variables)}`
      headers.push({ name: 'Authorization', value: `Basic ${btoa(unescape(encodeURIComponent(creds)))}` })
    } else if (auth.type === 'apikey' && auth.key?.trim()) {
      const k = applyVariables(auth.key.trim(), variables)
      const v = applyVariables(auth.value || '', variables)
      if (auth.in === 'query') {
        try {
          const parsed = new URL(resolvedUrl)
          parsed.searchParams.set(k, v)
          resolvedUrl = parsed.toString()
        } catch {
          resolvedUrl += `${resolvedUrl.includes('?') ? '&' : '?'}${encodeURIComponent(k)}=${encodeURIComponent(v)}`
        }
      } else if (!hasHeader(k)) {
        headers.push({ name: k, value: v })
      }
    }
  }

  const parts: string[] = ['curl']
  if (request.settings?.insecureSkipVerify) parts.push('-k')
  if (request.settings?.followRedirects !== false) parts.push('-L')
  if (method !== 'GET') parts.push('-X', method)
  parts.push(shellQuoteSingle(resolvedUrl))

  const bodyType = request.bodyType || 'none'
  if (method !== 'GET' && method !== 'HEAD') {
    if (bodyType === 'json' && !hasHeader('Content-Type')) headers.push({ name: 'Content-Type', value: 'application/json' })
    if (bodyType === 'xml' && !hasHeader('Content-Type')) headers.push({ name: 'Content-Type', value: 'application/xml' })
    if (bodyType === 'graphql' && !hasHeader('Content-Type')) headers.push({ name: 'Content-Type', value: 'application/json' })
  }

  for (const h of headers) {
    parts.push('-H', shellQuoteSingle(`${h.name}: ${h.value}`))
  }

  if (method !== 'GET' && method !== 'HEAD' && bodyType !== 'none') {
    if (bodyType === 'form' && request.formFields?.length) {
      for (const f of request.formFields) {
        if (!f.enabled || !f.name.trim()) continue
        parts.push('--data-urlencode', shellQuoteSingle(`${applyVariables(f.name, variables)}=${applyVariables(f.value, variables)}`))
      }
    } else if (bodyType === 'multipart' && request.formFields?.length) {
      for (const f of request.formFields) {
        if (!f.enabled || !f.name.trim()) continue
        const name = applyVariables(f.name, variables)
        const val = applyVariables(f.value, variables)
        parts.push('-F', shellQuoteSingle(f.type === 'file' ? `${name}=@${val}` : `${name}=${val}`))
      }
    } else if (bodyType === 'graphql') {
      const payload: Record<string, unknown> = { query: applyVariables(request.body || '', variables) }
      const rawVars = applyVariables(request.graphqlVariables || '', variables).trim()
      if (rawVars) {
        try {
          payload.variables = JSON.parse(rawVars)
        } catch {
          payload.variables = rawVars
        }
      }
      parts.push('--data-raw', shellQuoteSingle(JSON.stringify(payload)))
    } else if (request.body) {
      parts.push('--data-raw', shellQuoteSingle(applyVariables(request.body, variables)))
    }
  }
  return parts.join(' \\\n  ')
}

export function generateFetchSnippet(request: APIRequest, variables: Record<string, string> = {}, collectionAuth?: APIAuthConfig): string {
  const method = (request.method || 'GET').toUpperCase()
  const resolvedUrl = resolveRequestUrl(request.url, request.params ?? [], variables)
  const headerObj: Record<string, string> = {}
  for (const h of request.headers ?? []) {
    if (h.enabled && h.name.trim()) {
      headerObj[applyVariables(h.name, variables)] = applyVariables(h.value, variables)
    }
  }
  const auth = resolveEffectiveClientAuth(request.auth, collectionAuth)
  if (auth?.type === 'bearer' && auth.token && !headerObj.Authorization) {
    headerObj.Authorization = `Bearer ${applyVariables(auth.token, variables)}`
  } else if (auth?.type === 'apikey' && auth.key && auth.in !== 'query' && !headerObj[auth.key]) {
    headerObj[applyVariables(auth.key, variables)] = applyVariables(auth.value || '', variables)
  }
  const init: Record<string, unknown> = { method }
  if (Object.keys(headerObj).length) init.headers = headerObj
  if (method !== 'GET' && method !== 'HEAD' && request.bodyType !== 'none' && request.body) {
    init.body = applyVariables(request.body, variables)
  }
  return `const response = await fetch(${JSON.stringify(resolvedUrl)}, ${JSON.stringify(init, null, 2)});\nconst data = await response.text();\nconsole.log(response.status, data);`
}

function resolvedHeadersWithAuth(request: APIRequest, variables: Record<string, string>, collectionAuth?: APIAuthConfig): { url: string; headers: Record<string, string>; body: string } {
  const method = (request.method || 'GET').toUpperCase()
  let resolvedUrl = resolveRequestUrl(request.url, request.params ?? [], variables)
  const headers: Record<string, string> = {}
  for (const h of request.headers ?? []) {
    if (h.enabled && h.name.trim()) {
      headers[applyVariables(h.name, variables)] = applyVariables(h.value, variables)
    }
  }
  const hasHeader = (name: string) => Object.keys(headers).some((k) => k.toLowerCase() === name.toLowerCase())
  const auth = resolveEffectiveClientAuth(request.auth, collectionAuth)
  if (auth?.type === 'bearer' && auth.token && !hasHeader('Authorization')) {
    headers.Authorization = `Bearer ${applyVariables(auth.token, variables)}`
  } else if (auth?.type === 'basic' && (auth.username || auth.password) && !hasHeader('Authorization')) {
    const creds = `${applyVariables(auth.username || '', variables)}:${applyVariables(auth.password || '', variables)}`
    headers.Authorization = `Basic ${btoa(unescape(encodeURIComponent(creds)))}`
  } else if (auth?.type === 'apikey' && auth.key?.trim()) {
    const k = applyVariables(auth.key.trim(), variables)
    const v = applyVariables(auth.value || '', variables)
    if (auth.in === 'query') {
      try {
        const parsed = new URL(resolvedUrl)
        parsed.searchParams.set(k, v)
        resolvedUrl = parsed.toString()
      } catch {
        resolvedUrl += `${resolvedUrl.includes('?') ? '&' : '?'}${encodeURIComponent(k)}=${encodeURIComponent(v)}`
      }
    } else if (!hasHeader(k)) {
      headers[k] = v
    }
  }
  let body = ''
  if (method !== 'GET' && method !== 'HEAD' && request.bodyType !== 'none') {
    if (request.bodyType === 'json' && !hasHeader('Content-Type')) headers['Content-Type'] = 'application/json'
    if (request.bodyType === 'xml' && !hasHeader('Content-Type')) headers['Content-Type'] = 'application/xml'
    if (request.bodyType === 'graphql') {
      if (!hasHeader('Content-Type')) headers['Content-Type'] = 'application/json'
      const payload: Record<string, unknown> = { query: applyVariables(request.body || '', variables) }
      const rawVars = applyVariables(request.graphqlVariables || '', variables).trim()
      if (rawVars) {
        try {
          payload.variables = JSON.parse(rawVars)
        } catch {
          payload.variables = rawVars
        }
      }
      body = JSON.stringify(payload, null, 2)
    } else if (request.bodyType === 'form' && request.formFields?.length) {
      if (!hasHeader('Content-Type')) headers['Content-Type'] = 'application/x-www-form-urlencoded'
      const sp = new URLSearchParams()
      for (const f of request.formFields) {
        if (f.enabled && f.name.trim()) sp.append(applyVariables(f.name, variables), applyVariables(f.value, variables))
      }
      body = sp.toString()
    } else {
      body = applyVariables(request.body || '', variables)
    }
  }
  return { url: resolvedUrl, headers, body }
}

export function generatePythonRequestsSnippet(request: APIRequest, variables: Record<string, string> = {}, collectionAuth?: APIAuthConfig): string {
  const method = (request.method || 'GET').toUpperCase()
  const { url, headers, body } = resolvedHeadersWithAuth(request, variables, collectionAuth)
  const lines = ['import requests', '', `url = ${JSON.stringify(url)}`]
  if (Object.keys(headers).length) lines.push(`headers = ${JSON.stringify(headers, null, 2)}`)
  if (body) lines.push(`payload = ${JSON.stringify(body)}`)
  const args = [JSON.stringify(method), 'url']
  if (Object.keys(headers).length) args.push('headers=headers')
  if (body) args.push('data=payload.encode("utf-8")')
  if (request.settings?.insecureSkipVerify) args.push('verify=False')
  if (request.settings?.followRedirects === false) args.push('allow_redirects=False')
  lines.push(`response = requests.request(${args.join(', ')})`, 'print(response.status_code, response.text)')
  return lines.join('\n')
}

export function generateGoHttpSnippet(request: APIRequest, variables: Record<string, string> = {}, collectionAuth?: APIAuthConfig): string {
  const method = (request.method || 'GET').toUpperCase()
  const { url, headers, body } = resolvedHeadersWithAuth(request, variables, collectionAuth)
  const bodyExpr = body ? `strings.NewReader(${JSON.stringify(body)})` : 'nil'
  const headerLines = Object.entries(headers)
    .map(([k, v]) => `\treq.Header.Set(${JSON.stringify(k)}, ${JSON.stringify(v)})`)
    .join('\n')
  return [
    'package main',
    '',
    'import (',
    '\t"fmt"',
    '\t"io"',
    '\t"net/http"',
    ...(body ? ['\t"strings"'] : []),
    ')',
    '',
    'func main() {',
    `\treq, err := http.NewRequest(${JSON.stringify(method)}, ${JSON.stringify(url)}, ${bodyExpr})`,
    '\tif err != nil { panic(err) }',
    ...(headerLines ? [headerLines] : []),
    '\tresp, err := http.DefaultClient.Do(req)',
    '\tif err != nil { panic(err) }',
    '\tdefer resp.Body.Close()',
    '\tdata, _ := io.ReadAll(resp.Body)',
    '\tfmt.Println(resp.Status, string(data))',
    '}',
  ].join('\n')
}

export function generateHttpieSnippet(request: APIRequest, variables: Record<string, string> = {}, collectionAuth?: APIAuthConfig): string {
  const method = (request.method || 'GET').toUpperCase()
  const { url, headers, body } = resolvedHeadersWithAuth(request, variables, collectionAuth)
  const parts = ['http']
  if (request.settings?.insecureSkipVerify) parts.push('--verify=no')
  if (request.settings?.followRedirects !== false) parts.push('--follow')
  parts.push(method, shellQuoteSingle(url))
  for (const [k, v] of Object.entries(headers)) {
    parts.push(shellQuoteSingle(`${k}:${v}`))
  }
  const cmd = parts.join(' \\\n  ')
  return body ? `printf %s ${shellQuoteSingle(body)} | ${cmd}` : cmd
}

export function extractTemplateVariableNames(request: APIRequest | null): string[] {
  if (!request) return []
  const chunks = [
    request.url || '',
    request.body || '',
    request.graphqlVariables || '',
    request.auth?.token || '',
    request.auth?.username || '',
    request.auth?.password || '',
    request.auth?.key || '',
    request.auth?.value || '',
    ...(request.params ?? []).filter((p) => p.enabled).flatMap((p) => [p.name, p.value]),
    ...(request.headers ?? []).filter((h) => h.enabled).flatMap((h) => [h.name, h.value]),
    ...(request.formFields ?? []).filter((f) => f.enabled).flatMap((f) => [f.name, f.value]),
  ]
  const seen = new Set<string>()
  const names: string[] = []
  const re = /\{\{\s*([A-Za-z0-9_$.-]+)\s*\}\}/g
  for (const chunk of chunks) {
    for (const match of chunk.matchAll(re)) {
      const name = match[1]
      if (!name || name.startsWith('$') || seen.has(name)) continue
      seen.add(name)
      names.push(name)
    }
  }
  return names
}

export interface ParsedCookie {
  name: string
  value: string
  domain: string
  path: string
  expires: string
  httpOnly: boolean
  secure: boolean
  sameSite: string
}

export function parseSetCookieHeaders(headers: APIHeader[]): ParsedCookie[] {
  const cookies: ParsedCookie[] = []
  for (const header of headers) {
    if (header.name.toLowerCase() !== 'set-cookie') continue
    const parts = header.value.split(';').map((s) => s.trim()).filter(Boolean)
    if (!parts.length) continue
    const first = parts[0]
    const eq = first.indexOf('=')
    if (eq <= 0) continue
    const cookie: ParsedCookie = {
      name: first.slice(0, eq).trim(),
      value: first.slice(eq + 1).trim(),
      domain: '',
      path: '/',
      expires: '',
      httpOnly: false,
      secure: false,
      sameSite: '',
    }
    for (const attr of parts.slice(1)) {
      const idx = attr.indexOf('=')
      const key = (idx >= 0 ? attr.slice(0, idx) : attr).trim().toLowerCase()
      const val = idx >= 0 ? attr.slice(idx + 1).trim() : ''
      if (key === 'domain') cookie.domain = val
      else if (key === 'path') cookie.path = val
      else if (key === 'expires' || key === 'max-age') cookie.expires = cookie.expires ? `${cookie.expires} / ${val}` : val
      else if (key === 'httponly') cookie.httpOnly = true
      else if (key === 'secure') cookie.secure = true
      else if (key === 'samesite') cookie.sameSite = val
    }
    cookies.push(cookie)
  }
  return cookies
}

export interface ParsedSseFrame {
  index: number
  event: string
  id: string
  data: string
  prettyJson: string
  isJson: boolean
}

export function parseSseFrames(body: string): ParsedSseFrame[] {
  if (!body.trim()) return []
  const rawBlocks = body.replace(/\r\n/g, '\n').split(/\n\n+/)
  const frames: ParsedSseFrame[] = []
  for (const block of rawBlocks) {
    let event = 'message'
    let frameId = ''
    const dataLines: string[] = []
    for (const line of block.split('\n')) {
      if (!line || line.startsWith(':')) continue
      if (line.startsWith('event:')) event = line.slice(6).trim() || 'message'
      else if (line.startsWith('id:')) frameId = line.slice(3).trim()
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).replace(/^ /, ''))
    }
    if (!dataLines.length && event === 'message' && !frameId) continue
    const data = dataLines.join('\n')
    let prettyJson = ''
    let isJson = false
    if (data.trim().startsWith('{') || data.trim().startsWith('[')) {
      try {
        prettyJson = JSON.stringify(JSON.parse(data), null, 2)
        isJson = true
      } catch {
        isJson = false
      }
    }
    frames.push({ index: frames.length + 1, event, id: frameId, data, prettyJson, isJson })
  }
  return frames
}

export function highlightJsonHtml(source: string): string {
  const escaped = source.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
  const jsonColored = escaped.replace(
    /("(?:\\u[a-fA-F0-9]{4}|\\[^u]|[^\\"])*"(\s*:)?|\b(?:true|false|null)\b|-?\d+(?:\.\d*)?(?:[eE][+-]?\d+)?)/g,
    (match) => {
      if (match.startsWith('"')) {
        if (match.endsWith(':')) {
          return `<span class="api-hl-key">${match.slice(0, -1)}</span>:`
        }
        return `<span class="api-hl-str">${match}</span>`
      }
      if (/^(true|false)$/.test(match)) return `<span class="api-hl-bool">${match}</span>`
      if (match === 'null') return `<span class="api-hl-null">${match}</span>`
      return `<span class="api-hl-num">${match}</span>`
    },
  )
  return jsonColored.replace(/\{\{\s*([A-Za-z0-9_$.-]+)\s*\}\}/g, '<span class="api-hl-var">{{$1}}</span>')
}

export function highlightUrlHtml(rawUrl: string, variables: Record<string, string>): string {
  const escaped = (rawUrl || '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
  const qIdx = escaped.indexOf('?')
  const basePart = qIdx >= 0 ? escaped.slice(0, qIdx) : escaped
  const queryPart = qIdx >= 0 ? escaped.slice(qIdx) : ''
  const colorVars = (segment: string) =>
    segment.replace(/\{\{\s*([A-Za-z0-9_$.-]+)\s*\}\}/g, (full, name: string) => {
      const defined = name.startsWith('$') || Object.prototype.hasOwnProperty.call(variables, name)
      return `<span class="api-url-tok-var ${defined ? 'is-defined' : 'is-missing'}">${full}</span>`
    })
  const coloredBase = colorVars(basePart).replace(
    /(\/)(:[A-Za-z_][A-Za-z0-9_-]*|\{[A-Za-z_][A-Za-z0-9_-]*\})/g,
    '$1<span class="api-url-tok-path">$2</span>',
  )
  if (!queryPart) return coloredBase
  return `${coloredBase}<span class="api-url-tok-query">${colorVars(queryPart)}</span>`
}

export function syncUrlQueryWithParams(rawUrl: string, params: APIParam[]): string {
  const hashIdx = rawUrl.indexOf('#')
  const hash = hashIdx >= 0 ? rawUrl.slice(hashIdx) : ''
  const withoutHash = hashIdx >= 0 ? rawUrl.slice(0, hashIdx) : rawUrl
  const qIdx = withoutHash.indexOf('?')
  const base = qIdx >= 0 ? withoutHash.slice(0, qIdx) : withoutHash
  const enabledQuery = params.filter((p) => p.type !== 'path' && p.enabled && p.name.trim())
  if (!enabledQuery.length) return `${base}${hash}`
  const pairs = enabledQuery.map((p) => {
    const k = p.name.trim()
    const v = p.value ?? ''
    const encK = k.includes('{{') ? k : encodeURIComponent(k)
    const encV = v.includes('{{') ? v : encodeURIComponent(v)
    return v === '' ? encK : `${encK}=${encV}`
  })
  return `${base}?${pairs.join('&')}${hash}`
}

function normalizeStatus(status: APITestingStatus): APITestingStatus {
  const collections = (status.collections ?? []).map(normalizeCollection)
  const activeCollectionId = status.activeCollectionId || collections[0]?.id || ''
  return {
    path: status.path || '',
    databasePath: status.databasePath || '',
    collections,
    activeCollectionId,
    collectionCount: Number(status.collectionCount ?? collections.length),
    requestCount: Number(status.requestCount ?? collections.reduce((sum, collection) => sum + collection.requests.length, 0)),
    lastSaveError: status.lastSaveError || '',
    lastLoadError: status.lastLoadError || '',
  }
}

function normalizeCollection(collection: APICollection): APICollection {
  const requests = (collection.requests ?? []).map(normalizeRequest)
  const environments = (collection.environments ?? []).map(normalizeEnvironment)
  const normalizedRequests = requests.length ? requests : [newAPIRequest()]
  const normalizedEnvironments = environments.length ? environments : [newAPIEnvironment()]
  const variables = (collection.variables ?? []).map(normalizeVariable)
  return {
    id: collection.id || id('col'),
    name: collection.name || 'API 集合',
    auth: normalizeAuth(collection.auth),
    headers: (collection.headers ?? []).map(normalizeHeader),
    variables,
    environments: normalizedEnvironments,
    requests: normalizedRequests,
    git: normalizeGitConfig(collection.git),
    activeEnvironmentId: collection.activeEnvironmentId || normalizedEnvironments[0]?.id || '',
    activeRequestId: collection.activeRequestId || normalizedRequests[0]?.id || '',
    updatedAt: Number(collection.updatedAt ?? Math.floor(Date.now() / 1000)),
  }
}

function normalizeAuth(auth?: APIAuthConfig): APIAuthConfig | undefined {
  if (!auth) return undefined
  return {
    type: auth.type || 'none',
    token: auth.token || '',
    username: auth.username || '',
    password: auth.password || '',
    key: auth.key || '',
    value: auth.value || '',
    in: auth.in === 'query' ? 'query' : 'header',
  }
}

function normalizeFormField(field: APIFormField): APIFormField {
  return {
    id: field.id || id('fld'),
    name: field.name || '',
    value: field.value || '',
    type: field.type === 'file' ? 'file' : 'text',
    enabled: Boolean(field.enabled),
  }
}

function normalizeVarExtract(item: APIVarExtract): APIVarExtract {
  return {
    id: item.id || id('ext'),
    name: item.name || '',
    source: item.source || 'json',
    target: item.target || '',
    scope: item.scope === 'collection' ? 'collection' : 'environment',
    enabled: Boolean(item.enabled),
  }
}

function normalizeRequestSettings(settings?: APIRequestSettings): APIRequestSettings | undefined {
  if (!settings) return undefined
  return {
    followRedirects: settings.followRedirects ?? true,
    insecureSkipVerify: Boolean(settings.insecureSkipVerify),
  }
}

function normalizeGitConfig(git: APICollection['git']): APICollection['git'] {
  if (!git) return undefined
  return {
    path: git.path || '',
    remote: git.remote || '',
    branch: git.branch || '',
  }
}

function fallbackDefaultCollection(): APICollection {
  return normalizeCollection({
    id: fallbackCollectionId,
    name: '默认集合',
    variables: [{ id: id('var'), name: 'baseUrl', value: 'https://httpbin.org', enabled: true }],
    environments: [{ id: fallbackEnvironmentId, name: '默认环境', variables: [] }],
    requests: [newAPIRequest()],
    activeEnvironmentId: fallbackEnvironmentId,
    activeRequestId: '',
    updatedAt: Math.floor(Date.now() / 1000),
  })
}

function normalizeRequest(request: APIRequest): APIRequest {
  return {
    id: request.id || id('req'),
    name: request.name || '新请求',
    folder: request.folder || '',
    method: String(request.method || 'GET').toUpperCase(),
    url: request.url || '',
    auth: normalizeAuth(request.auth),
    bodyType: request.bodyType || 'none',
    body: request.body || '',
    formFields: (request.formFields ?? []).map(normalizeFormField),
    graphqlVariables: request.graphqlVariables || '',
    params: (request.params ?? []).map(normalizeParam),
    headers: (request.headers ?? []).map(normalizeHeader),
    vars: (request.vars ?? []).map(normalizeVarExtract),
    assertions: (request.assertions ?? []).map(normalizeAssertion),
    settings: normalizeRequestSettings(request.settings),
    notes: request.notes || '',
    updatedAt: Number(request.updatedAt ?? Math.floor(Date.now() / 1000)),
  }
}

function normalizeEnvironment(environment: APIEnvironment): APIEnvironment {
  return {
    id: environment.id || id('env'),
    name: environment.name || '环境',
    variables: (environment.variables ?? []).map(normalizeVariable),
    updatedAt: Number(environment.updatedAt ?? Math.floor(Date.now() / 1000)),
  }
}

function normalizeHeader(header: APIHeader): APIHeader {
  return {
    id: header.id || id('hdr'),
    name: header.name || '',
    value: header.value || '',
    enabled: Boolean(header.enabled),
  }
}

function normalizeParam(param: APIParam): APIParam {
  return {
    id: param.id || id('param'),
    name: param.name || '',
    value: param.value || '',
    type: param.type === 'path' ? 'path' : 'query',
    enabled: Boolean(param.enabled),
  }
}

function normalizeVariable(variable: APIVariable): APIVariable {
  return {
    id: variable.id || id('var'),
    name: variable.name || '',
    value: variable.value || '',
    enabled: Boolean(variable.enabled),
    secret: Boolean(variable.secret),
  }
}

function normalizeAssertion(assertion: APIAssertion): APIAssertion {
  return {
    id: assertion.id || id('ast'),
    kind: assertion.kind || 'status',
    target: assertion.target || '',
    operator: assertion.operator || 'equals',
    expected: assertion.expected || '',
    enabled: Boolean(assertion.enabled),
  }
}

function normalizeRunResult(result: Partial<APIRunResult>): APIRunResult {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
    method: result.method || '',
    requestUrl: result.requestUrl || '',
    statusCode: Number(result.statusCode ?? 0),
    statusText: result.statusText || '',
    durationMs: Number(result.durationMs ?? 0),
    headers: (result.headers ?? []).map(normalizeHeader),
    sentHeaders: (result.sentHeaders ?? []).map(normalizeHeader),
    sentBody: result.sentBody || '',
    body: result.body || '',
    bodyBase64: result.bodyBase64 || '',
    bodySize: Number(result.bodySize ?? 0),
    bodyTruncated: Boolean(result.bodyTruncated),
    contentType: result.contentType || '',
    timing: result.timing
      ? {
          dnsMs: Number(result.timing.dnsMs ?? 0),
          connectMs: Number(result.timing.connectMs ?? 0),
          tlsMs: Number(result.timing.tlsMs ?? 0),
          ttfbMs: Number(result.timing.ttfbMs ?? 0),
          downloadMs: Number(result.timing.downloadMs ?? 0),
          totalMs: Number(result.timing.totalMs ?? 0),
        }
      : undefined,
    streaming: Boolean(result.streaming),
    assertionResults: (result.assertionResults ?? []).map(normalizeAssertionResult),
    passed: Number(result.passed ?? 0),
    failed: Number(result.failed ?? 0),
    extractedVariables: (result.extractedVariables ?? []).map(normalizeExtractedVariable),
    error: result.error || '',
    missingVariables: result.missingVariables ?? [],
  }
}

function normalizeExtractedVariable(item: Partial<APIExtractedVariable>): APIExtractedVariable {
  return {
    name: item.name || '',
    value: item.value || '',
    scope: item.scope || 'environment',
    ok: Boolean(item.ok),
    message: item.message || '',
  }
}

function normalizeCollectionRunResult(result: Partial<APICollectionRunResult>): APICollectionRunResult {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
    collectionId: result.collectionId || '',
    folder: result.folder || '',
    total: Number(result.total ?? 0),
    passed: Number(result.passed ?? 0),
    failed: Number(result.failed ?? 0),
    durationMs: Number(result.durationMs ?? 0),
    items: (result.items ?? []).map(normalizeCollectionRunItem),
    extractedVariables: (result.extractedVariables ?? []).map(normalizeExtractedVariable),
  }
}

function normalizeCollectionRunItem(item: Partial<APICollectionRunItem>): APICollectionRunItem {
  return {
    requestId: item.requestId || '',
    name: item.name || '',
    folder: item.folder || '',
    method: item.method || 'GET',
    requestUrl: item.requestUrl || '',
    ok: Boolean(item.ok),
    statusCode: Number(item.statusCode ?? 0),
    statusText: item.statusText || '',
    durationMs: Number(item.durationMs ?? 0),
    passed: Number(item.passed ?? 0),
    failed: Number(item.failed ?? 0),
    error: item.error || '',
    extractedVariables: (item.extractedVariables ?? []).map(normalizeExtractedVariable),
  }
}

function normalizeExportResult(result: Partial<APIExportResult>): APIExportResult {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
    path: result.path || '',
    error: result.error || '',
  }
}

async function fallbackRunCollection(payload: APICollectionRunRequest): Promise<APICollectionRunResult> {
  const started = performance.now()
  const collection = fallbackStatus.collections.find((item) => item.id === payload.collectionId) ?? fallbackStatus.collections[0]
  if (!collection) {
    return normalizeCollectionRunResult({ ok: false, message: '集合不存在' })
  }
  const folder = (payload.folder || '').trim()
  const requests = collection.requests.filter((req) => {
    if (!folder) return true
    const reqFolder = req.folder?.trim() || '未分组'
    return reqFolder === folder || reqFolder.startsWith(`${folder}/`)
  })
  const items: APICollectionRunItem[] = []
  let passed = 0
  let failed = 0
  for (const req of requests) {
    const res = await fallbackRun({
      collectionId: collection.id,
      environmentId: payload.environmentId,
      request: req,
      timeoutSeconds: payload.timeoutSeconds,
      variables: payload.variables,
      collectionAuth: payload.collectionAuth,
    })
    const ok = res.ok && res.failed === 0 && (res.statusCode < 400 || res.assertionResults.length > 0)
    if (ok) passed += 1
    else failed += 1
    items.push({
      requestId: req.id,
      name: req.name,
      folder: req.folder || '',
      method: res.method,
      requestUrl: res.requestUrl,
      ok,
      statusCode: res.statusCode,
      statusText: res.statusText,
      durationMs: res.durationMs,
      passed: res.passed,
      failed: res.failed,
      error: res.error,
    })
    if (payload.stopOnFailure && !ok) break
  }
  return normalizeCollectionRunResult({
    ok: failed === 0,
    message: `批量运行完成：${passed}/${items.length} 通过`,
    collectionId: collection.id,
    folder,
    total: requests.length,
    passed,
    failed,
    durationMs: Math.round(performance.now() - started),
    items,
  })
}

function normalizeRunSnapshot(result: Partial<APIRunSnapshot> & { result?: Partial<APIRunResult> }): APIRunSnapshot {
  return {
    ok: Boolean(result.ok),
    running: Boolean(result.running),
    message: result.message || '',
    updatedAt: Number(result.updatedAt ?? 0),
    result: normalizeRunResult(result.result ?? {}),
  }
}

function normalizeGitStatus(result: Partial<APIGitStatus>): APIGitStatus {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
    collectionId: result.collectionId || '',
    path: result.path || '',
    remote: result.remote || '',
    branch: result.branch || '',
    dirty: Boolean(result.dirty),
    files: result.files ?? [],
    error: result.error || '',
  }
}

function normalizeImportResult(result: APIImportResult): APIImportResult {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
    importedCount: Number(result.importedCount ?? 0),
    error: result.error || '',
    status: normalizeStatus(result.status),
  }
}

function normalizeRunStopResult(result: APIRunStopResult): APIRunStopResult {
  return {
    ok: Boolean(result.ok),
    message: result.message || '',
  }
}

function normalizeAssertionResult(result: APIAssertionResult): APIAssertionResult {
  return {
    id: result.id || id('ast'),
    kind: result.kind || '',
    target: result.target || '',
    operator: result.operator || '',
    expected: result.expected || '',
    actual: result.actual || '',
    passed: Boolean(result.passed),
    message: result.message || '',
  }
}

async function fallbackRun(payload: APIRunRequest): Promise<APIRunResult> {
  const started = performance.now()
  const collection = fallbackStatus.collections.find((item) => item.id === payload.collectionId)
  const environment = collection?.environments.find((item) => item.id === payload.environmentId)
  const variables = variableMap(collection, environment)
  const request = normalizeRequest(payload.request)
  const requestUrl = resolveRequestUrl(request.url, request.params, variables)
  const body = applyVariables(request.body, variables)
  const controller = new AbortController()
  if (payload.runId) {
    fallbackRunControllers.set(payload.runId, controller)
  }
  try {
    const response = await fetch(requestUrl, {
      method: request.method,
      headers: Object.fromEntries(
        request.headers
          .filter((header) => header.enabled && header.name.trim())
          .map((header) => [applyVariables(header.name, variables), applyVariables(header.value, variables)]),
      ),
      body: request.method === 'GET' || request.method === 'HEAD' || !body ? undefined : body,
      signal: controller.signal,
    })
    const baseResult = normalizeRunResult({
      ok: true,
      message: '正在接收响应',
      method: request.method,
      requestUrl,
      statusCode: response.status,
      statusText: `${response.status} ${response.statusText}`,
      durationMs: Math.round(performance.now() - started),
      headers: Array.from(response.headers.entries()).map(([name, value]) => ({ id: id('hdr'), name, value, enabled: true })),
      body: '',
      bodySize: 0,
      bodyTruncated: false,
      contentType: response.headers.get('content-type') || '',
      streaming: (response.headers.get('content-type') || '').toLowerCase().includes('event-stream'),
      assertionResults: [],
      passed: 0,
      failed: 0,
    })
    updateFallbackRunSnapshot(payload.runId, baseResult)
    const bodyResult = await readFetchResponseBody(response, controller.signal, (text, truncated) => {
      updateFallbackRunSnapshot(payload.runId, {
        ...baseResult,
        durationMs: Math.round(performance.now() - started),
        body: text,
        bodySize: text.length,
        bodyTruncated: truncated,
        message: '正在接收响应',
      })
    })
    const result = normalizeRunResult({
      ...baseResult,
      message: bodyResult.streaming && bodyResult.stopped ? 'SSE 已停止' : '请求完成',
      durationMs: Math.round(performance.now() - started),
      body: bodyResult.text,
      bodySize: bodyResult.text.length,
      bodyTruncated: bodyResult.truncated,
    })
    result.assertionResults = evaluateAssertions(request.assertions, result)
    result.passed = result.assertionResults.filter((item) => item.passed).length
    result.failed = result.assertionResults.length - result.passed
    if (bodyResult.streaming) {
      result.message = bodyResult.stopped ? 'SSE 已停止' : 'SSE 已结束'
    } else {
      result.message = result.assertionResults.length ? `请求完成，断言 ${result.passed}/${result.assertionResults.length} 通过` : '请求完成'
    }
    return result
  } catch (error) {
    const stopped = controller.signal.aborted
    return normalizeRunResult({
      ok: false,
      message: stopped ? '请求已停止' : '请求失败',
      method: request.method,
      requestUrl,
      statusCode: 0,
      statusText: '',
      durationMs: Math.round(performance.now() - started),
      headers: [],
      body: '',
      bodySize: 0,
      bodyTruncated: false,
      contentType: '',
      assertionResults: [],
      passed: 0,
      failed: 0,
      error: stopped ? '请求已停止' : error instanceof Error ? error.message : String(error),
    })
  } finally {
    if (payload.runId && fallbackRunControllers.get(payload.runId) === controller) {
      fallbackRunControllers.delete(payload.runId)
    }
    if (payload.runId) {
      fallbackRunSnapshots.delete(payload.runId)
    }
  }
}

async function readFetchResponseBody(response: Response, signal: AbortSignal, onUpdate?: (text: string, truncated: boolean) => void) {
  const contentType = response.headers.get('content-type') || ''
  const streaming = contentType.toLowerCase().includes('event-stream')
  if (!streaming) {
    return { text: await response.text(), streaming: false, truncated: false, stopped: signal.aborted }
  }
  const reader = response.body?.getReader()
  if (!reader) {
    return { text: 'SSE 连接已建立，暂未收到事件', streaming: true, truncated: false, stopped: signal.aborted }
  }
  const decoder = new TextDecoder()
  let text = ''
  let truncated = false
  try {
    while (true) {
      const chunk = await reader.read()
      if (chunk.done) break
      const value = decoder.decode(chunk.value, { stream: true })
      if (text.length < 64 * 1024) {
        const remaining = 64 * 1024 - text.length
        text += value.slice(0, remaining)
        if (value.length > remaining) truncated = true
      } else {
        truncated = true
      }
      onUpdate?.(text || 'SSE 连接已建立，暂未收到事件', truncated)
    }
    const tail = decoder.decode()
    if (tail) {
      if (text.length < 64 * 1024) {
        const remaining = 64 * 1024 - text.length
        text += tail.slice(0, remaining)
        if (tail.length > remaining) truncated = true
      } else {
        truncated = true
      }
    }
    if (text.length > 64 * 1024) {
      text = text.slice(0, 64 * 1024)
      truncated = true
    }
  } catch (error) {
    if (!signal.aborted) throw error
  } finally {
    await reader.cancel().catch(() => undefined)
  }
  return { text: text || 'SSE 连接已建立，暂未收到事件', streaming: true, truncated, stopped: signal.aborted }
}

function updateFallbackRunSnapshot(runId: string | undefined, result: APIRunResult) {
  if (!runId) return
  fallbackRunSnapshots.set(
    runId,
    normalizeRunSnapshot({
      ok: true,
      running: true,
      message: result.message,
      updatedAt: Date.now(),
      result,
    }),
  )
}

function evaluateAssertions(assertions: APIAssertion[], result: APIRunResult): APIAssertionResult[] {
  return assertions
    .filter((assertion) => assertion.enabled)
    .map((assertion) => {
      const actual = actualForAssertion(assertion, result)
      const passed = compareAssertion(assertion, actual)
      return {
        id: assertion.id,
        kind: assertion.kind,
        target: assertion.target,
        operator: assertion.operator,
        expected: assertion.expected,
        actual: actual.value,
        passed,
        message: passed ? '通过' : '未通过',
      }
    })
}

function actualForAssertion(assertion: APIAssertion, result: APIRunResult) {
  if (assertion.kind === 'status') return { value: String(result.statusCode), exists: true }
  if (assertion.kind === 'response_time') return { value: String(result.durationMs), exists: true }
  if (assertion.kind === 'body') return { value: result.body, exists: result.body.length > 0 }
  if (assertion.kind === 'header') {
    const header = result.headers.find((item) => item.name.toLowerCase() === assertion.target.toLowerCase())
    return { value: header?.value || '', exists: Boolean(header) }
  }
  if (assertion.kind === 'json') {
    try {
      const parsed = JSON.parse(result.body)
      const value = jsonPathValue(parsed, assertion.target)
      return { value: value === undefined ? '' : typeof value === 'string' ? value : JSON.stringify(value), exists: value !== undefined }
    } catch {
      return { value: '', exists: false }
    }
  }
  return { value: '', exists: false }
}

function compareAssertion(assertion: APIAssertion, actual: { value: string; exists: boolean }) {
  if (assertion.operator === 'exists') return actual.exists
  if (assertion.operator === 'contains') return actual.value.includes(assertion.expected)
  if (assertion.operator === 'not_contains') return !actual.value.includes(assertion.expected)
  if (assertion.operator === 'matches') {
    try {
      return new RegExp(assertion.expected).test(actual.value)
    } catch {
      return false
    }
  }
  if (assertion.operator === 'not_equals') return actual.value !== assertion.expected
  if (assertion.operator === 'less_than') return Number(actual.value) < Number(assertion.expected)
  if (assertion.operator === 'greater_than') return Number(actual.value) > Number(assertion.expected)
  return actual.value === assertion.expected
}

function jsonPathValue(value: unknown, path: string): unknown {
  const segments = path.replace(/^\$\.?/, '').split('.').filter(Boolean)
  let current: unknown = value
  for (const segment of segments) {
    const match = segment.match(/^([^\[]+)(?:\[(\d+)\])?$/)
    if (!match || current === null || typeof current !== 'object') return undefined
    current = (current as Record<string, unknown>)[match[1]]
    if (match[2] !== undefined) {
      if (!Array.isArray(current)) return undefined
      current = current[Number(match[2])]
    }
  }
  return current
}

function variableMap(collection?: APICollection, environment?: APIEnvironment) {
  const variables: Record<string, string> = {}
  for (const variable of collection?.variables ?? []) {
    if (variable.enabled && variable.name.trim()) variables[variable.name.trim()] = variable.value
  }
  for (const variable of environment?.variables ?? []) {
    if (variable.enabled && variable.name.trim()) variables[variable.name.trim()] = variable.value
  }
  return variables
}

function applyVariables(text: string, variables: Record<string, string>) {
  return text.replace(/\{\{\s*([A-Za-z0-9_$.-]+)\s*\}\}/g, (match, name) => {
    if (name === '$timestamp') return String(Math.floor(Date.now() / 1000))
    if (name === '$isoTimestamp') return new Date().toISOString()
    if (name === '$uuid' || name === '$guid') return typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : `00000000-0000-4000-8000-${Date.now().toString(16).padStart(12, '0')}`
    if (name === '$randomInt') return String(Math.floor(Math.random() * 1000))
    return variables[name] ?? match
  })
}

function resolveRequestUrl(rawUrl: string, params: APIParam[], variables: Record<string, string>) {
  let resolved = applyVariables(rawUrl, variables)
  for (const param of params) {
    if (!param.enabled || param.type !== 'path' || !param.name.trim()) continue
    const name = applyVariables(param.name, variables)
    const value = encodeURIComponent(applyVariables(param.value, variables))
    resolved = resolved.replaceAll(`:${name}`, value).replaceAll(`{${name}}`, value)
  }
  try {
    const url = new URL(resolved)
    for (const param of params) {
      if (!param.enabled || param.type !== 'query' || !param.name.trim()) continue
      url.searchParams.append(applyVariables(param.name, variables), applyVariables(param.value, variables))
    }
    return url.toString()
  } catch {
    return resolved
  }
}

function refreshFallbackCounts() {
  fallbackStatus.collectionCount = fallbackStatus.collections.length
  fallbackStatus.requestCount = fallbackStatus.collections.reduce((sum, collection) => sum + collection.requests.length, 0)
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function tokenizeCurl(source: string) {
  const normalized = source.trim().replace(/\\\r?\n/g, ' ').replace(/\^\r?\n/g, ' ').replace(/`\r?\n/g, ' ')
  const tokens: string[] = []
  let current = ''
  let quote = ''
  for (let index = 0; index < normalized.length; index += 1) {
    const char = normalized[index]
    if (quote) {
      if (char === quote) {
        quote = ''
      } else if (quote === '"' && char === '\\' && index + 1 < normalized.length) {
        index += 1
        current += normalized[index]
      } else {
        current += char
      }
      continue
    }
    if (char === '"' || char === "'") {
      quote = char
      continue
    }
    if (/\s/.test(char)) {
      if (current) {
        tokens.push(current)
        current = ''
      }
      continue
    }
    if (char === '\\' && index + 1 < normalized.length) {
      index += 1
      current += normalized[index]
      continue
    }
    current += char
  }
  if (current) tokens.push(current)
  return tokens
}

function parseCurlHeader(raw: string): APIHeader | null {
  const index = raw.indexOf(':')
  if (index <= 0) return null
  return {
    id: id('hdr'),
    name: raw.slice(0, index).trim(),
    value: raw.slice(index + 1).trim(),
    enabled: true,
  }
}

function curlOptionHasValue(token: string) {
  return [
    '-o',
    '--output',
    '-x',
    '--proxy',
    '--connect-timeout',
    '--max-time',
    '--retry',
    '--cacert',
    '--cert',
    '--key',
    '--request-target',
    '--resolve',
  ].some((option) => token === option || token.startsWith(`${option}=`))
}

function splitCurlUrl(rawUrl: string) {
  const hashIndex = rawUrl.indexOf('#')
  const hash = hashIndex >= 0 ? rawUrl.slice(hashIndex) : ''
  const withoutHash = hashIndex >= 0 ? rawUrl.slice(0, hashIndex) : rawUrl
  const queryIndex = withoutHash.indexOf('?')
  if (queryIndex < 0) return { url: rawUrl, params: [] as APIParam[] }
  return {
    url: `${withoutHash.slice(0, queryIndex)}${hash}`,
    params: parseCurlParams(withoutHash.slice(queryIndex + 1)),
  }
}

function parseCurlParams(raw: string): APIParam[] {
  return raw
    .split('&')
    .filter(Boolean)
    .map((part) => {
      const equalIndex = part.indexOf('=')
      const name = equalIndex >= 0 ? part.slice(0, equalIndex) : part
      const value = equalIndex >= 0 ? part.slice(equalIndex + 1) : ''
      return {
        id: id('param'),
        name: safeDecodeCurlValue(name),
        value: safeDecodeCurlValue(value),
        type: 'query',
        enabled: true,
      }
    })
}

function safeDecodeCurlValue(value: string) {
  try {
    return decodeURIComponent(value.replace(/\+/g, ' '))
  } catch {
    return value
  }
}

function inferCurlBodyType(headers: APIHeader[], body: string) {
  const contentType = headers.find((header) => header.name.toLowerCase() === 'content-type')?.value.toLowerCase() ?? ''
  if (contentType.includes('application/json')) return 'json'
  if (contentType.includes('application/x-www-form-urlencoded') || /^[^=&\s]+=[\s\S]*(&[^=&\s]+=[\s\S]*)*$/.test(body)) return 'form'
  if (/^\s*[\[{]/.test(body)) return 'json'
  return 'text'
}

function requestNameFromUrl(method: string, rawUrl: string) {
  const withoutQuery = rawUrl.split('?')[0] || rawUrl
  const path = withoutQuery.replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]+/i, '').replace(/^\{\{[^}]+\}\}/, '')
  const segments = path.split('/').filter(Boolean)
  const label = segments.length ? segments.at(-1) : withoutQuery.replace(/^[a-z][a-z0-9+.-]*:\/\//i, '').split('/')[0]
  return `${method} ${label || '请求'}`
}

function id(prefix: string) {
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
}
