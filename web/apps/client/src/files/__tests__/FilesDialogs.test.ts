import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import type { SpaceEntry } from '@im/protocol'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ rename: vi.fn(), restore: vi.fn(), entries: vi.fn(), shares: vi.fn() }))
vi.mock('../../client', () => ({ im: { spaces: h } }))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../../im/clipboard', () => ({ copyText: vi.fn() }))
vi.mock('../../preview/state', () => ({ openPreview: vi.fn() }))
vi.mock('../../im/transfers', () => ({ downloadFile: vi.fn(), messageSender: {} }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    avatarOf: () => undefined, book: { search: () => [], dept: () => undefined, user: () => undefined }, bookTick: ref(0), meId: ref(9), convEntries: ref([]),
  }
})
vi.mock('../state', async () => {
  const { ref } = await import('vue')
  return { refresh: vi.fn(), clearSelection: vi.fn(), detail: ref(), spaces: ref([]), shared: ref([]), listing: ref({}), route: ref({ at: 'recent' }) }
})

const { default: FilesDialogs } = await import('../FilesDialogs.vue')
const { dialog } = await import('../actions')

/** 以前存下的名称：后半段倒着显示，看起来是 .pdf。 */
const BAD = '合同\u202efdp.exe'
const entry = { id: 40, space_id: 3, parent_id: 0, kind: 'file', name: BAD } as SpaceEntry
const DIRECTION = /[\u202a-\u202e\u2066-\u2069]/u

beforeEach(() => {
  vi.clearAllMocks()
  h.entries.mockResolvedValue({ items: [{ ...entry, kind: 'dir', id: 41 }], path: [{ id: 5, name: BAD }] })
  h.shares.mockResolvedValue({ items: [] })
  dialog.value = undefined
})

async function open(d: NonNullable<typeof dialog.value>): Promise<string> {
  const w = track(mount(FilesDialogs, { attachTo: document.body }))
  dialog.value = d
  await flushPromises()
  const html = w.html()
  w.unmount()
  return html
}

it.each(['delete', 'purge', 'move', 'share'] as const)('%s 弹窗：名称里的方向控制符去掉', async (kind) => {
  const html = await open({ kind, entry })
  expect(html).toContain('合同fdp.exe')
  expect(html).not.toMatch(DIRECTION)
})

it('换个名称恢复：显示的和提交的都去掉', async () => {
  const w = track(mount(FilesDialogs, { attachTo: document.body }))
  dialog.value = { kind: 'restore', entry, suggested: `${BAD} (1)` }
  await flushPromises()
  expect(w.html()).toContain('恢复为“合同fdp.exe (1)”')
  h.restore.mockResolvedValue({})
  await w.findAll('button').find((b) => b.text() === '恢复')!.trigger('click')
  await flushPromises()
  expect(h.restore).toHaveBeenCalledWith(3, 40, '合同fdp.exe (1)')
})

it('重命名：输入框里先去掉，直接保存就改成没有控制符的', async () => {
  const w = track(mount(FilesDialogs, { attachTo: document.body }))
  dialog.value = { kind: 'rename', entry }
  await flushPromises()
  expect(w.find('input').element.value).toBe('合同fdp.exe')
  h.rename.mockResolvedValue({})
  await w.find('input').trigger('keydown', { key: 'Enter' })
  await flushPromises()
  expect(h.rename).toHaveBeenCalledWith(3, 40, '合同fdp.exe')
})
