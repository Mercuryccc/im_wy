import { ApiError } from '@im/core'
import type { AdminDevice, AdminLockedUser } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import DevicesPage from '../org/DevicesPage.vue'
import { byText, click, fill, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const device = (id: string, name: string, over: Partial<AdminDevice> = {}): AdminDevice => ({
  id, user: { id: 17, display_name: name }, platform: 'windows', ip: '10.10.3.18', client_version: '1.0.3', outdated: false, online: true, logged_in_at: '2026-12-20T00:12:00Z', current: false, ...over,
})
const locked: AdminLockedUser = { user: { id: 41, display_name: '周婷' }, username: 'IT0041', source: 'import', locked_at: '2026-12-20T01:05:00Z', locked_until: '2026-12-20T01:20:00Z', ip: '10.10.4.61', failed_count: 5 }

const row = (text: string): HTMLElement => [...document.querySelectorAll<HTMLElement>('.el-table__row')].find((r) => r.textContent!.includes(text))!
const inRow = async (text: string, button: string): Promise<void> => {
  ;[...row(text).querySelectorAll('button')].find((b) => b.textContent!.trim() === button)!.click()
  await settle()
}
const pick = async (label: string, option: string): Promise<void> => {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}
const box = (): string => [...document.querySelectorAll('.el-message-box')].at(-1)!.textContent!

describe('登录与终端管控', () => {
  beforeEach(() => {
    reset()
    const items = [
      device('dv1', '王强', { platform: 'web', name: 'Edge', current: true }),
      device('dv2', '李娜', { name: 'PC-021', outdated: true, client_version: '1.0.2' }),
      device('dv3', '刘洋', { platform: 'web', name: 'Chrome' }),
      device('dv4', '陈晨', { platform: 'android', online: false }),
    ]
    on('GET /admin/devices', () => ({ items: structuredClone(items), total: 4, online_devices: 156, online_users: 142 }))
    on('GET /admin/locked-users', () => ({ items: [locked] }))
  })

  it('终端列表：自己的终端不能操作，浏览器只能强制下线，默认只看在线的', async () => {
    await open(DevicesPage)
    for (const part of ['156 个 · 142 人', '当前登录的终端', 'Windows 客户端 · PC-021', '旧版本', '浏览器 · Chrome']) expect(pageText()).toContain(part)
    expect(row('王强').querySelectorAll('button')).toHaveLength(0)
    expect(row('刘洋').textContent).not.toContain('清除本地数据')
    await pick('在线状态', '包括离线的')
    await fill('搜索终端', ' 10.10 ')
    expect(sent('GET /admin/devices')).toEqual([
      { q: undefined, platform: undefined, status: 'online', page: 1, page_size: 10 },
      { q: undefined, platform: undefined, status: 'all', page: 1, page_size: 10 },
      { q: '10.10', platform: undefined, status: 'all', page: 1, page_size: 10 },
    ])
    expect(pageText()).toContain('在线 156 个 · 142 人')
  })

  it('强制下线：先确认；做完在原来的行上写结果，不重新取列表；已经不在线的也不再给按钮', async () => {
    on('POST /admin/devices/dv2/kick', () => undefined)
    on('POST /admin/devices/dv3/kick', () => {
      throw new ApiError(404, 'not_found', '终端不存在或登录已失效')
    })
    await open(DevicesPage)
    await inRow('李娜', '强制下线')
    expect(box()).toContain('让李娜的 Windows 客户端 · PC-021（10.10.3.18）立即下线？')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/devices/dv2/kick')).toHaveLength(0)
    await inRow('李娜', '强制下线')
    await click('.el-message-box button', '强制下线')
    expect(row('李娜').textContent).toContain('已下线')
    await inRow('刘洋', '强制下线')
    await click('.el-message-box button', '强制下线')
    await shows('终端不存在或登录已失效')
    expect(row('刘洋').textContent).toContain('已下线')
    expect(sent('GET /admin/devices')).toHaveLength(1)
  })

  it('清除本地数据：要输入姓名；离线的写明下次连接时执行', async () => {
    on('POST /admin/devices/dv2/wipe', () => ({ wipe: 'delivered' }))
    on('POST /admin/devices/dv4/wipe', () => ({ wipe: 'pending' }))
    await open(DevicesPage)
    await inRow('李娜', '清除本地数据')
    await click('.el-message-box button', '确认清除')
    expect(sent('POST /admin/devices/dv2/wipe')).toHaveLength(0)
    const type = async (name: string): Promise<void> => {
      const input = [...document.querySelectorAll<HTMLInputElement>('.el-message-box input')].at(-1)!
      input.value = name
      input.dispatchEvent(new Event('input', { bubbles: true }))
      await settle()
      await click('.el-message-box button', '确认清除')
    }
    await type('李娜')
    expect(row('李娜').textContent).toContain('清除指令已送达')
    await inRow('陈晨', '清除本地数据')
    expect(box()).toContain('终端现在离线，下次连接时执行')
    await type('陈晨')
    expect(row('陈晨').textContent).toContain('等待终端连接后清除')
  })

  it('终端、锁定账号没取到：说清楚，不当成没有', async () => {
    const down = (): never => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    }
    on('GET /admin/devices', down)
    on('GET /admin/locked-users', down)
    await open(DevicesPage)
    for (const part of ['终端没有取到', '已锁定的账号没有取到']) expect(pageText()).toContain(part)
    expect(pageText()).not.toContain('没有锁定的账号')
  })

  it('已锁定账号：解锁后留在原处；重置密码先确认，密码显示一次；内置管理员不能重置', async () => {
    const admin = { ...locked, user: { id: 1, display_name: '系统管理员' }, username: 'admin', source: 'builtin' }
    on('GET /admin/locked-users', () => ({ items: [locked, admin, { ...locked, user: { id: 42, display_name: '孙悦' } }] }))
    on('POST /admin/users/41/unlock', () => undefined)
    on('POST /admin/users/42/reset-password', () => ({ initial_password: 'Ab3dEf7h', must_change_password: true }))
    await open(DevicesPage)
    expect(row('周婷').textContent).toContain('连续 5 次输错')
    expect(row('admin').textContent).not.toContain('重置密码')
    await inRow('周婷', '立即解锁')
    expect(row('周婷').textContent).toContain('已解锁')
    await inRow('孙悦', '重置密码')
    await click('.el-message-box button', '重置密码')
    expect(pageText()).toContain('Ab3dEf7h')
    expect(sent('GET /admin/locked-users')).toHaveLength(1)
  })
})
