// @vitest-environment node
import { effectScope, nextTick, ref } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useOlder } from '../older'

beforeEach(() => void vi.useFakeTimers())
afterEach(() => void vi.useRealTimers())

function setup() {
  const state = ref({ convId: 1, online: true })
  const s = { state, top: true, more: true, short: false, load: vi.fn(async () => true), failed: vi.fn(), scope: effectScope(), reach: () => {} }
  s.scope.run(() => (s.reach = useOlder({ source: () => state.value, hasOlder: () => s.more, load: s.load, atTop: () => s.top, short: () => s.short, failed: s.failed })))
  return s
}

it('没取到：提示一次，接着滚不重复请求，隔 5 秒还在顶上就再取；取到以后照常', async () => {
  const s = setup()
  s.load.mockResolvedValueOnce(false).mockRejectedValueOnce(new Error('超时'))
  s.reach()
  s.reach()
  await vi.advanceTimersByTimeAsync(0)
  s.reach()
  expect([s.load.mock.calls.length, s.failed.mock.calls.length]).toEqual([1, 1])
  await vi.advanceTimersByTimeAsync(5000)
  await vi.advanceTimersByTimeAsync(5000)
  expect([s.load.mock.calls.length, s.failed.mock.calls.length]).toEqual([3, 1])
  await vi.advanceTimersByTimeAsync(60_000)
  expect(s.load).toHaveBeenCalledTimes(3)
  s.reach()
  expect(s.load).toHaveBeenCalledTimes(4)
})

it('断线时不发请求也不提示，恢复后还在顶上就取；已经滚走的、没有更早的不取', async () => {
  const s = setup()
  const online = async (on: boolean) => {
    s.state.value = { ...s.state.value, online: on }
    await nextTick()
  }
  await online(false)
  s.reach()
  expect([s.load.mock.calls.length, s.failed.mock.calls.length]).toEqual([0, 0])
  await online(true)
  expect(s.load).toHaveBeenCalledTimes(1)
  await online(false)
  await online(true) // 没有再翻过：重连不多取
  await online(false)
  s.reach()
  s.top = false
  await online(true)
  s.more = false
  s.reach()
  expect(s.load).toHaveBeenCalledTimes(1)
})

it('没取到时切到别的会话、关掉聊天区：不再重试', async () => {
  const s = setup()
  s.load.mockResolvedValue(false)
  s.reach()
  await vi.advanceTimersByTimeAsync(0)
  s.state.value = { convId: 2, online: true }
  await nextTick()
  await vi.advanceTimersByTimeAsync(5000)
  expect(s.load).toHaveBeenCalledTimes(1)
  s.reach() // 换了会话：马上能翻
  await vi.advanceTimersByTimeAsync(0)
  s.scope.stop()
  await vi.advanceTimersByTimeAsync(5000)
  expect([s.load.mock.calls.length, s.failed.mock.calls.length]).toEqual([2, 2])
})

it('取到以后还是不满一屏就接着取，满了、没有更早的就停；途中又报一次不满，不多取', async () => {
  const s = setup()
  s.short = true
  s.load.mockImplementation(async () => {
    s.reach()
    s.short = s.load.mock.calls.length < 3
    return true
  })
  s.reach()
  await vi.advanceTimersByTimeAsync(0)
  expect(s.load).toHaveBeenCalledTimes(3)
  s.load.mockImplementation(async () => {
    s.more = false
    return (s.short = true)
  })
  s.reach()
  await vi.advanceTimersByTimeAsync(0)
  expect(s.load).toHaveBeenCalledTimes(4)
})
