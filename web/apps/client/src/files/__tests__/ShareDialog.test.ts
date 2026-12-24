import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import type { SpaceEntry } from '@im/protocol'
import { track } from '../../test/support'

const shares = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { spaces: { shares } } }))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { avatarOf: () => undefined, book: { search: () => [], dept: () => undefined, user: () => undefined }, bookTick: ref(0), meId: ref(9) }
})
vi.mock('../actions', () => ({ closeDialog: vi.fn() }))
vi.mock('../state', () => ({ refresh: vi.fn() }))

const { default: ShareDialog } = await import('../ShareDialog.vue')

it('名单第一次没取到，点“重试”取到后不再显示错误，权限说明还在', async () => {
  shares.mockRejectedValueOnce(new TypeError('Failed to fetch')).mockResolvedValueOnce({ items: [{ user: { id: 21, display_name: '李娜' }, perm: 'view' }] })
  const w = track(mount(ShareDialog, { props: { entry: { id: 40, space_id: 3, kind: 'folder', name: '共享给同事' } as SpaceEntry }, attachTo: document.body }))
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '重试')!.trigger('click')
  await flushPromises()
  expect(w.text()).toContain('李娜')
  expect(w.find('[role=alert]').exists()).toBe(false)
  expect(w.text()).toContain('可查看：浏览和下载')
})
