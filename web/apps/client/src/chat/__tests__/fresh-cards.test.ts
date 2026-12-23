// @vitest-environment node
import { effectScope, nextTick, ref } from 'vue'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useFreshCards } from '../fresh-cards'

beforeEach(() => void vi.useFakeTimers())
afterEach(() => void vi.useRealTimers())

it('打开会话、滚动到、重新连上后各取一次；断线时不取；没取到的下次再取', async () => {
  const state = ref({ convId: 1, online: true, ids: ['a', 'b'] })
  const refresh = vi.fn((_conv: number, _ids: string[]) => Promise.resolve())
  const scope = effectScope()
  scope.run(() => useFreshCards(() => ({ ...state.value }), refresh))
  const set = async (next: Partial<typeof state.value>) => {
    state.value = { ...state.value, ...next }
    await nextTick()
    await vi.advanceTimersByTimeAsync(300)
    return refresh.mock.calls.splice(0)
  }
  expect(await set({})).toEqual([[1, ['a', 'b']]])
  expect(await set({ ids: ['b', 'c'] })).toEqual([[1, ['c']]])
  expect(await set({ ids: ['a', 'b'] })).toEqual([])
  expect(await set({ online: false, ids: ['d'] })).toEqual([])
  refresh.mockRejectedValueOnce(new Error('断网'))
  expect(await set({ online: true })).toEqual([[1, ['d']]])
  expect(await set({ ids: ['d', 'a'] })).toEqual([[1, ['d', 'a']]])
  expect(await set({ convId: 2, ids: [] })).toEqual([])
  expect(await set({ convId: 1, ids: ['a'] })).toEqual([[1, ['a']]])
  // 一直在滚动时只取停下来的位置；关掉聊天区后不再取
  state.value = { ...state.value, ids: ['x'] }
  await nextTick()
  await vi.advanceTimersByTimeAsync(100)
  expect(await set({ ids: ['y'] })).toEqual([[1, ['y']]])
  state.value = { ...state.value, ids: ['z'] }
  await nextTick()
  scope.stop()
  await vi.advanceTimersByTimeAsync(300)
  expect(refresh).not.toHaveBeenCalled()
})

it('要取的没变时不重新计时（上传进度让消息行一直重算）；没取到的过一会儿自己再取', async () => {
  const state = ref({ convId: 1, online: true, ids: ['a'] })
  const refresh = vi.fn((_conv: number, _ids: string[]) => Promise.resolve())
  const scope = effectScope()
  scope.run(() => useFreshCards(() => ({ ...state.value, ids: [...state.value.ids] }), refresh))
  const busy = async (times: number) => {
    for (let i = 0; i < times; i += 1) {
      state.value = { ...state.value }
      await nextTick()
      await vi.advanceTimersByTimeAsync(200)
    }
    return refresh.mock.calls.length
  }
  refresh.mockRejectedValueOnce(new Error('500'))
  expect(await busy(2)).toBe(1)
  expect(await busy(70)).toBe(1)
  expect(await busy(10)).toBe(2)
  expect(await busy(100)).toBe(2)
  // 关掉聊天区以后才失败的不再取
  let fail!: (e: Error) => void
  refresh.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)))
  state.value = { ...state.value, ids: ['b'] }
  expect(await busy(2)).toBe(3)
  scope.stop()
  fail(new Error('断网'))
  await vi.advanceTimersByTimeAsync(60_000)
  expect(refresh).toHaveBeenCalledTimes(3)
})

it('请求途中滚动了、这次又没取到：还在屏幕上的 15 秒后再取', async () => {
  for (const [ids, next, again] of [
    [['a', 'b', 'c'], [['c']], ['a', 'b']],
    [['b'], [], ['b']],
  ] as const) {
    const state = ref({ convId: 1, online: true, ids: ['a', 'b'] as readonly string[] })
    const calls: string[][] = []
    let fail!: (e: Error) => void
    const refresh = (_conv: number, got: string[]) => {
      calls.push(got)
      return calls.length === 1 ? new Promise<void>((_, reject) => (fail = reject)) : Promise.resolve()
    }
    const scope = effectScope()
    scope.run(() => useFreshCards(() => ({ ...state.value, ids: [...state.value.ids] }), refresh))
    await vi.advanceTimersByTimeAsync(300)
    state.value = { ...state.value, ids }
    await nextTick()
    await vi.advanceTimersByTimeAsync(1000)
    expect(calls.splice(1)).toEqual(next)
    fail(new Error('500'))
    await vi.advanceTimersByTimeAsync(14_900)
    expect(calls.splice(1)).toEqual([])
    await vi.advanceTimersByTimeAsync(200)
    expect(calls.splice(1)).toEqual([again])
    await vi.advanceTimersByTimeAsync(60_000)
    expect(calls).toHaveLength(1)
    scope.stop()
  }
})
