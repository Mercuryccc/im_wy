/** 个人设置 · 本地数据（桌面端）：大小、待补传条数；清理时说明哪些会留下，没连上时不能清。 */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import type { LocalUsage } from '@im/core'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ usage: vi.fn(), clear: vi.fn(), toast: vi.fn(), toastError: vi.fn() }))
vi.mock('../../desktop/local-store', () => ({ desktopStore: { usage: h.usage } }))
vi.mock('../../im/notify', () => ({ toast: h.toast, toastError: h.toastError }))
vi.mock('../../im/session', () => ({ clearMessageCache: h.clear }))
vi.mock('../../im/direct', async () => {
  const { ref } = await import('vue')
  return { backlog: ref({}), connected: ref(true), resyncing: ref(false) }
})

const { connected, backlog } = (await import('../../im/direct')) as unknown as { connected: { value: boolean }; backlog: { value: unknown } }
const { default: LocalData } = await import('../LocalData.vue')

const MB = 1024 * 1024
let now: LocalUsage
async function open() {
  const w = track(mount(LocalData))
  await flushPromises()
  const button = (text: string) => w.findAll('button').find((b) => b.text() === text)
  return { w, button }
}

beforeEach(() => {
  for (const fn of Object.values(h)) fn.mockReset()
  now = { bytes: 380 * MB, waiting: 0, unsent: 0, refused: 0 }
  h.usage.mockImplementation(async () => ({ ...now }))
  h.clear.mockImplementation(async () => void (now.bytes = 2 * MB))
  connected.value = true
})

it('显示大小和待补传条数；清理后换成新的大小，写明释放了多少', async () => {
  const { w, button } = await open()
  expect(w.text()).toContain('380 MB')
  expect(w.text()).toContain('0 条')
  expect(w.text()).not.toContain('清理时会留下')
  expect(w.text()).toContain('更早的要联网往前翻才有，断网时看不到、也搜不到')
  await button('清理')!.trigger('click')
  expect([w.text().includes('正在清理…'), button('清理')]).toEqual([true, undefined])
  await flushPromises()
  expect([h.clear.mock.calls.length, h.toast.mock.calls]).toEqual([1, [['已清理聊天记录缓存，释放 378 MB', 'ok']]])
  expect(w.text()).not.toContain('380 MB')
  expect(button('清理')).toBeTruthy()
})

it('有没发出去、待补传、没收下的：写明会留下；补传完了跟着变', async () => {
  now = { ...now, waiting: 3, unsent: 2, refused: 1 }
  const { w } = await open()
  expect(w.text()).toContain('有 2 条没有发出去、3 条待补传、1 条服务器没有收下的消息只存在本机，清理时会留下。')
  expect(w.text()).toContain('3 条')
  now = { ...now, waiting: 0, unsent: 0, refused: 0 }
  vi.useFakeTimers()
  try {
    h.usage.mockClear()
    // 补传进度变得很快：几秒才重取一次，最后一次变化也不漏
    for (let i = 40; i--; ) {
      backlog.value = { messages: i, files: 0 }
      await vi.advanceTimersByTimeAsync(200)
    }
    expect(h.usage.mock.calls.length).toBe(2)
    await vi.advanceTimersByTimeAsync(3000)
    expect(h.usage.mock.calls.length).toBe(3)
  } finally {
    vi.useRealTimers()
  }
  expect(w.text()).not.toContain('清理时会留下')
})

it('没连上服务器时不能清，写明原因；连上后可以', async () => {
  connected.value = false
  const { w, button } = await open()
  expect([button('清理'), w.text().includes('连上服务器后可以清理')]).toEqual([undefined, true])
  connected.value = true
  await flushPromises()
  expect(button('清理')).toBeTruthy()
})

it('没清成：提示，按钮回来；读不到时可以重试；库没有打开时说明', async () => {
  h.clear.mockRejectedValue(new Error('本地库读写失败'))
  const first = await open()
  await first.button('清理')!.trigger('click')
  await flushPromises()
  expect([h.toastError.mock.calls.length, h.toast.mock.calls.length, !!first.button('清理')]).toEqual([1, 0, true])
  expect(h.usage).toHaveBeenCalledTimes(3) // 打开、清理前、没清完：可能已经清掉了一部分
  h.usage.mockRejectedValueOnce(new Error('本地库读写失败'))
  const second = await open()
  expect(second.w.text()).toContain('本地数据没有读到。')
  h.usage.mockResolvedValue(undefined)
  await second.button('重试')!.trigger('click')
  await flushPromises()
  expect(second.w.text()).toContain('只在内存里')
})

it('写明电脑丢了要告诉系统管理员；不说停用账号会清除', async () => {
  const { w } = await open()
  expect(w.get('.note').text()).toContain('电脑丢了，马上告诉系统管理员，可以远程清除这台电脑上的聊天数据')
  expect(w.text()).not.toContain('停用')
})
