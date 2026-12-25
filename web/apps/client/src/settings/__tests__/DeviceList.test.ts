/** 个人设置 · 登录设备：列表、说明按接口返回的写；下线要先确认，只有成功了才改成“已下线”。 */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import type { AuthDevice, AuthDeviceListResponse } from '@im/protocol'
import { track } from '../../test/support'
import { limitText } from '../devices'

const h = vi.hoisted(() => ({ list: vi.fn(), logout: vi.fn(), logoutOthers: vi.fn(), toast: vi.fn(), toastError: vi.fn() }))
vi.mock('../../client', () => ({ im: { devices: { list: h.list, logout: h.logout, logoutOthers: h.logoutOthers } } }))
vi.mock('../../im/notify', () => ({ toast: h.toast, toastError: h.toastError }))
const { default: DeviceList } = await import('../DeviceList.vue')

const day = 86_400_000
const device = (id: string, platform: string, more: Partial<AuthDevice> = {}): AuthDevice => ({ id, platform, ip: '10.10.3.21', logged_in_at: new Date().toISOString(), last_seen_at: null, online: true, current: false, ...more }) as AuthDevice
const reply = (items: AuthDevice[], max = 1): AuthDeviceListResponse => ({ items, limits: ['windows', 'web', 'mobile'].map((c) => ({ class: c, max })), on_exceed: 'kick_oldest' })
const mine = device('dv_1', 'windows', { name: 'IT-WQ-PC', current: true })
const edge = device('dv_2', 'web', { name: 'Edge', ip: '10.10.5.17', logged_in_at: new Date(Date.now() - day).toISOString(), online: false })
const phone = device('dv_3', 'harmony', { name: '示例手机' })

async function open() {
  const w = track(mount(DeviceList, { attachTo: document.body }))
  await flushPromises()
  const rows = () => w.findAll('.dev').map((r) => r.text().replace(/\d\d:\d\d/, 'HH:MM').replace(/\s+下线$/, '下线'))
  const click = async (text: string, scope = '') => {
    await w.findAll(`${scope} button`).find((b) => b.text() === text)!.trigger('click')
    await flushPromises()
  }
  return { w, rows, click }
}

beforeEach(() => {
  vi.clearAllMocks()
  h.list.mockResolvedValue(reply([mine, edge]))
  h.logout.mockResolvedValue(undefined)
  h.logoutOthers.mockResolvedValue(undefined)
})

it('本机标“当前设备”，不给下线；没登录的类别写“未登录”；安卓和鸿蒙算一类', async () => {
  const { w, rows } = await open()
  expect(rows()).toEqual([
    'Windows 桌面端 · 本机IT-WQ-PC · 10.10.3.21 · 今天 HH:MM 登录当前设备',
    '浏览器 · Edge10.10.5.17 · 昨天 HH:MM 登录 · 不在线下线',
    '手机 App未登录',
  ])
  expect(w.get('.dvc').text()).toBe('每类设备只能登录一台，新设备登录会让同类的旧设备下线。')
  h.list.mockResolvedValue(reply([mine, phone]))
  expect((await open()).rows().slice(1)).toEqual(['鸿蒙 App示例手机 · 10.10.3.21 · 今天 HH:MM 登录 · 在线下线', '浏览器未登录'])
})

it('下线一台：先确认，取消不发请求；成功后原位写明，不再给下线', async () => {
  const { rows, click } = await open()
  await click('下线', '.dev')
  await click('取消')
  expect(h.logout).not.toHaveBeenCalled()
  await click('下线', '.dev')
  await click('下线', '.mdl')
  expect(h.logout.mock.calls).toEqual([['dv_2']])
  expect(rows()[1]).toBe('浏览器 · Edge10.10.5.17 · 刚刚被你下线已下线')
  expect(h.toast).toHaveBeenCalledWith('已让其他设备下线：浏览器 · Edge', 'ok')
  expect(document.querySelector('.mdl, .dvb button')).toBeNull() // 没有别的设备了
})

it('没有下线成功：照旧显示，能再试；它已经自己退出了就重新取', async () => {
  const { rows, click } = await open()
  const fail = async (e: unknown) => {
    h.logout.mockRejectedValueOnce(e)
    await click('下线', '.dev')
    await click('下线', '.mdl')
  }
  await fail(new TypeError('Failed to fetch'))
  expect(rows()[1]).toContain('不在线下线')
  expect([h.toastError.mock.calls.length, h.toast.mock.calls.length, h.list.mock.calls.length]).toEqual([1, 0, 1])
  h.list.mockResolvedValue(reply([mine]))
  await fail(new ApiError(404, 'not_found', '设备不存在或已经下线'))
  expect(rows()).toEqual([expect.stringContaining('当前设备'), '浏览器未登录', '手机 App未登录'])
})

it('下线了的又登录上来：重新取到后按登录着的显示，还能再下线', async () => {
  h.list.mockResolvedValue(reply([mine, edge, phone]))
  const { rows, click } = await open()
  await click('下线', '.dev')
  await click('下线', '.mdl')
  expect(rows()[1]).toContain('已下线')
  h.logout.mockRejectedValueOnce(new ApiError(404, 'not_found', '设备不存在或已经下线'))
  h.list.mockResolvedValue(reply([mine, { ...edge, online: true }]))
  await click('下线', '.dev')
  await click('下线', '.mdl')
  expect(rows()[1]).toMatch(/在线下线$/)
})

it('下线其他全部：确认一次，除本机外都写明已下线；请求没回来时再点不重复发', async () => {
  h.list.mockResolvedValue(reply([mine, edge, phone]))
  const { rows, click } = await open()
  let done = (): void => undefined
  h.logoutOthers.mockReturnValue(new Promise<void>((r) => (done = r)))
  await click('下线其他所有设备')
  await click('下线', '.mdl')
  document.querySelector<HTMLElement>('.mdl .btn-dp')?.click()
  done()
  await flushPromises()
  expect(h.logoutOthers).toHaveBeenCalledTimes(1)
  expect(rows().map((r) => /当前设备$|已下线$/.exec(r)?.[0])).toEqual(['当前设备', '已下线', '已下线'])
  expect(h.toast).toHaveBeenCalledWith('已让其他设备下线：浏览器 · Edge、鸿蒙 App', 'ok')
})

it('没取到时能重试', async () => {
  h.list.mockRejectedValueOnce(new TypeError('Failed to fetch'))
  const { w, rows, click } = await open()
  expect(w.text()).toContain('登录设备没有取到')
  await click('重试')
  expect(rows()).toHaveLength(3)
})

it('说明按上限和超出时的处理写', () => {
  const all = (max: number) => reply([], max).limits
  expect(limitText(all(1), 'reject')).toBe('每类设备只能登录一台，同类的新设备要等旧设备下线才能登录。')
  expect(limitText(all(2), 'kick_oldest')).toBe('每类设备最多登录 2 台。超出时，新设备登录会让同类最早登录的设备下线。')
  expect(limitText([{ class: 'windows', max: 2 }, { class: 'web', max: 1 }], 'reject')).toBe('最多登录：Windows 桌面端 2 台、浏览器 1 台。超出时，同类的新设备要等旧设备下线才能登录。')
  expect(limitText([], 'reject')).toBe('')
})
