/** 发起群聊：从我的群里选人时取成员。 */
import { flushPromises, mount } from '@vue/test-utils'
import type { OrgContact } from '@im/protocol'
import { beforeEach, expect, it, vi } from 'vitest'
import { contact, track } from '../../test/support'

const h = vi.hoisted(() => ({ members: vi.fn(), toastError: vi.fn(), people: new Map<number, unknown>() }))
vi.mock('../../client', () => ({ im: { convs: { members: h.members } } }))
vi.mock('../../im/notify', () => ({ toastError: h.toastError }))
vi.mock('../recent', async () => ({ recentIds: (await import('vue')).ref([]) }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    avatarOf: () => undefined, createGroup: vi.fn(), meId: ref(9),
    myGroups: ref([{ id: 1, type: 'group', name: '甲群' }, { id: 2, type: 'group', name: '乙群' }]),
    book: { user: (id: number) => h.people.get(id), userName: () => undefined },
  }
})

const { default: GroupCreateDialog } = await import('../GroupCreateDialog.vue')
const { default: MemberPicker } = await import('../MemberPicker.vue')

const people = [contact({ id: 21, display_name: '李娜' }), contact({ id: 12, display_name: '赵磊' })]
const answer = (id: number) => ({ items: [{ user: { id } }] })

beforeEach(() => {
  h.members.mockReset()
  h.toastError.mockReset()
  for (const p of people) h.people.set(p.id, p)
})

function open() {
  const w = track(mount(GroupCreateDialog, { global: { stubs: { MemberPicker: true } } }))
  const picker = w.getComponent(MemberPicker)
  const names = () => (picker.props('groupContacts') as OrgContact[] | undefined)?.map((u) => u.display_name)
  return { pick: (id: number) => picker.vm.$emit('loadGroup', id), names, loading: () => picker.props('groupLoading') }
}

it('没有取到的再点会重取；取到了的不重取', async () => {
  const { pick, names, loading } = open()
  h.members.mockRejectedValueOnce(new Error('断了')).mockResolvedValue(answer(21))
  pick(1)
  await flushPromises()
  expect([names(), loading(), h.toastError.mock.calls.length]).toEqual([[], false, 1])
  pick(1)
  await flushPromises()
  expect(names()).toEqual(['李娜'])
  pick(1)
  await flushPromises()
  expect(h.members).toHaveBeenCalledTimes(2)
})

it('换群时先清掉上一个群的人；晚到的上一个群的应答不用', async () => {
  const { pick, names, loading } = open()
  h.members.mockResolvedValueOnce(answer(21))
  pick(1)
  await flushPromises()
  const wait: Array<(v: unknown) => void> = []
  h.members.mockImplementation(() => new Promise((ok) => wait.push(ok)))
  pick(2)
  await flushPromises()
  expect([names(), loading()]).toEqual([undefined, true])
  pick(1)
  wait[0]!(answer(12))
  await flushPromises()
  expect([names(), loading()]).toEqual([undefined, true])
  wait[1]!(answer(21))
  await flushPromises()
  expect([names(), loading()]).toEqual([['李娜'], false])
})
