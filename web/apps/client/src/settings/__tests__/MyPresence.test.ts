/** 个人设置 · 在线状态：点了就设，失败了回到原来的；说明只在忙碌、离开时有。 */
import { beforeEach, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { OrgPresence } from '@im/protocol'
import { im } from '../../client'
import { serverDown } from '../../im/direct'
import { presence } from '../../im/presence'
import { track } from '../../test/support'
import MyPresence from '../MyPresence.vue'

vi.mock('../../client', () => ({
  im: { state: 'online', onStateChange: () => () => {}, onRetry: () => () => {}, onPush: () => () => {}, org: { presence: vi.fn(), setPresence: vi.fn() } },
}))
vi.mock('../../im/direct', async (importOriginal) => ({ ...(await importOriginal<object>()), serverDown: (await import('vue')).ref(false) }))
vi.mock('../../im/session', async (importOriginal) => ({ ...(await importOriginal<object>()), meId: (await import('vue')).ref(9) }))

const down = serverDown as unknown as { value: boolean }
/** 服务端存着的本人状态。 */
let stored: OrgPresence

async function open() {
  const w = track(mount(MyPresence, { attachTo: document.body }))
  await flushPromises()
  const picked = () => w.findAll('.seg button').filter((b) => b.attributes('aria-pressed') === 'true').map((b) => b.text().trim())
  const choose = async (text: string) => {
    await w.findAll('.seg button').find((b) => b.text().trim() === text)!.trigger('click')
    await flushPromises()
  }
  const note = () => w.find<HTMLInputElement>('[aria-label="状态说明"]')
  return { w, picked, choose, note }
}
const sent = () => vi.mocked(im.org.setPresence).mock.calls.map(([req]) => req)

beforeEach(() => {
  vi.clearAllMocks()
  presence.clear()
  down.value = false
  stored = { user_id: 9, status: 'online', manual: false }
  vi.mocked(im.org.presence).mockImplementation(async () => [stored])
  vi.mocked(im.org.setPresence).mockImplementation(async (req) => (stored = { user_id: 9, status: req.status, note: req.note, manual: req.status !== 'online' }))
})

it('设成忙碌，写说明；换成离开不带原来的说明；回到在线恢复自动，说明没有了', async () => {
  const { w, picked, choose, note } = await open()
  expect([picked(), note().exists()]).toEqual([['在线'], false])
  await choose('在线') // 已经是了，不发
  await choose('忙碌')
  expect([picked(), w.find('[type="submit"]').exists()]).toEqual([['忙碌'], false])
  await note().setValue(' 会议中 ')
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(w.text()).toContain('别人看到的是“忙碌 · 会议中”')
  await choose('离开')
  expect(note().element.value).toBe('')
  await choose('在线')
  expect(note().exists()).toBe(false)
  expect(sent()).toEqual([{ status: 'busy' }, { status: 'busy', note: '会议中' }, { status: 'away' }, { status: 'online' }])
})

it('打开时照服务端的：手动的显示状态和说明；自动判断的离开仍算“在线”', async () => {
  stored = { user_id: 9, status: 'away', note: '外出', manual: true }
  const a = await open()
  expect([a.picked(), a.note().element.value]).toEqual([['离开'], '外出'])
  a.w.unmount()
  presence.clear()
  stored = { user_id: 9, status: 'away', manual: false }
  const b = await open()
  expect([b.picked(), b.note().exists()]).toEqual([['在线'], false])
})

it('没有设成功：回到原来的状态；没回来时再点不重复发', async () => {
  const { picked, choose } = await open()
  let fail = (_: unknown): void => undefined
  vi.mocked(im.org.setPresence).mockReturnValueOnce(new Promise((_, reject) => (fail = reject)))
  await choose('忙碌')
  await choose('离开')
  expect([picked(), sent()]).toEqual([['忙碌'], [{ status: 'busy' }]])
  fail(new TypeError('Failed to fetch'))
  await flushPromises()
  expect(picked()).toEqual(['在线'])
})

it('说明没有存上：刚写的留着，可以再点一次“保存”；换状态没成功也不清掉', async () => {
  stored = { user_id: 9, status: 'busy', note: '会议中', manual: true }
  const { w, choose, note } = await open()
  await note().setValue('会议中，三点回来')
  vi.mocked(im.org.setPresence).mockRejectedValueOnce(new TypeError('Failed to fetch')).mockRejectedValueOnce(new TypeError('Failed to fetch'))
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(note().element.value).toBe('会议中，三点回来')
  await choose('离开')
  expect(note().element.value).toBe('会议中，三点回来')
  expect(w.find('[type="submit"]').exists()).toBe(true)
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(w.text()).toContain('别人看到的是“忙碌 · 会议中，三点回来”')
  expect(w.find('[type="submit"]').exists()).toBe(false)
})

it('设置前发出的查询晚回来：不盖掉刚设的', async () => {
  let late = (_: OrgPresence[]): void => undefined
  vi.mocked(im.org.presence).mockReturnValueOnce(new Promise((r) => (late = r)))
  const { picked, choose } = await open()
  expect(picked()).toEqual([])
  await choose('忙碌')
  late([{ user_id: 9, status: 'online', manual: false }])
  await flushPromises()
  expect(picked()).toEqual(['忙碌'])
})

it('连不上服务器：说明原因，不放选项', async () => {
  down.value = true
  const { w } = await open()
  expect(w.text()).toContain('设置在线状态需要服务器，恢复后可用')
  expect([w.find('.seg').exists(), w.find('form').exists()]).toEqual([false, false])
})
