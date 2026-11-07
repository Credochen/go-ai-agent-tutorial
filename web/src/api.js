// API 客户端：API Key 只在内存中传递，通过请求头发送，
// 绝不进入 URL 查询串、localStorage 或 sessionStorage。

export class ApiError extends Error {
  constructor(status, code) {
    super(code || 'unknown')
    this.name = 'ApiError'
    this.status = status
    this.code = code || 'unknown'
  }
}

async function parseErrorResponse(response) {
  let code = 'unknown'
  try {
    const body = await response.json()
    if (body && typeof body.error === 'string') code = body.error
  } catch {
    // 响应不是 JSON 时保持 unknown，不向前端泄露原始错误文本。
  }
  return new ApiError(response.status, code)
}

async function requestJson(config, path, options = {}) {
  const headers = { 'X-API-Key': config.apiKey, Accept: 'application/json' }
  if (options.body !== undefined) headers['Content-Type'] = 'application/json'
  if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey
  const response = await fetch(config.baseUrl + path, { ...options, headers })
  if (!response.ok) throw await parseErrorResponse(response)
  return response.json()
}

export function createRun(config, { kind, input, idempotencyKey }) {
  return requestJson(config, '/api/runs', {
    method: 'POST',
    body: JSON.stringify({ kind, input }),
    idempotencyKey,
  })
}

export function getRun(config, runId) {
  return requestJson(config, `/api/runs/${encodeURIComponent(runId)}`)
}

export function decideApproval(config, approvalId, { approved, expectedVersion }) {
  return requestJson(config, `/api/approvals/${encodeURIComponent(approvalId)}/decision`, {
    method: 'POST',
    body: JSON.stringify({ approved, expected_version: expectedVersion }),
  })
}

export async function listTools(config) {
  const payload = await requestJson(config, '/api/tools')
  return Array.isArray(payload.tools) ? payload.tools : []
}

// parseEventFrame 解析一帧 SSE（以空行分隔的文本块）。
// 支持 `id:`、`event:`、`data:` 行与 `: ping` 心跳注释。
export function parseEventFrame(frame) {
  let id = null
  let type = null
  let data = ''
  for (const rawLine of frame.split('\n')) {
    const line = rawLine.replace(/\r$/, '')
    if (line.startsWith('id:')) {
      const value = Number(line.slice(3).trim())
      if (Number.isFinite(value)) id = value
    } else if (line.startsWith('event:')) {
      type = line.slice(6).trim()
    } else if (line.startsWith('data:')) {
      data += line.slice(5).trim()
    }
    // 以 ":" 开头的注释行（心跳）直接忽略。
  }
  if (id === null && type === null && data === '') return null
  return { id, type, data }
}

// streamRunEvents 用带 Header 的 fetch 读取 SSE 并逐帧产出事件。
// after 为持久化序号，服务端会从该序号之后重放。
export async function* streamRunEvents(config, runId, after, signal) {
  const path = `/api/runs/${encodeURIComponent(runId)}/events?after=${encodeURIComponent(after)}`
  const response = await fetch(config.baseUrl + path, {
    headers: { 'X-API-Key': config.apiKey, Accept: 'text/event-stream' },
    signal,
  })
  if (!response.ok) throw await parseErrorResponse(response)
  if (!response.body) return
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      let separator = buffer.indexOf('\n\n')
      while (separator !== -1) {
        const frame = buffer.slice(0, separator)
        buffer = buffer.slice(separator + 2)
        const event = parseEventFrame(frame)
        if (event) yield event
        separator = buffer.indexOf('\n\n')
      }
    }
    if (buffer.trim() !== '') {
      const event = parseEventFrame(buffer)
      if (event) yield event
    }
  } finally {
    reader.releaseLock?.()
  }
}

export const TERMINAL_EVENTS = ['run.succeeded', 'run.failed', 'run.rejected', 'run.cancelled']

export function isTerminalEvent(type) {
  return TERMINAL_EVENTS.includes(type)
}

const DEFAULT_BACKOFF_MS = [500, 1000, 2000, 4000, 8000]

export function defaultBackoff(attempt) {
  return DEFAULT_BACKOFF_MS[Math.min(attempt, DEFAULT_BACKOFF_MS.length - 1)]
}

const sleep = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds))

// runEventLoop 消费一个 Run 的 SSE 事件流，流意外中断且未到终态时
// 按 Last-Event-ID 语义自动重连重放。onStatus 汇报连接状态。
export async function runEventLoop(config, runId, handlers, options = {}) {
  const backoff = options.backoff || defaultBackoff
  const wait = options.sleep || sleep
  const signal = options.signal
  let after = options.after ?? 0
  let attempt = 0
  for (;;) {
    if (signal?.aborted) return
    try {
      handlers.onStatus?.('live')
      for await (const event of streamRunEvents(config, runId, after, signal)) {
        if (signal?.aborted) return
        if (event.id !== null && event.id > after) after = event.id
        handlers.onEvent?.(event)
        if (isTerminalEvent(event.type)) {
          handlers.onStatus?.('closed')
          return
        }
      }
      if (signal?.aborted) return
      // 流正常结束但未见终态事件（服务端关闭或网络中断），重连重放。
    } catch (error) {
      if (signal?.aborted) return
      if (error?.name === 'AbortError') return
    }
    attempt += 1
    handlers.onStatus?.('reconnecting')
    await wait(backoff(attempt))
  }
}
