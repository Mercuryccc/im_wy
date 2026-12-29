import { describe, expect, it } from 'vitest'
import { DEFAULT_PASSWORD_POLICY, passwordRules } from './password'
import type { FetchLike } from './rest'
import { probeServer, serverStateText } from './server-status'

const answer = (status: number, body: string): FetchLike => async () => new Response(body, { status })

describe('登录前的服务器状态', () => {
  it('按 /readyz 的应答判断', async () => {
    expect(await probeServer('/readyz', answer(200, '{"status":"ready"}'))).toBe('ready')
    expect(await probeServer('/readyz', answer(503, '{"status":"not_ready"}'))).toBe('unready')
    expect(await probeServer('/readyz', answer(502, '<html>'))).toBe('unready')
  })

  it('应答不是就绪检查的（代理返回了网页）：不说正常', async () => {
    expect(await probeServer('/readyz', answer(200, '<!DOCTYPE html>'))).toBe('unknown')
    expect(await probeServer('/readyz', answer(404, ''))).toBe('unknown')
  })

  it('连不上和超时都算连不上', async () => {
    expect(await probeServer('/readyz', async () => Promise.reject(new TypeError('failed')))).toBe('down')
    const hang: FetchLike = (_, init) => new Promise((_ok, fail) => init?.signal?.addEventListener('abort', () => fail(new Error('abort'))))
    expect(await probeServer('/readyz', hang, 10)).toBe('down')
  })

  it('文字带服务器名；没有服务器名时不写', () => {
    expect(serverStateText('ready', 'im.example')).toBe('内网连接正常 · 服务器 im.example')
    expect(serverStateText('ready', '')).toBe('内网连接正常')
    expect(serverStateText('down', 'im.example')).toBe('连不上服务器 im.example')
    // 只停了 Redis 或 RabbitMQ 也是没有就绪，登录和聊天照常：不能说“不能用”
    expect(serverStateText('unready', 'im.example')).toBe('服务器状态不正常，有的功能可能用不了 · 服务器 im.example')
    expect(serverStateText('unknown', 'im.example')).toBe('服务器 im.example')
  })
})

describe('密码要求', () => {
  const ok = (password: string, username = 'IT0040') =>
    passwordRules(DEFAULT_PASSWORD_POLICY, password, username).filter((r) => r.ok).map((r) => r.text)

  it('逐条标出满足没有', () => {
    expect(ok('')).toEqual([])
    expect(ok('abc')).toEqual(['不能与工号相同'])
    expect(ok('Abcdefg1')).toEqual(['8 位以上', '含大小写字母', '含数字', '不能与工号相同'])
    expect(ok('it0040')).toEqual(['含数字'])
  })

  it('按管理员设置的类数检查', () => {
    const policy = { min_length: 6, rules: ['char_classes'], min_char_classes: 3 }
    expect(passwordRules(policy, 'abc123', '')).toEqual([
      { text: '6 位以上', ok: true },
      { text: '大写、小写、数字、符号至少 3 类', ok: false },
    ])
    expect(passwordRules(policy, 'abc12!', '')[1]!.ok).toBe(true)
  })
})
