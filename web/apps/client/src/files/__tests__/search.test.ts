import { afterEach, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const files = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { search: { files } } }))
vi.mock('../../im/session', async () => ({ filesPath: (await import('vue')).ref('') }))
const { clearQuery, result, searchMore, setQuery } = await import('../search')

const page = (ids: number[], next_cursor = '') => ({ items: ids.map((id) => ({ id })), total: 3, total_capped: false, next_cursor })
const ids = () => result.value.items.map((x) => (x as unknown as { id: number }).id)

afterEach(() => (clearQuery(), files.mockReset()))

it('加载更多时 cursor 已经不能用：从第一页重新取；断网时留着已有的，可以再点', async () => {
  files.mockResolvedValueOnce(page([1, 2], 'old'))
  setQuery('方案', 3)
  await vi.waitFor(() => expect(ids()).toEqual([1, 2]))
  files.mockRejectedValueOnce(new TypeError('Failed to fetch'))
  searchMore()
  await new Promise((r) => setTimeout(r))
  expect([ids(), result.value.cursor]).toEqual([[1, 2], 'old'])
  files.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '参数不正确', { fields: { cursor: 'invalid' } }))
  files.mockResolvedValueOnce(page([3, 1], 'new'))
  searchMore()
  await vi.waitFor(() => expect(result.value.cursor).toBe('new'))
  expect([ids(), files.mock.lastCall![0].cursor]).toEqual([[3, 1], undefined])
})

it('cursor 失效后重新取又失败：留着已有的结果和“加载更多”；第一次搜索失败才说明原因', async () => {
  files.mockResolvedValueOnce(page([1, 2], 'old'))
  setQuery('方案', 3)
  await vi.waitFor(() => expect(ids()).toEqual([1, 2]))
  for (const e of [new TypeError('Failed to fetch'), new ApiError(429, 'rate_limited', ''), new ApiError(503, 'unavailable', '')]) {
    files.mockClear()
    files.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '参数不正确', { fields: { cursor: 'invalid' } }))
    files.mockRejectedValueOnce(e)
    searchMore()
    await new Promise((r) => setTimeout(r))
    expect([files.mock.calls.length, result.value.status, ids(), result.value.cursor]).toEqual([2, 'ready', [1, 2], 'old'])
  }
  files.mockRejectedValueOnce(new ApiError(503, 'unavailable', ''))
  setQuery('计划', 3)
  await vi.waitFor(() => expect(result.value).toMatchObject({ status: 'failed', items: [] }))
})
