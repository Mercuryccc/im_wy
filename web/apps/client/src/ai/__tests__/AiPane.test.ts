import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { StoredConversation, StoredMessage } from '@im/core'
import { track, useFakeLayout } from '../../test/support'

const h = vi.hoisted(() => ({ ask: vi.fn(), regenerate: vi.fn(), removeChat: vi.fn(), stopTask: vi.fn(), open: vi.fn(), create: vi.fn() }))

vi.mock('../../client', () => ({ im: { serverNow: () => Date.now() } }))
vi.mock('../../files/links', () => ({ openLink: vi.fn() }))
vi.mock('../../chat/ForwardDialog.vue', () => ({ default: { props: ['msgIds', 'brief'], template: '<i class="fwd">{{ msgIds.join() }} {{ brief }}</i>' } }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/direct', async () => ({ blockedOffline: () => false, connected: (await import('vue')).ref(true) }))
vi.mock('../../im/ai', async () => {
  const { ref, shallowRef } = await import('vue')
  const problem = ref<string>()
  return {
    problem, aiProblem: () => problem.value, aiAppId: ref(1), aiQuotaPct: ref(12), aiModels: ref([]), aiTaskList: shallowRef([]), pickedModel: ref(),
    chatModel: ref({ name: 'qwen', provider: '单位大模型平台', is_public: false }), chatMayUsePublic: ref(false), askOptions: () => ({}), useAiStatus: () => undefined,
  }
})
vi.mock('../../im/session', async () => {
  const { computed, ref, shallowRef } = await import('vue')
  const activeConvId = ref(0)
  const aiConvs = shallowRef<StoredConversation[]>([])
  return {
    activeConvId, aiConvs, activeConversation: computed(() => aiConvs.value.find((c) => c.id === activeConvId.value)), activeMessages: shallowRef<StoredMessage[]>([]),
    meId: ref(9), names: ref({ nameOf: () => '王强', roleOf: () => undefined }), avatarOf: () => undefined, originalText: () => undefined,
    engine: { onSendState: () => () => undefined, markRead: vi.fn() }, hasOlder: ref(false), loadOlder: vi.fn(), locateTarget: ref(), locateMessage: vi.fn(), recall: vi.fn(), resend: vi.fn(),
    newAiChat: h.create, openConversation: h.open,
  }
})
vi.mock('../chats', async (actual) => ({ ...(await actual<typeof import('../chats')>()), ask: h.ask, regenerate: h.regenerate, removeChat: h.removeChat, stopTask: h.stopTask }))

const { default: AiPane } = await import('../AiPane.vue')
const { default: AiNav } = await import('../AiNav.vue')
const session = (await import('../../im/session')) as unknown as { activeConvId: { value: number }; aiConvs: { value: StoredConversation[] }; activeMessages: { value: StoredMessage[] } }
const ai = (await import('../../im/ai')) as unknown as { problem: { value?: string }; aiTaskList: { value: unknown[] } }

useFakeLayout(800)

const msg = (id: string, seq: number, more: Partial<StoredMessage> = {}): StoredMessage =>
  ({ id, seq, conv_id: 3120, kind: 'text', content: { text: '怎么报销' }, sender_kind: 'user', sender_id: 9, hlc: String(seq), created_at: new Date().toISOString(), ...more })
const answer = msg('a1', 2, {
  sender_kind: 'app', sender_id: 1, kind: 'markdown', content: { text: '按标准报销' },
  ai: { task_id: 't', feature: 'chat', model: { name: 'qwen', provider: '', is_public: false }, finish: 'done', reply_to: { msg_id: 'q1', seq: 1, sender_id: 9 } },
})
const chat: StoredConversation = { id: 3120, type: 'app', peer_app_id: 1, title: '报销', max_seq: 2, read_seq: 2, unread: 1, last_msg: answer }

async function open(convId: number) {
  session.aiConvs.value = [chat]
  session.activeMessages.value = convId ? [msg('q1', 1), answer] : []
  session.activeConvId.value = convId
  const w = track(mount(AiPane, { attachTo: document.body }))
  await flushPromises()
  return w
}
type Wrapper = Awaited<ReturnType<typeof open>>
const click = (w: Wrapper, text: string) => w.findAll('button').find((b) => b.text() === text)!.trigger('click')

beforeEach(() => {
  vi.clearAllMocks()
  ai.problem.value = undefined
  ai.aiTaskList.value = []
})

describe('AI 助手的聊天区', () => {
  it('新对话：直接提问；没发出去的问题留在输入框里', async () => {
    const w = await open(0)
    expect([w.get('h2').text(), w.get('.mbdg').text(), w.find('[aria-label="更多"]').exists()]).toEqual(['新对话', '内网平台 · qwen', false])
    h.ask.mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    await w.get('textarea').setValue(' 怎么报销 ')
    await click(w, '发送')
    await flushPromises()
    expect([h.ask.mock.calls, w.get('textarea').element.value]).toEqual([[['怎么报销']], '怎么报销'])
    await click(w, '发送')
    await flushPromises()
    expect(w.get('textarea').element.value).toBe('')
  })

  it('回答能转发、重新生成；正在生成的能停止', async () => {
    const w = await open(3120)
    await click(w, '重新生成')
    expect(h.regenerate).toHaveBeenCalledWith({ msgId: 'q1', feature: 'chat' }, undefined)
    await click(w, '转发')
    expect(w.get('.fwd').text()).toContain('a1')
    ai.aiTaskList.value = [{ id: 't2', feature: 'chat', convId: 3120, state: 'streaming', text: '生成', since: Date.now() }]
    await flushPromises()
    await click(w, '停止生成')
    expect(h.stopTask.mock.calls[0]![0]).toBe('t2')
  })

  it('用不了：输入区换成原因，历史照常看，不能重新生成', async () => {
    ai.problem.value = '今天的 AI 额度已用完，明天 0 点恢复。'
    const w = await open(3120)
    expect([w.find('textarea').exists(), w.get('.off').text(), w.findAll('.ansc')]).toMatchObject([false, '今天的 AI 额度已用完，明天 0 点恢复。', { length: 1 }])
    expect(w.findAll('.aft button').map((b) => b.text())).toEqual(['复制', '转发'])
  })

  it('删除要确认', async () => {
    const w = await open(3120)
    await w.get('[aria-label="更多"]').trigger('click')
    ;[...document.querySelectorAll<HTMLElement>('[role=menuitem]')].find((b) => b.textContent!.includes('删除'))!.click()
    await flushPromises()
    expect(w.get('.mdl').text()).toContain('「报销」会从你的对话列表里移除，不能恢复。')
    h.removeChat.mockResolvedValue(true)
    await w.get('.mdl .btn-dp').trigger('click')
    await flushPromises()
    expect([h.removeChat.mock.calls[0]![0].id, w.find('.mdl').exists()]).toEqual([3120, false])
  })
})

it('对话列表：分组、未读、今日额度；新对话', async () => {
  session.aiConvs.value = [chat]
  session.activeConvId.value = 3120
  const w = track(mount(AiNav))
  expect([w.get('.grp').text(), w.get('.hrw b').text(), w.get('.hrw .bdg').text(), w.get('.qv').text()]).toEqual(['今天', '报销', '1', '已用 12%'])
  await w.get('.hrw').trigger('click')
  expect(h.open).toHaveBeenCalledWith(3120, 'ai')
  await w.get('.clt button').trigger('click')
  expect(h.create).toHaveBeenCalledTimes(1)
})
