// @vitest-environment node
import { expect, it, vi } from 'vitest'
import { ApiError, WsRequestError } from '@im/core'
import { dismissToast, toast, toastError, toasts } from '../notify'

it('没做成的提示：接口、桌面端给的原因照用；网络不通时用调用处写的，不显示英文', () => {
  const shown = (e: unknown) => {
    toastError(e, '没能新建对话，请再试一次')
    return toasts.value.at(-1)!.text
  }
  expect(shown(new TypeError('Failed to fetch'))).toBe('没能新建对话，请再试一次')
  expect(shown(new ApiError(429, 'ai_queue_full', '排队的人太多'))).toBe('排队的人太多')
  expect(shown(new WsRequestError('forbidden', '不能撤回'))).toBe('不能撤回')
  expect(shown(new Error('没有截图权限'))).toBe('没有截图权限')
  expect(shown(undefined)).toBe('没能新建对话，请再试一次')
})

it('同一句提示只留最新的一条，重新计时', () => {
  vi.useFakeTimers()
  for (const t of [...toasts.value]) dismissToast(t.id)
  toast('最多选 100 条')
  vi.advanceTimersByTime(2000)
  toast('已复制')
  toast('最多选 100 条')
  expect(toasts.value.map((t) => t.text)).toEqual(['已复制', '最多选 100 条'])
  vi.advanceTimersByTime(2000)
  expect(toasts.value).toHaveLength(2)
  vi.advanceTimersByTime(1000)
  expect(toasts.value).toEqual([])
  vi.useRealTimers()
})
