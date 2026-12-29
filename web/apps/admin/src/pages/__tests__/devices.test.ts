import { ApiError } from '@im/core'
import type { AdminDevice, AdminLockedUser } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import DevicesPage from '../org/DevicesPage.vue'
import { byText, click, fill, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const device = (id: string, name: string, over: Partial<AdminDevice> = {}): AdminDevice => ({
  id, user: { id: 17, display_name: name }, username: id.replace('dv', 'IT000'), platform: 'windows', ip: '10.10.3.18', client_version: '1.0.3', outdated: false, online: true, logged_in_at: '2026-12-20T00:12:00Z', current: false, ...over,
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
    expect(box()).toContain('让李娜（IT0002）的 Windows 客户端 · PC-021（10.10.3.18）立即下线？')
    expect(box()).toContain('电脑或手机丢失时请改用“清除本地数据”')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/devices/dv2/kick')).toHaveLength(0)
    await inRow('李娜', '强制下线')
    await click('.el-message-box button', '强制下线')
    expect(row('李娜').textContent).toContain('已下线')
    await inRow('刘洋', '强制下线')
    expect(box()).not.toContain('清除本地数据')
    await click('.el-message-box button', '强制下线')
    await shows('终端不存在或登录已失效')
    expect(row('刘洋').textContent).toContain('已下线')
    expect(row('刘洋').querySelectorAll('button')).toHaveLength(0)
    expect(sent('GET /admin/devices')).toHaveLength(1)
  })

  const type = async (text: string): Promise<void> => {
    const input = [...document.querySelectorAll<HTMLInputElement>('.el-message-box input')].at(-1)!
    input.value = text
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    await click('.el-message-box button', '确认清除')
  }

  it('下线以后（包括已经不在线的）仍能清除本地数据，终端不存在了才没有按钮', async () => {
    const gone = (): never => {
      throw new ApiError(404, 'not_found', '终端不存在或登录已失效')
    }
    on('POST /admin/devices/dv2/kick', () => undefined)
    on('POST /admin/devices/dv4/kick', gone)
    on('POST /admin/devices/dv2/wipe', () => ({ wipe: 'pending' }))
    on('POST /admin/devices/dv4/wipe', gone)
    await open(DevicesPage)
    for (const name of ['李娜', '陈晨']) {
      await inRow(name, '强制下线')
      await click('.el-message-box button', '强制下线')
      expect(row(name).textContent).toContain('已下线')
      expect([...row(name).querySelectorAll('button')].map((b) => b.textContent!.trim())).toEqual(['清除本地数据'])
    }
    await inRow('李娜', '清除本地数据')
    expect(box()).toContain('终端现在离线，下次连接或登录时执行')
    await type('IT0002')
    expect(row('李娜').textContent).toContain('等待终端连接后清除')
    await inRow('陈晨', '清除本地数据')
    await type('IT0004')
    expect(row('陈晨').querySelectorAll('button')).toHaveLength(0)
  })

  it('操作途中列表换过：结果按终端记，不会变回可以操作', async () => {
    const wait: Array<() => void> = []
    const later = <T>(v: T): Promise<T> => new Promise((r) => wait.push(() => r(v)))
    const refresh = (): HTMLButtonElement => [...document.querySelectorAll('button')].find((b) => b.textContent!.trim() === '刷新')! // 下面的卡片也有一个
    const list = { items: [device('dv2', '李娜', { name: 'PC-021' })], total: 1, online_devices: 1, online_users: 1 }
    on('GET /admin/devices', () => structuredClone(list))
    on('POST /admin/devices/dv2/wipe', () => later({ wipe: 'delivered' }))
    await open(DevicesPage)
    await inRow('李娜', '清除本地数据')
    await type('IT0002')
    expect(refresh().disabled).toBe(true)
    await fill('搜索终端', '李') // 换了筛选条件，整行换成新取到的
    on('GET /admin/devices', () => later(structuredClone(list)))
    await fill('搜索终端', '李娜') // 这次的旧结果比清除晚回来
    wait[0]!()
    await settle()
    wait[1]!()
    await settle()
    expect(row('李娜').textContent).toContain('清除指令已送达')
    expect(row('李娜').querySelectorAll('button')).toHaveLength(0)
    // 之后重新取的以服务端为准
    on('GET /admin/devices', () => structuredClone(list))
    refresh().click()
    await settle()
    expect(row('李娜').querySelectorAll('button')).toHaveLength(2)
  })

  it('清除本地数据：同名的人按工号区分，要输入工号；写明会删掉哪些；离线的写明什么时候执行', async () => {
    on('POST /admin/devices/dv2/wipe', () => ({ wipe: 'delivered' }))
    on('POST /admin/devices/dv4/wipe', () => ({ wipe: 'pending' }))
    await open(DevicesPage)
    await inRow('李娜', '清除本地数据')
    await click('.el-message-box button', '确认清除')
    expect(sent('POST /admin/devices/dv2/wipe')).toHaveLength(0)
    expect(row('李娜').textContent).toContain('IT0002')
    expect(box()).toContain('删除李娜（IT0002）的 Windows 客户端 · PC-021（10.10.3.18）上的全部本地数据')
    expect(box()).toContain('在这台设备上登录过的其他账号')
    expect(box()).toContain('几个人各用各的 Windows 账号的除外')
    expect(box()).toContain('另存到文件夹里的文件不会删')
    await type('李娜')
    expect(sent('POST /admin/devices/dv2/wipe')).toHaveLength(0)
    await type('IT0002')
    expect(row('李娜').textContent).toContain('清除指令已送达')
    await inRow('陈晨', '清除本地数据')
    expect(box()).toContain('终端现在离线，下次连接或登录时执行')
    await type('IT0004')
    expect(row('陈晨').textContent).toContain('等待终端连接后清除')
  })

  it('已退出登录的：不能强制下线，只能清除本地数据；确认时提醒先核对是哪一台', async () => {
    await open(DevicesPage)
    const items = [device('dv5', '孙悦', { name: 'PC-005', online: false, last_seen_at: '2026-12-19T00:12:00Z' }), device('dv6', '周敏', { online: false })]
    on('GET /admin/devices', () => ({ items: structuredClone(items), total: 2, online_devices: 156, online_users: 142 }))
    on('POST /admin/devices/dv5/wipe', () => ({ wipe: 'pending' }))
    await pick('在线状态', '已退出登录，电脑上可能还有数据')
    expect(sent('GET /admin/devices').at(-1)).toEqual({ q: undefined, platform: undefined, status: 'logged_out', page: 1, page_size: 10 })
    for (const part of ['已退出登录的终端', '最近登录']) expect(pageText()).toContain(part)
    expect(pageText()).not.toContain('142 人')
    for (const name of ['孙悦', '周敏']) {
      expect(row(name).textContent).toContain('已退出')
      expect([...row(name).querySelectorAll('button')].map((b) => b.textContent!.trim())).toEqual(['清除本地数据'])
    }
    expect(row('孙悦').textContent).toContain('已退出 · 最近 ')
    await inRow('孙悦', '清除本地数据')
    for (const part of ['请先和此人核对是哪一台（最近登录 ', '，最近在线 ', '不论是谁的，选最近登录时间最晚的那一行', '到“包括离线的”里找', '此人的统一认证登录同时作废，其他内网系统有的也会退出']) expect(box()).toContain(part)
    expect(box()).not.toContain('并让它下线')
    expect(box()).toContain('或者有人在上面登录时才执行，不论用哪个账号；用别的账号登录的，这里仍显示等待。要进原来那个 Windows 账号、用桌面端登录，用浏览器登录的不算')
    await type('IT0005')
    expect(row('孙悦').textContent).toContain('等待终端连接后清除')
    expect(row('孙悦').querySelectorAll('button')).toHaveLength(0)
    await inRow('周敏', '清除本地数据')
    expect(box()).toContain('，没有连上过）')
    await click('.el-message-box button', '取消')
    // 重新取：已下达、还没送达的仍在这里
    items[0]!.wipe = 'pending'
    await click('button', '刷新')
    expect(row('孙悦').textContent).toContain('等待终端连接后清除')
    expect(row('孙悦').querySelectorAll('button')).toHaveLength(0)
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
    expect(row('周婷').textContent).toContain('自动解锁')
    expect(row('admin').textContent).not.toContain('重置密码')
    await inRow('周婷', '立即解锁')
    expect(row('周婷').textContent).toContain('已解锁')
    expect(row('周婷').textContent).not.toContain('自动解锁')
    expect(row('孙悦').textContent).toContain('自动解锁')
    await inRow('孙悦', '重置密码')
    await shows('要收回设备的，请先到“登录与终端管控”清除本地数据，再重置。')
    await click('.el-message-box button', '重置密码')
    expect(pageText()).toContain('Ab3dEf7h')
    expect(sent('GET /admin/locked-users')).toHaveLength(1)
  })
})
