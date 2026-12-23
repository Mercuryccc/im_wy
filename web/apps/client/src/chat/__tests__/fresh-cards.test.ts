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
