import { expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const files = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { search: { files } } }))
vi.mock('../../im/session', async () => ({ filesPath: (await import('vue')).ref('') }))
const { result, searchMore, setQuery } = await import('../search')

const page = (ids: number[], next_cursor = '') => ({ items: ids.map((id) => ({ id })), total: 3, total_capped: false, next_cursor })
const ids = () => result.value.items.map((x) => (x as unknown as { id: number }).id)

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
