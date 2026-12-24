/** 应用与机器人 · 登记新应用、轮换凭证（只显示一次）、图标。 */
import { ApiError } from '@im/core'
import type { OpenApp } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AppsPage from '../open/AppsPage.vue'
import { DEPTS, byText, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { app, robots } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

let apps: OpenApp[]
const once = (): string => [...document.querySelectorAll('.once')].filter(visible).map((d) => d.textContent!.replace(/\s+/g, ' ')).join('')
const title = (): string => document.querySelector('.panel .name h2')!.textContent!

beforeEach(() => {
  reset()
  apps = [app({ id: 7, name: '备份脚本', contact: '信息技术部 张伟' })]
  on('GET /admin/apps', () => ({ items: apps }))
  on('GET /admin/apps/7', () => apps[0])
  on('GET /admin/depts', () => ({ items: DEPTS }))
  robots()
})

describe('登记新应用', () => {
  const start = async (): Promise<void> => {
    await open(AppsPage)
    await click('button', '登记新应用')
  }

  it('填好以后登记，凭证只显示一次，列表里选中它', async () => {
    on('POST /admin/apps', () => ({ app: app({ id: 9, app_id: 'inspect', name: '巡检脚本' }), app_secret: 'sk_new-secret-9' }))
    await start()
    await click('button', '登记')
    for (const part of ['请填写名称', '至少选一项']) await shows(part)
    await fill('例如 巡检脚本', '巡检脚本')
    await fill('可不填，由系统生成；登记后不能改', 'Inspect')
    await click('.create-app .el-checkbox', '发消息（通知和卡片消息）')
    await click('button', '登记')
    for (const part of ['3–32 个小写字母', '请选择部门或人员', '调用开放接口的应用必须限定来源 IP']) await shows(part)
    expect(sent('POST /admin/apps')).toHaveLength(0)
    await fill('可不填，由系统生成；登记后不能改', 'inspect')
    await click('.create-app button', '全部人员')
    await fill('IP 白名单', '10.10.2.0/24')
    await click('button', '登记')
    expect(sent('POST /admin/apps')).toEqual([{
      app_id: 'inspect', name: '巡检脚本', contact: '', desc: '', scopes: ['msg:send'], group_ids: [], visible_scope: { all: true, dept_ids: [], user_ids: [] },
      ip_allowlist: ['10.10.2.0/24'], sso_protocol: '', oidc_public_client: false, redirect_uris: [], logout_url: '', home_url: '',
    }])
    expect(once()).toContain('新 Secret 只显示这一次，关闭后不能再查看')
    expect(once()).toContain('sk_new-secret-9')
    expect(title()).toBe('巡检脚本')
    await click('button', '已保存，关闭')
    await vi.waitFor(() => expect(pageText()).not.toContain('sk_new-secret-9'))
  })

  it('AppID 用过了、名称重名：写在那一项下面，填的内容都还在', async () => {
    let code = 'app_id_taken'
    on('POST /admin/apps', () => {
      throw new ApiError(409, code, '已经有叫“巡检脚本”的应用')
    })
    await start()
    await fill('例如 巡检脚本', '巡检脚本')
    await fill('可不填，由系统生成；登记后不能改', 'inspect')
    await click('.create-app .el-checkbox', '上传文件')
    await fill('IP 白名单', '10.10.2.7')
    await click('button', '登记')
    await shows('已经有应用用了这个 AppID，换一个')
    code = 'conflict'
    await click('button', '登记')
    await shows('已经有叫“巡检脚本”的应用')
    expect(sent('POST /admin/apps')).toHaveLength(2)
    expect(once()).toBe('')
  })
})

describe('轮换凭证和图标', () => {
  it('先确认，再显示一次新凭证；上次换下来的还没失效时另外提醒', async () => {
    on('POST /admin/apps/7/rotate-secret', () => ({ app_secret: 'sk_rotated-1f2e', old_secret_expires_at: '2026-12-26T01:00:00Z' }))
    await open(AppsPage)
    await click('.panel button', '轮换凭证')
    expect(document.querySelector('.el-message-box')!.textContent).not.toContain('上次换下来的')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/apps/7/rotate-secret')).toHaveLength(0)
    await click('.panel button', '轮换凭证')
    await click('.el-message-box button', '轮换凭证')
    expect(once()).toContain('sk_rotated-1f2e')
    expect(once()).toContain('旧凭证 24 小时后失效，请通知信息技术部 张伟尽快更换')
    expect(document.querySelector('.panel dl')!.textContent).toContain('••••1f2e')
    expect(document.querySelector('.panel .old')!.textContent).toContain('失效，请提醒对接方尽快更换')
    await click('button', '已保存，关闭')
  })

  it('别人刚换过：确认框按最新的提醒；没有取到最新的就不问', async () => {
    await open(AppsPage)
    apps = [{ ...apps[0]!, name: '备份脚本二', old_secret_expires_at: '2026-12-26T01:00:00Z' }]
    await click('.panel button', '轮换凭证')
    expect(pageText()).toContain('为“备份脚本二”生成新的 Secret？')
    expect(pageText()).toContain('上次换下来的旧 Secret')
    await click('.el-message-box button', '取消')
    on('GET /admin/apps/7', () => {
      throw new ApiError(404, 'not_found', '应用不存在')
    })
    const before = sent('GET /admin/apps').length
    await click('.panel button', '轮换凭证')
    await shows('应用不存在')
    expect([...document.querySelectorAll('.el-message-box')].filter(visible)).toHaveLength(0)
    expect(sent('GET /admin/apps')).toHaveLength(before + 1)
  })

  it('图标：不是图片、太大的不上传；上传、去掉以后列表跟着变', async () => {
    on('DELETE /admin/apps/7/icon', () => undefined)
    await open(AppsPage)
    const choose = async (file: File): Promise<void> => {
      const input = document.querySelector<HTMLInputElement>('[aria-label="选择图标文件"]')!
      Object.defineProperty(input, 'files', { value: [file], configurable: true })
      input.dispatchEvent(new Event('change'))
      await settle()
    }
    await choose(new File(['x'], 'a.svg', { type: 'image/svg+xml' }))
    await choose(new File([new Uint8Array(256 * 1024 + 1)], 'a.png', { type: 'image/png' }))
    expect(sent('PUT /admin/apps/7/icon')).toHaveLength(0)
    on('PUT /admin/apps/7/icon', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { body: 'invalid_image' } })
    })
    await choose(new File(['x'], 'a.png', { type: 'image/png' }))
    await shows('不是能识别的 PNG 或 JPEG 图片')
    on('PUT /admin/apps/7/icon', () => ({ icon_url: '/api/v1/apps/7/icon?v=1' }))
    await choose(new File(['x'], 'a.png', { type: 'image/png' }))
    expect(sent('PUT /admin/apps/7/icon')).toHaveLength(2)
    expect(document.querySelector('.list img')!.getAttribute('src')).toBe('/api/v1/apps/7/icon?v=1')
    await click('.panel button', '去掉图标')
    expect(document.querySelector('.list img')).toBeNull()
    byText('.panel button', '上传图标')
  })
})
