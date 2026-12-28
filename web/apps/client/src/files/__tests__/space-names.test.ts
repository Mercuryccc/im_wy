/** 空间名称：哪些用列表里的，哪些用给的；列表什么时候取。 */
import type { AISource } from '@im/protocol'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import AiSources from '../../chat/AiSources.vue'
import { track } from '../../test/support'

const list = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { spaces: { list } } }))
vi.mock('../../im/session', async () => ({ meId: (await import('vue')).ref(9) }))
const { needSpaces, spaceName, spaces } = await import('../space-names')

const items = [
  { id: 40, kind: 'personal', name: '王强的个人空间', owner: { id: 9 } },
  { id: 41, kind: 'personal', name: '李娜的个人空间', owner: { id: 21 } },
  { id: 12, kind: 'group', name: '项目周会群空间' },
]
beforeEach(() => {
  spaces.value = []
  list.mockReset().mockResolvedValue({ items })
})

it('只改写本人的个人空间；群改名以后列表还是旧的，用给的名称', () => {
  spaces.value = items as never
  expect([spaceName(40, '王强的个人空间'), spaceName(41, '李娜的个人空间'), spaceName(12, '项目例会群空间'), spaceName(99, '财务处空间')]).toEqual(['我的文件', '李娜的个人空间', '项目例会群空间', '财务处空间'])
})

it('还没有列表才取，几处同时要只取一次；没取到的下次再取', async () => {
  list.mockRejectedValueOnce(new Error('断了'))
  needSpaces()
  needSpaces()
  await flushPromises()
  expect(list).toHaveBeenCalledTimes(1)
  needSpaces()
  await flushPromises()
  needSpaces()
  expect([list.mock.calls.length, spaces.value.length]).toEqual([2, 3])
})

it('没进过文件库，聊天里的出处也写“我的文件”', async () => {
  const source: AISource = { no: 1, file_id: 5601, file_name: '报销说明.pdf', space_id: 40, space_name: '王强的个人空间', snippet: '……' }
  const w = track(mount(AiSources, { props: { sources: [source] } }))
  await flushPromises()
  expect(w.get('.cite').attributes('title')).toBe('我的文件\n……')
})
