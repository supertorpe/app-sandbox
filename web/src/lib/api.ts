/**
 * Thin transport for the local app-sandbox API. Every non-2xx response throws
 * an `ApiError` carrying the HTTP status, the `code` from the server's
 * `{error, code}` envelope and a human-readable message.
 */
export class ApiError extends Error {
  status: number
  code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

function buildQuery(params?: Record<string, string | number | undefined>): string {
  if (!params) return ''
  return new URLSearchParams(
    Object.entries(params)
      .filter(([, value]) => value !== undefined)
      .map(([key, value]) => [key, String(value)]),
  ).toString()
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...((init?.headers as Record<string, string>) ?? {}),
    },
  })
  if (!res.ok) {
    const text = await res.text()
    let body: unknown = undefined
    if (text.trim() !== '') {
      try {
        body = JSON.parse(text)
      } catch {
        body = text
      }
    }
    const envelope =
      body !== null && typeof body === 'object' && !Array.isArray(body)
        ? (body as { error?: unknown; code?: unknown })
        : undefined
    const message =
      typeof envelope?.error === 'string'
        ? envelope.error
        : typeof body === 'string'
          ? body.slice(0, 200)
          : res.statusText || 'request failed'
    const code = typeof envelope?.code === 'string' ? envelope.code : ''
    throw new ApiError(res.status, code, message)
  }
  // DELETE endpoints answer 204 with no body; parsing it would throw.
  if (res.status === 204) return undefined as T
  const raw = await res.text()
  // An empty 2xx payload is a successful write; anything else must be JSON —
  // an HTML error page or truncated body is a failure, never a success.
  if (raw.trim() === '') return undefined as T
  return JSON.parse(raw) as T
}

export function apiGet<T>(path: string, params?: Record<string, string | number | undefined>): Promise<T> {
  const query = buildQuery(params)
  return request<T>(query ? `${path}?${query}` : path)
}

export function apiPost<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: 'POST', body: JSON.stringify(body) })
}

export function apiPut<T>(path: string, body: unknown): Promise<T> {
  return request<T>(path, { method: 'PUT', body: JSON.stringify(body) })
}

export function apiDelete<T>(path: string, params?: Record<string, string | number | undefined>): Promise<T> {
  const query = buildQuery(params)
  return request<T>(query ? `${path}?${query}` : path, { method: 'DELETE' })
}

export function encodePathSegment(value: string): string {
  return encodeURIComponent(value)
}

export function safeHttpUrl(url: string): string {
  const parsed = new URL(url, window.location.origin)
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('unsafe URL')
  }
  return parsed.toString()
}

/** Build the noVNC URL using the dashboard's host (so remote dashboard access
 *  opens the VNC server on the same host) and the port from the server URL. */
export function dashboardVncUrl(serverUrl: string | undefined | null): string | null {
  if (!serverUrl) return null
  try {
    const parsed = new URL(serverUrl, window.location.origin)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return null
    const port = parsed.port
    if (!port) return null
    const out = new URL(window.location.origin)
    out.protocol = parsed.protocol
    out.hostname = window.location.hostname
    out.port = port
    out.pathname = '/vnc.html'
    out.search = '?autoconnect=true&resize=remote&path=websockify'
    return out.toString()
  } catch {
    return null
  }
}

export interface FsEntry { name: string; path: string; kind: 'dir' | 'file'; size: number; mtime?: string }
export interface FsListResponse { path: string; parent: string | null; entries: FsEntry[] }
export function listFs(path?: string) {
  return apiGet<FsListResponse>(`/api/fs/list${path ? `?path=${encodeURIComponent(path)}` : ''}`)
}

export interface ImageProfile {
  name: string
  built: boolean
  tag: string
}

export interface ImageDetail {
  name: string
  dockerfile: string
  tag: string
  built: boolean
}

export interface ImageBuildResult {
  ok: boolean
  tag: string
  output: string
}

export function listImages(): Promise<ImageProfile[]> {
  return apiGet<ImageProfile[]>('/api/images')
}

export function getDefaultDockerfile(): Promise<{ dockerfile: string }> {
  return apiGet<{ dockerfile: string }>('/api/images/default-dockerfile')
}

export function getImage(name: string): Promise<ImageDetail> {
  return apiGet<ImageDetail>(`/api/images/${encodePathSegment(name)}`)
}

export function saveImage(name: string, dockerfile: string): Promise<{ ok: boolean }> {
  return apiPut<{ ok: boolean }>(`/api/images/${encodePathSegment(name)}`, { dockerfile })
}

export function deleteImage(name: string): Promise<{ ok: boolean }> {
  return apiDelete<{ ok: boolean }>(`/api/images/${encodePathSegment(name)}`)
}

export function buildImage(name: string, force = false): Promise<ImageBuildResult> {
  return apiPost<ImageBuildResult>(`/api/images/${encodePathSegment(name)}/build`, { force })
}

export interface CoverageEntry {
  mechanism: string
  status: string
  method?: string
  limitations?: string[]
  warnings?: string[]
}

export interface Finding {
  id?: string
  ruleID?: string
  severity?: string
  confidence?: string
  title?: string
  description?: string
  firstSeen?: string
  lastSeen?: string
  affectedProcess?: string
  evidenceRefs?: string[]
  relatedEventIDs?: string[]
  suggestedNextSteps?: string[]
}

export interface ProcessRecord {
  pid: number
  ppid: number
  startID?: string
  processKey?: string
  exePath?: string
  cmdline?: string
  uid?: number
  gid?: number
  cwd?: string
  state?: string
  exeDev?: string
  exeInode?: string
  sha256?: string
  firstSeen?: string
  lastSeen?: string
}

export interface NormalizedEvent {
  eventID?: string
  seq?: number
  ts?: string
  elapsedMs?: number
  source?: string
  type?: string
  processKey?: string
  pid?: number
  payload?: any
}

export interface MonitorIntegrity {
  [key: string]: unknown
}

export interface MonitorReport {
  schemaVersion: number
  status: string
  monitor: boolean
  monitorFs: boolean
  startedAt?: string
  finishedAt?: string
  exitCode?: number
  network: any
  filesystem: any
  resources?: any
  timeline?: NormalizedEvent[] | any[]
  warnings: string[]
  coverage?: CoverageEntry[]
  findings?: Finding[]
  processes?: ProcessRecord[]
  integrity?: MonitorIntegrity
  raw?: any
}

export interface RunIndex {
  schemaVersion: number
  run_id?: string
  container_name: string
  app?: string
  monitor_dir?: string
  created_at: string
}

export async function fetchRunMonitor(id: string): Promise<MonitorReport> {
  return apiGet<MonitorReport>(`/api/runs/${encodePathSegment(id)}/monitor`)
}

export async function fetchSessionMonitor(name: string): Promise<MonitorReport> {
  return apiGet<MonitorReport>(`/api/sessions/${encodePathSegment(name)}/monitor`)
}

export function fetchRunHistory(): Promise<RunIndex[]> {
  return apiGet<RunIndex[]>('/api/runs/history')
}

export async function fetchRunBuildLog(id: string, offset: number): Promise<{ text: string; next: number; start: number; truncated: boolean; status: number }> {
  const res = await fetch(`/api/runs/${encodePathSegment(id)}/build-log?offset=${offset}`)
  const text = await res.text()
  const next = Number(res.headers.get('X-Log-Offset') ?? offset)
  const start = Number(res.headers.get('X-Log-Start') ?? 0)
  const truncated = res.headers.get('X-Log-Truncated') === '1'
  return { text, next, start, truncated, status: res.status }
}
