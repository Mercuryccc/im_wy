import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import type { Space } from '@im/protocol'
import { track } from '../../test/support'

vi.mock('../../client', () => ({ im: { spaces: { members: () => Promise.resolve({ items: [] }) } } }))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../../im/session', () => ({ avatarOf: () => undefined }))
vi.mock('../actions', () => ({ closeDialog: vi.fn() }))

const { default: MembersDialog } = await import('../MembersDialog.vue')

it('权限改了就生效，底部只有“完成”，没有作用相同的“关闭”', async () => {
  const w = track(mount(MembersDialog, { props: { space: { id: 3, name: '信息技术部空间', my_perm: 'manage' } as Space }, attachTo: document.body }))
  await flushPromises()
  expect(w.findAll('.mdf button').map((b) => b.text())).toEqual(['完成'])
})
