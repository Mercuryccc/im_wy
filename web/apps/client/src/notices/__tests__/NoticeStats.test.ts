/** 阅读统计：右栏底部的说明。 */
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { track } from '../../test/support'

vi.mock('../../im/session', () => ({ avatarOf: () => undefined }))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../stats', async () => {
  const { ref } = await import('vue')
  const stats = { total: 2, read_count: 1, unread_count: 1, updated_at: '2026-12-29T01:00:00.000Z', depts: [] }
  const [load, loadReaders, toggleDept, remind, recall] = Array.from({ length: 5 }, () => vi.fn())
  return { useNoticeStats: () => ({ stats: ref(stats), error: ref(''), readers: ref([]), readersCursor: ref(''), opened: ref(new Set()), reminded: ref(), load, loadReaders, toggleDept, remind, recall }) }
})
const { default: NoticeStats } = await import('../NoticeStats.vue')

it('提醒和撤回的说明：公告撤回以后没有这两个按钮，说明也不留', async () => {
  const text = async (more: object) => {
    const w = track(mount(NoticeStats, { props: { notice: { id: 88, title: '放假安排', ...more } as never } }))
    await flushPromises()
    return [w.text().includes('撤回后，接收人的公告列表'), w.text().includes('阅读统计')]
  }
  expect([await text({}), await text({ recalled_at: '2026-12-29T02:00:00.000Z' })]).toEqual([[true, true], [false, true]])
})
