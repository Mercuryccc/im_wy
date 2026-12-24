import { flushPromises, mount } from '@vue/test-utils'
import { ApiError } from '@im/core'
import type { Space, SpaceEntry, SpaceMember, SpaceTrashItem } from '@im/protocol'
import { beforeEach, expect, it, vi } from 'vitest'
import type { Ref } from 'vue'
import { track } from '../../test/support'

const api = vi.hoisted(() => ({ entries: vi.fn(), members: vi.fn(), setMemberPerm: vi.fn(), trash: vi.fn() }))
vi.mock('../../client', () => ({ im: { spaces: api } }))
const revision = vi.hoisted(() => ({ value: undefined as unknown as Ref<number> }))
vi.mock('../../im/session', () => ({ avatarOf: () => undefined, meId: { value: 9 } }))
vi.mock('../state', async () => {
  const { ref } = await import('vue')
  return { openDir: vi.fn(), revision: (revision.value = ref(0)) }
})
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../actions', () => ({ closeDialog: vi.fn(), dialog: {}, restoreEntry: vi.fn() }))
const { default: DirPicker } = await import('../DirPicker.vue')
const { default: MembersDialog } = await import('../MembersDialog.vue')
const { default: TrashPane } = await import('../TrashPane.vue')

const stale = () => new ApiError(400, 'invalid_request', '参数不正确', { fields: { cursor: 'invalid' } })
const dir = (id: number, name: string) => ({ id, space_id: 3, parent_id: 0, kind: 'dir', name, updated_by: { id: 9, display_name: '王强' }, updated_at: '2026-12-21T02:00:00.000Z' }) as SpaceEntry
const level = (items: SpaceEntry[], next_cursor = '') => ({ items, path: [], next_cursor })
const member = (id: number, perm: string) => ({ user: { id, display_name: `成员${id}` }, perm }) as SpaceMember

beforeEach(() => {
  for (const f of Object.values(api)) f.mockReset()
})

it('选文件夹：进下一级没取到时说明原因，当前这一级可以点了重新取', async () => {
  api.entries.mockResolvedValue(level([dir(880, '方案')]))
  const w = track(mount(DirPicker, { props: { spaceId: 3, start: 0, root: '部门空间' } }))
  await flushPromises()
  expect(w.find('[role=alert]').exists()).toBe(false)
  for (const e of [[new TypeError('Failed to fetch')], [stale(), new TypeError('Failed to fetch')]]) {
    for (const x of e) api.entries.mockRejectedValueOnce(x)
    await w.get('.mvr').trigger('click')
    await flushPromises()
    expect([w.get('[role=alert]').text(), w.get('.mvr').text()]).toEqual(['网络连接失败，请稍后重试', '方案'])
  }
  await w.get('nav button').trigger('click')
  await flushPromises()
  expect([w.find('[role=alert]').exists(), w.emitted('update:modelValue')!.at(-1)]).toEqual([false, [0]])
})

it('选文件夹：翻到一半 cursor 不能用了，从第一页重新取', async () => {
  api.entries.mockResolvedValueOnce(level([dir(1, '甲')], 'old')).mockRejectedValueOnce(stale())
  api.entries.mockResolvedValue(level([dir(1, '甲'), dir(2, '乙')]))
  const w = track(mount(DirPicker, { props: { spaceId: 3, start: 0, root: '部门空间' } }))
  await flushPromises()
  expect([api.entries.mock.calls.length, w.findAll('.mvr').map((b) => b.text())]).toEqual([3, ['甲', '乙']])
})

it('成员权限：改了权限再加载更多，同一个人只有一行', async () => {
  api.members.mockResolvedValueOnce({ items: [member(100, 'readonly'), member(1, 'readwrite')], next_cursor: 'c1' })
  track(mount(MembersDialog, { props: { space: { id: 3 } as Space }, attachTo: document.body }))
  await flushPromises()
  const rows = () => [...document.querySelectorAll('.mr .ell')].map((e) => e.textContent)
  api.setMemberPerm.mockResolvedValue({ perm: 'readwrite' })
  const select = document.querySelector('select')!
  select.value = 'readwrite'
  select.dispatchEvent(new Event('change', { bubbles: true }))
  await flushPromises()
  api.members.mockResolvedValueOnce({ items: [member(2, 'readwrite'), member(100, 'readwrite')] })
  const more = [...document.querySelectorAll('button')].find((b) => b.textContent!.trim() === '加载更多')!
  more.click()
  await flushPromises()
  expect(rows()).toEqual(['成员100', '成员1', '成员2'])
})

it('选文件夹：共享的文件夹第一次没取到，路径还是空的，也能重试', async () => {
  api.entries.mockRejectedValueOnce(new TypeError('Failed to fetch'))
  const w = track(mount(DirPicker, { props: { spaceId: 7, start: 90, root: '' } }))
  await flushPromises()
  expect(w.get('[role=alert]').text()).toBe('网络连接失败，请稍后重试')
  api.entries.mockResolvedValue({ ...level([dir(91, '子文件夹')]), path: [{ id: 90, name: '共享资料' }] })
  await w.findAll('button').find((b) => b.text() === '重试')!.trigger('click')
  await flushPromises()
  expect([w.get('nav').text(), w.findAll('button').map((b) => b.text()), w.emitted('update:modelValue')!.at(-1)]).toEqual(['共享资料', ['子文件夹'], [90]])
})

it('成员权限：换了关键词没取到，再点“加载更多”按新关键词从第一页取', async () => {
  vi.useFakeTimers()
  try {
    api.members.mockResolvedValueOnce({ items: [member(1, 'readwrite')], next_cursor: 'c1' })
    track(mount(MembersDialog, { props: { space: { id: 3 } as Space }, attachTo: document.body }))
    await flushPromises()
    api.members.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    const input = document.querySelector<HTMLInputElement>('input[type=search]')!
    input.value = '王'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(300)
    api.members.mockResolvedValueOnce({ items: [member(5, 'readwrite')], next_cursor: 'w1' })
    api.members.mockResolvedValueOnce({ items: [member(6, 'readwrite')] })
    const more = () => [...document.querySelectorAll('button')].find((b) => b.textContent!.trim() === '加载更多')!
    more().click()
    await flushPromises()
    more().click()
    await flushPromises()
    expect(api.members.mock.calls.slice(1).map((c) => c[1])).toEqual([{ keyword: '王' }, { keyword: '王' }, { keyword: '王', cursor: 'w1' }])
    expect([...document.querySelectorAll('.mr .ell')].map((e) => e.textContent)).toEqual(['成员5', '成员6'])
  } finally {
    vi.useRealTimers()
  }
})

it('成员权限：没取到时可以点“重试”，取到后按钮消失', async () => {
  api.members.mockRejectedValueOnce(new TypeError('Failed to fetch'))
  track(mount(MembersDialog, { props: { space: { id: 3 } as Space }, attachTo: document.body }))
  await flushPromises()
  const retry = () => [...document.querySelectorAll('button')].find((b) => b.textContent!.trim() === '重试')
  api.members.mockResolvedValueOnce({ items: [member(1, 'readwrite')] })
  retry()!.click()
  await flushPromises()
  expect([[...document.querySelectorAll('.mr .ell')].map((e) => e.textContent), retry()]).toEqual([['成员1'], undefined])
})

const trashed = (n: number) => Array.from({ length: n }, (_, i) => ({ entry: { ...dir(i + 1, `文件 ${i + 1}`), kind: 'file' }, deleted_by: { id: 9, display_name: '王强' }, deleted_at: '2026-12-21T02:00:00.000Z', purge_at: '2027-01-20T02:00:00.000Z', original_path: '' }) as SpaceTrashItem)

it.each([['刷新途中点“加载更多”', false], ['“加载更多”途中刷新', true]])('回收站：%s，多出一页，已经恢复的那项不留下', async (_, moreFirst) => {
  let all = trashed(130)
  const waiting: Array<() => void> = []
  let hold = false
  api.trash.mockImplementation(async (_: number, q: { limit?: number; cursor?: string }) => {
    const now = all
    if (hold) await new Promise<void>((r) => waiting.push(r))
    const from = Number(q.cursor ?? 0)
    const to = from + (q.limit ?? 50)
    return { items: now.slice(from, to), next_cursor: to < now.length ? String(to) : undefined }
  })
  const w = track(mount(TrashPane, { props: { space: { id: 3, kind: 'dept', name: '信息技术部', state: 'active', my_perm: 'readwrite' } as Space } }))
  await flushPromises()
  hold = true
  all = all.filter((t) => t.entry.id !== 5)
  const acts = [async () => void revision.value.value++, () => w.findAll('button').find((b) => b.text() === '加载更多')!.trigger('click')]
  for (const act of moreFirst ? acts.reverse() : acts) {
    await act()
    await flushPromises()
  }
  hold = false
  for (const go of waiting) go()
  await flushPromises()
  const rows = w.findAll('tbody tr').map((r) => r.text())
  expect([rows.length, rows.some((t) => /文件 5(?!\d)/.test(t))]).toEqual([100, false])
})

it('回收站：翻过页以后有变化，条数不缩回第一页', async () => {
  let all = trashed(130)
  api.trash.mockImplementation(async (_: number, q: { limit?: number; cursor?: string }) => {
    const from = Number(q.cursor ?? 0)
    const to = from + (q.limit ?? 50)
    return { items: all.slice(from, to), next_cursor: to < all.length ? String(to) : undefined }
  })
  const w = track(mount(TrashPane, { props: { space: { id: 3, kind: 'dept', name: '信息技术部', state: 'active', my_perm: 'readwrite' } as Space } }))
  await flushPromises()
  const more = () => w.findAll('button').find((b) => b.text() === '加载更多')
  while (more()) {
    await more()!.trigger('click')
    await flushPromises()
  }
  expect(w.findAll('tbody tr')).toHaveLength(130)
  all = all.filter((t) => t.entry.id !== 120)
  revision.value.value++
  await flushPromises()
  expect([w.findAll('tbody tr').length, more()]).toEqual([129, undefined])
})
