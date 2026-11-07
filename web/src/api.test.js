import { describe, expect, it, vi } from 'vitest'
import {
  ApiError,
  isTerminalEvent,
  parseEventFrame,
  runEventLoop,
  streamRunEvents,
} from './api.js'

function sseResponse(frames) {
  const encoder = new TextEncoder()
  const stream = new ReadableStream({
    start(controller) {
      for (const frame of frames) controller.enqueue(encoder.encode(frame))
      controller.close()
    },
  })
  return { ok: true, status: 200, body: stream, json: async () => ({}) }
}

describe('parseEventFrame', () => {
  it('解析 id、event 与 data', () => {
    const event = parseEventFrame('id: 3\nevent: run.succeeded\ndata: {"ok":true}')
    expect(event).toEqual({ id: 3, type: 'run.succeeded', data: '{"ok":true}' })
  })

  it('忽略心跳注释行', () => {
    expect(parseEventFrame(': ping')).toBeNull()
  })

  it('容忍 CRLF 换行', () => {
    const event = parseEventFrame('id: 2\r\nevent: run.started\r\n')
    expect(event).toEqual({ id: 2, type: 'run.started', data: '' })
  })

  it('非法 id 保持 null', () => {
    const event = parseEventFrame('id: abc\nevent: change.state')
    expect(event).toEqual({ id: null, type: 'change.state', data: '' })
  })
})

describe('isTerminalEvent', () => {
  it('识别四类终态事件', () => {
    expect(isTerminalEvent('run.succeeded')).toBe(true)
    expect(isTerminalEvent('run.failed')).toBe(true)
    expect(isTerminalEvent('run.rejected')).toBe(true)
    expect(isTerminalEvent('run.cancelled')).toBe(true)
    expect(isTerminalEvent('run.started')).toBe(false)
    expect(isTerminalEvent('approval.required')).toBe(false)
  })
})

describe('streamRunEvents', () => {
  it('逐帧产出事件并携带 API Key 请求头', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      sseResponse([
        'id: 1\nevent: run.created\n\n',
        ': ping\n\n',
        'id: 2\nevent: run.succeeded\ndata: {"answer":"ok"}\n\n',
      ]),
    )
    vi.stubGlobal('fetch', fetchMock)
    const events = []
    for await (const event of streamRunEvents({ baseUrl: '', apiKey: 'secret-key' }, 'run-1', 0)) {
      events.push(event)
    }
    expect(events).toHaveLength(2)
    expect(events[1]).toEqual({ id: 2, type: 'run.succeeded', data: '{"answer":"ok"}' })
    const [url, options] = fetchMock.mock.calls[0]
    expect(url).toBe('/api/runs/run-1/events?after=0')
    expect(url).not.toContain('secret-key')
    expect(options.headers['X-API-Key']).toBe('secret-key')
    vi.unstubAllGlobals()
  })

  it('非 2xx 响应抛出稳定 ApiError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: false,
        status: 401,
        json: async () => ({ error: 'unauthenticated' }),
      }),
    )
    const iterator = streamRunEvents({ baseUrl: '', apiKey: 'k' }, 'run-1', 0)
    await expect(iterator.next()).rejects.toBeInstanceOf(ApiError)
    vi.unstubAllGlobals()
  })
})

describe('runEventLoop', () => {
  it('断流后用最后的 id 重连重放，直到终态事件', async () => {
    const calls = []
    let round = 0
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(async (url) => {
        calls.push(String(url))
        round += 1
        if (round === 1) {
          return sseResponse(['id: 1\nevent: run.created\n\n'])
        }
        return sseResponse(['id: 2\nevent: approval.required\n\n', 'id: 3\nevent: run.succeeded\n\n'])
      }),
    )
    const statuses = []
    const events = []
    await runEventLoop(
      { baseUrl: '', apiKey: 'k' },
      'run-1',
      {
        onEvent: (event) => events.push(event),
        onStatus: (status) => statuses.push(status),
      },
      { sleep: async () => {} },
    )
    expect(events.map((event) => event.type)).toEqual([
      'run.created',
      'approval.required',
      'run.succeeded',
    ])
    expect(statuses[statuses.length - 1]).toBe('closed')
    expect(calls).toEqual(['/api/runs/run-1/events?after=0', '/api/runs/run-1/events?after=1'])
    vi.unstubAllGlobals()
  })

  it('请求失败时按退避重试', async () => {
    let round = 0
    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation(async () => {
        round += 1
        if (round === 1) {
          return { ok: false, status: 503, json: async () => ({ error: 'internal' }) }
        }
        return sseResponse(['id: 1\nevent: run.failed\n\n'])
      }),
    )
    const backoffCalls = []
    await runEventLoop(
      { baseUrl: '', apiKey: 'k' },
      'run-1',
      { onEvent: () => {} },
      {
        sleep: async () => {},
        backoff: (attempt) => {
          backoffCalls.push(attempt)
          return 1
        },
      },
    )
    expect(backoffCalls).toEqual([1])
    vi.unstubAllGlobals()
  })
})
