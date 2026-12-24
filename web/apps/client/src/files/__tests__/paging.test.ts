import { flushPromises, mount } from '@vue/test-utils'
import { ApiError } from '@im/core'
import type { Space, SpaceEntry, SpaceMember } from '@im/protocol'
import { beforeEach, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const api = vi.hoisted(() => ({ entries: vi.fn(), members: vi.fn(), setMemberPerm: vi.fn() }))
vi.mock('../../client', () => ({ im: { spaces: api } }))
vi.mock('../../im/session', () => ({ avatarOf: () => undefined }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../actions', () => ({ closeDialog: vi.fn() }))
const { default: DirPicker } = await import('../DirPicker.vue')
const { default: MembersDialog } = await import('../MembersDialog.vue')

const stale = () => new ApiError(400, 'invalid_request', '参数不正确', { fields: { cursor: 'invalid' } })
const dir = (id: number, name: string) => ({ id, space_id: 3, parent_id: 0, kind: 'dir', name }) as SpaceEntry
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
