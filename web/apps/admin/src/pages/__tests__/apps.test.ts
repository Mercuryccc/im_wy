/** 应用与机器人 · 应用列表和详情：能力标签、选中、停用要确认、启用。 */
import { ApiError } from '@im/core'
import type { OpenApp } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AppsPage from '../open/AppsPage.vue'
import { byText, click, open, reset, settle } from './fake'
import { on, sent } from './fake-client'
import { app } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const text = (sel: string): string => document.querySelector(sel)?.textContent?.replace(/\s+/g, ' ').trim() ?? ''
const cells = (): string[] => [...document.querySelectorAll('.list tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => c.textContent?.trim()).join('|'))
let apps: OpenApp[]

beforeEach(() => {
  reset()
  apps = [
    app({ id: 5, name: '单点登录测试系统', app_id: 'sso-test', scopes: ['sso:login'], secret_last4: '3e9a', contact: '信息技术部' }),
    app({ id: 7, name: '备份脚本', scopes: ['msg:send', 'file:upload'] }),
    app({ id: 8, name: '通讯录导出', scopes: ['contact:read'], status: 'disabled', icon_url: '/api/v1/apps/8/icon?v=2' }),
  ]
  on('GET /admin/apps', () => ({ items: apps }))
})

describe('应用列表和详情', () => {
  it('列出能力和状态，默认打开第一个，点一行换成它', async () => {
    await open(AppsPage)
    expect(text('.list h2')).toBe('已登记应用3 个，2 个启用')
    expect(cells()).toEqual(['单单点登录测试系统|单点登录|启用|—', '备备份脚本|发消息传文件|启用|—', '通讯录导出|读通讯录|停用|—'])
    expect(document.querySelector('.list img')?.getAttribute('src')).toBe('/api/v1/apps/8/icon?v=2')
    expect(text('.panel .name')).toBe('单点登录测试系统登记人 王强 · 对接方 信息技术部')
    expect(text('.panel dl')).toContain('sso-test')
    expect(text('.panel dl')).toContain('••••••••••••3e9a')
    await click('.list button', '备备份脚本')
    expect(text('.panel .name h2')).toBe('备份脚本')
    expect(document.querySelectorAll('tr.is-current')).toHaveLength(1)
    expect(text('tr.is-current')).toContain('备份脚本')
  })

  it('停用要先确认，启用不用', async () => {
    on('POST /admin/apps/5/disable', () => ({ ...apps[0], status: 'disabled' }))
    on('POST /admin/apps/5/enable', () => apps[0])
    await open(AppsPage)
    await click('.panel button', '停用应用')
    expect(document.querySelector('.el-message-box')?.textContent).toContain('“单点登录测试系统”不能再调用开放接口和单点登录')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/apps/5/disable')).toHaveLength(0)
    await click('.panel button', '停用应用')
    await click('.el-message-box button', '停用应用')
    expect(sent('POST /admin/apps/5/disable')).toHaveLength(1)
    expect(text('.list h2')).toBe('已登记应用3 个，1 个启用')
    await click('.panel button', '启用应用')
    expect(sent('POST /admin/apps/5/enable')).toHaveLength(1)
    byText('.panel button', '停用应用')
  })

  it('没有取到时说明，停用出错时重新取', async () => {
    on('GET /admin/apps', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(AppsPage)
    expect(text('.list')).toContain('没有取到应用')
    expect(document.querySelector('.panel')).toBeNull()

    on('GET /admin/apps', () => ({ items: apps }))
    on('POST /admin/apps/5/disable', () => {
      throw new ApiError(404, 'not_found', '应用不存在')
    })
    await open(AppsPage)
    const before = sent('GET /admin/apps').length
    await click('.panel button', '停用应用')
    await click('.el-message-box button', '停用应用')
    await settle()
    expect(sent('GET /admin/apps')).toHaveLength(before + 1)
  })
})
