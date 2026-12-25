// @vitest-environment node
import { expect, it } from 'vitest'
import { ApiError, WsRequestError } from '@im/core'
import { toastError, toasts } from '../notify'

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
