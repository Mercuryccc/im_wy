/** 统一认证：地址、登录会话、签名密钥、接入的系统。 */
import { ApiError } from '@im/core'
import type { SSOOverview, SSOSettings } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SsoPage from '../open/SsoPage.vue'
import { byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { sso } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const PUT = 'PUT /admin/sso/settings'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const keys = (): string => squash(document.querySelector('.keys dl')!.textContent)
let now: SSOOverview

beforeEach(() => {
  reset()
  now = sso()
  on('GET /admin/sso', () => now)
  on('GET /admin/sso/logins', () => ({ items: [], total: 0, rejected: 0 }))
  on(PUT, (settings: SSOSettings) => (now = { ...now, settings }).settings)
})

describe('统一认证', () => {
  it('列出地址和接入的系统', async () => {
    await open(SsoPage)
    for (const part of ['https://im.example/.well-known/openid-configuration', 'https://im.example/cas']) expect(pageText()).toContain(part)
    byText('button', '复制CAS 地址')
    const rows = [...document.querySelectorAll('.systems tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => squash(c.textContent)).join('|'))
    expect(rows).toEqual(['单单点登录测试系统|OIDC|sso-test|信息技术部、张伟|12|启用', 'CCAS 测试客户端|CAS|https://cas-test.example/login|全部人员|0|停用'])
  })

  it('改一项就保存，别人刚改的其他项不盖掉', async () => {
    await open(SsoPage)
    now = sso({ settings: { ...now.settings, idle_timeout: 3600 } })
    byText('input', '会话有效期').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '4 小时')
    expect(sent(PUT)).toEqual([{ session_ttl: 14400, idle_timeout: 3600, slo_enabled: true, workbench_login_enabled: true }])
    await shows('会话有效期已改')
    expect(byText('input', '空闲超时').closest('.el-select__wrapper')!.textContent).toContain('1 小时')
    document.querySelector<HTMLElement>('.el-switch')!.click()
    await settle()
    expect(sent(PUT)[1]).toEqual({ session_ttl: 14400, idle_timeout: 3600, slo_enabled: false, workbench_login_enabled: true })
    await shows('“单点退出”已关闭')
  })

  it('没有保存成功时显示原来的', async () => {
    on(PUT, () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(SsoPage)
    document.querySelector<HTMLElement>('.el-switch')!.click()
    await shows('服务器出错了')
    expect(document.querySelectorAll('.el-switch.is-checked')).toHaveLength(2)
  })

  it('轮换密钥先确认；旧密钥还没停用时提醒会立即删除', async () => {
    const [first, second] = [now.keys.current, { kid: 'k-20261225-01', alg: 'RS256', created_at: '2026-12-25T01:00:00Z' }]
    on('POST /admin/sso/keys/rotate', () => (now = { ...now, keys: { current: second, previous: { ...first, expires_at: '2026-12-26T01:00:00Z' } } }).keys)
    await open(SsoPage)
    expect(keys()).toContain('旧密钥无')
    await click('button', '轮换密钥')
    expect(box()).toContain('轮换后新的登录马上验签失败')
    for (const part of ['会立即从公钥列表删除', '别人刚换过']) expect(box()).not.toContain(part)
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/sso/keys/rotate')).toHaveLength(0)
    await click('button', '轮换密钥')
    await click('.el-message-box button', '轮换密钥')
    expect(keys()).toContain('当前密钥k-20261225-01')
    expect(keys()).toMatch(/旧密钥k-20261201-01.* 停用/)
    await click('.keys button', '轮换密钥')
    expect(box()).toMatch(/k-20261201-01.*会立即从公钥列表删除/)
    expect(box()).not.toContain('别人刚换过')
  })

  it('打开页面以后别人换过密钥：先取最新的再问；没有取到就不问', async () => {
    await open(SsoPage)
    now = sso({ keys: { current: { kid: 'k-20261225-01', alg: 'RS256', created_at: '2026-12-25T01:00:00Z' }, previous: { ...now.keys.current, expires_at: '2026-12-26T01:00:00Z' } } })
    await click('button', '轮换密钥')
    expect(box()).toContain('别人刚换过密钥：现在用的是 k-20261225-01')
    expect(box()).toMatch(/k-20261201-01.*会立即从公钥列表删除/)
    expect(keys()).toContain('当前密钥k-20261225-01')
    await click('.el-message-box button', '取消')
    on('GET /admin/sso', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await click('button', '轮换密钥')
    await shows('服务器出错了')
    expect(box()).toBe('')
  })

  it('没有取到时可以重新加载', async () => {
    on('GET /admin/sso', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(SsoPage)
    on('GET /admin/sso', () => now)
    await click('button', '重新加载')
    byText('button', '轮换密钥')
  })
})
