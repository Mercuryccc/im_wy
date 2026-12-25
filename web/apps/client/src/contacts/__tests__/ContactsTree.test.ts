import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ContactsTree from '../ContactsTree.vue'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ down: undefined as unknown as { value: boolean }, openAi: vi.fn(), open: vi.fn(), groups: { __v_isRef: true, value: [] as object[] } }))
vi.mock('../../im/direct', async () => ({ serverDown: (h.down = (await import('vue')).ref(false)) }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    aiAppId: ref(1), book: { childrenOf: () => [], dept: () => undefined }, bookTick: ref(0), meId: ref(9), myGroups: h.groups, orgReady: ref(false), orgFailed: ref(false),
    openAiEntry: h.openAi, openConversation: h.open, reloadOrg: vi.fn(),
  }
})

beforeEach(() => (h.down.value = false))

it('我的群组：列出本人在的全部群，写明人数和是不是部门群，点了打开', async () => {
  h.groups.value = [{ id: 5, type: 'group', name: '项目周会', member_count: 4, max_seq: 9 }, { id: 6, type: 'group', name: '运维组', member_count: 3, dept_id: 32, max_seq: 0 }]
  const w = track(mount(ContactsTree))
  const list = w.findAll('.cli:not(.ai)').filter((b) => b.text().includes('群'))
  expect(list.map((b) => b.find('small').text())).toEqual(['4 人 · 群聊', '3 人 · 部门群'])
  await list[1]!.trigger('click')
  expect(h.open).toHaveBeenCalledWith(6)
})

describe('通讯录里的 AI 助手', () => {
  it('服务器连不上时写明恢复连接后可用，仍能进去看以前的对话', async () => {
    const w = track(mount(ContactsTree))
    const ai = w.get('.cli.ai')
    expect(ai.text()).toContain('提问、写作、翻译')
    h.down.value = true
    await w.vm.$nextTick()
    expect(ai.text()).toContain('恢复连接后可用')
    expect(ai.text()).not.toContain('提问')
    await ai.trigger('click')
    expect(h.openAi).toHaveBeenCalledOnce()
  })
})
