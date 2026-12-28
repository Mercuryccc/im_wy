/** 统一认证 · 最近登录：今天的几条、全部记录按条件查。 */
import { ApiError } from '@im/core'
import type { SSOLoginRecord } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import OplogPage from '../oplog/OplogPage.vue'
import SsoPage from '../open/SsoPage.vue'
import { PERIODS, rangeOf } from '../open/results'
import { byText, click, open, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'
import { login, sso } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const LOGINS = 'GET /admin/sso/logins'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const recent = (): string[] => [...document.querySelectorAll('.recent li')].map((l) => squash([...l.children].map((c) => c.textContent).join('|')))
let items: SSOLoginRecord[]

beforeEach(() => {
  reset()
  items = [
    login(),
    login({ id: 402, user: undefined, username: 'IT0099', app: { id: 6, name: 'CAS 测试客户端' }, protocol: 'cas', result: 'wrong_password' }),
    login({ id: 403, event: 'logout_notify', method: undefined, result: 'notify_retrying', ip: '' }),
    login({ id: 404, app: undefined, protocol: undefined, event: 'logout', method: undefined }),
    login({ id: 405, method: 'session', result: 'wrong_account' }),
  ]
  on('GET /admin/sso', () => sso())
  on(LOGINS, () => ({ items, total: 15, rejected: 2 }))
})

describe('最近登录', () => {
  it('列出今天最近的几条：工号不存在的写输入的工号，退出和通知写明', async () => {
    await open(SsoPage)
    const { from } = rangeOf(PERIODS[0]!)
    expect(sent(LOGINS)).toEqual([{ from, limit: 5 }])
    expect(squash(document.querySelector('.recent h2')!.textContent)).toBe('最近登录今天登录 15 次，2 次未成功')
    expect(recent().map((r) => r.replace(/^\d\d:20\|/, ''))).toEqual([
      '李李娜|单点登录测试系统 · OIDC|成功',
      'IT0099|CAS 测试客户端 · CAS|密码错误',
      '李李娜|单点登录测试系统 · 单点退出通知|通知失败，重试中',
      '李李娜|单点退出|成功',
      '李李娜|单点登录测试系统 · OIDC|不是接入系统指定的账号',
    ])
  })

  it('没有记录、没有取到各有说明', async () => {
    on(LOGINS, () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(SsoPage)
    expect(recent()).toHaveLength(1)
    await shows('登录记录没有取到')
    on(LOGINS, () => ({ items: [], total: 0, rejected: 0 }))
    await click('.recent button', '重新加载')
    await shows('今天还没有人单点登录')
  })

  it('全部记录：按系统、结果、日期查，写明登录方式和来源', async () => {
    await open(SsoPage)
    await click('.recent button', '全部记录')
    expect(squash(document.querySelector('.logins .bar')!.textContent)).toContain('（含退出和退出通知）')
    const row = [...document.querySelectorAll('.logins tbody tr')][4]!
    expect([...row.querySelectorAll('td')].slice(1).map((c) => squash(c.textContent))).toEqual(['李李娜', '单点登录测试系统 · OIDC', '已有会话', '10.10.3.21', '不是接入系统指定的账号'])
    byText('.logins input', '应用').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', 'CAS 测试客户端')
    const { from } = rangeOf(PERIODS[0]!)
    expect(sent(LOGINS).slice(1)).toEqual([{ from, limit: 20 }, { app_id: 6, from, limit: 20 }])
  })

  it('“操作日志”打开时已经选好统一认证的操作', async () => {
    await open(SsoPage)
    expect(document.querySelector('.recent footer a')).not.toBeNull()
    on('GET /audit/actions', () => ({ items: [{ action: 'sso.login', module: '统一认证', label: '单点登录' }] }))
    on('GET /audit/chain', () => ({ state: 'unknown', latest_id: 0, latest_hash: '', pruned_before_id: 0, latest_anchor: null, anchor_unreadable: false, running: null, history: [] }))
    on('GET /audit/logs', () => ({ items: [] }))
    await open(OplogPage, { action: 'sso.' })
    expect(sent('GET /audit/logs')[0]).toMatchObject({ action_prefix: 'sso.' })
    expect(byText('input', '操作').closest('.el-select__wrapper')!.textContent).toContain('统一认证：全部')
  })
})
