import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { StoredConversation, StoredMessage } from '@im/core'
import { track, useFakeLayout } from '../../test/support'

const h = vi.hoisted(() => ({ ask: vi.fn(), regenerate: vi.fn(), removeChat: vi.fn(), stopTask: vi.fn(), open: vi.fn(), create: vi.fn(), source: vi.fn() }))

vi.mock('../../client', () => ({ im: { serverNow: () => Date.now() } }))
vi.mock('../../files/links', () => ({ openLink: vi.fn() }))
vi.mock('../../chat/ForwardDialog.vue', () => ({ default: { props: ['msgIds', 'brief'], template: '<i class="fwd">{{ msgIds.join() }} {{ brief }}</i>' } }))
vi.mock('../../preview/state', () => ({ openSource: h.source }))
vi.mock('../../shell/tier', async () => ({ tier: (await import('vue')).ref('base') }))
vi.mock('../KbRange.vue', () => ({ default: { props: ['modelValue', 'total'], template: '<i class="range">{{ modelValue.join() }}/{{ total }}</i>' } }))
vi.mock('../../files/state', async () => ({ loadSpaces: vi.fn(), spaces: (await import('vue')).shallowRef([]) }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/direct', async () => ({ blockedOffline: () => false, connected: (await import('vue')).ref(true) }))
vi.mock('../../im/ai', async () => {
  const { ref, shallowRef } = await import('vue')
  const problem = ref<string>()
  return {
    problem, aiProblem: () => problem.value, aiAppId: ref(1), aiStatus: ref({ kb_space_count: 4 }), aiQuotaPct: ref(12), aiModels: ref([]), aiTaskList: shallowRef([]), pickedModel: ref(),
    chatModel: ref({ name: 'qwen', provider: '单位大模型平台', is_public: false }), chatMayUsePublic: ref(false), askOptions: () => ({}), useAiStatus: () => undefined,
  }
})
vi.mock('../../im/session', async () => {
  const { computed, ref, shallowRef } = await import('vue')
  const activeConvId = ref(0)
  const aiConvs = shallowRef<StoredConversation[]>([])
  return {
    activeConvId, aiConvs, activeConversation: computed(() => aiConvs.value.find((c) => c.id === activeConvId.value)), activeMessages: shallowRef<StoredMessage[]>([]),
    meId: ref(9), recallWindowMs: ref(120_000), names: ref({ nameOf: () => '王强', roleOf: () => undefined }), avatarOf: () => undefined, originalText: () => undefined,
    engine: { epoch: 1, onSendState: () => () => undefined, markRead: vi.fn() }, hasOlder: ref(false), pageReady: ref(false), loadOlder: vi.fn(), locateTarget: ref(), locateMessage: vi.fn(), recall: vi.fn(), resend: vi.fn(),
    newAiChat: h.create, openConversation: h.open,
  }
})
vi.mock('../chats', async (actual) => ({ ...(await actual<typeof import('../chats')>()), ask: h.ask, regenerate: h.regenerate, removeChat: h.removeChat, stopTask: h.stopTask }))

const { default: AiPane } = await import('../AiPane.vue')
const { broughtAsk, leftAsk } = await import('../chats')
const { default: AiNav } = await import('../AiNav.vue')
const session = (await import('../../im/session')) as unknown as { activeConvId: { value: number }; aiConvs: { value: StoredConversation[] }; activeMessages: { value: StoredMessage[] }; engine: { epoch: number } }
const ai = (await import('../../im/ai')) as unknown as { problem: { value?: string }; aiTaskList: { value: unknown[] } }
const { aiMode, kbSpaces, resetAiModes } = await import('../../im/ai-mode')
const { tier } = (await import('../../shell/tier')) as unknown as { tier: { value: string } }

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
  resetAiModes()
  tier.value = 'base'
})

describe('AI 助手的聊天区', () => {
  it('撤回提问还剩多久：中途来了回答也照实算，不提前收起', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    try {
      const w = await open(3120)
      const mine = msg('q1', 1)
      session.activeMessages.value = [mine]
      await flushPromises()
      await w.get('[aria-label="消息操作"]').trigger('click')
      await vi.advanceTimersByTimeAsync(98_000)
      session.activeMessages.value = [mine, answer]
      await flushPromises()
      await vi.advanceTimersByTimeAsync(1000)
      expect(document.querySelector('.im-pop')?.textContent).toContain('剩 21 秒')
    } finally {
      vi.useRealTimers()
    }
  })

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

  it('从工作台带来的问题：打开就问，只问一次；没建成的还给输入框；用不了时先留在输入框里', async () => {
    h.ask.mockResolvedValueOnce(true).mockResolvedValueOnce(false)
    broughtAsk.value = '年假怎么请？'
    const first = await open(0)
    expect([h.ask.mock.calls, first.get('textarea').element.value, broughtAsk.value]).toEqual([[['年假怎么请？']], '', ''])
    await open(0)
    expect(h.ask).toHaveBeenCalledTimes(1)
    broughtAsk.value = '年假怎么请？'
    expect((await open(0)).get('textarea').element.value).toBe('年假怎么请？')
    ai.problem.value = 'AI 助手暂不可用'
    broughtAsk.value = '机房巡检？'
    const w = await open(0)
    expect(h.ask).toHaveBeenCalledTimes(2)
    ai.problem.value = undefined
    await flushPromises()
    expect(w.get('textarea').element.value).toBe('机房巡检？')
  })

  it('新对话建得慢：问题先留在输入框里；这时离开又没建成的，回来填回输入框，不自动问；换了账号的不给', async () => {
    let done!: (ok: boolean) => void
    h.ask.mockImplementation(() => new Promise<boolean>((r) => (done = r)))
    broughtAsk.value = '年假怎么请？'
    const w = await open(0)
    expect(w.get('textarea').element.value).toBe('年假怎么请？')
    await click(w, '发送') // 等的时候再点不会再问
    w.unmount()
    done(false)
    await flushPromises()
    const back = await open(0)
    expect([back.get('textarea').element.value, leftAsk.value, h.ask.mock.calls.length]).toEqual(['年假怎么请？', undefined, 1])
    // 先回来、后失败的也填回
    await click(back, '发送')
    back.unmount()
    const again = await open(0)
    done(false)
    await flushPromises()
    expect(again.get('textarea').element.value).toBe('年假怎么请？')
    await click(again, '发送')
    again.unmount()
    session.engine.epoch = 2
    done(false)
    await flushPromises()
    expect([leftAsk.value, (await open(0)).get('textarea').element.value]).toEqual([undefined, ''])
    leftAsk.value = { question: '上一个人的', epoch: 1 }
    expect((await open(0)).get('textarea').element.value).toBe('')
    leftAsk.value = undefined
    session.engine.epoch = 1
    h.ask.mockReset()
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

  it('问文件库：新对话写明检索几个空间；打开以前的对话接着用它的模式和检索范围，出处点了在右侧显示、打开预览', async () => {
    aiMode.value = 'kb'
    const fresh = await open(0)
    expect([fresh.get('.pnh p').text(), fresh.get('.emp b').text(), fresh.get('.range').text()]).toEqual(['知识库问答 · 检索你有权限的 4 个空间', '想从文件库里找什么？', '/4'])
    const sources = [1, 2].map((no) => ({ no, file_id: 5600 + no, file_name: `制度${no}.pdf`, space_id: 3, space_name: '信息技术部空间', page: no, snippet: '……' }))
    const kb = msg('a1', 2, { ...answer, ai: { ...answer.ai!, feature: 'kb', kb: { space_ids: [3], space_count: 1 }, sources } })
    session.aiConvs.value = [{ ...chat, last_msg: kb }]
    session.activeMessages.value = [msg('q1', 1), kb]
    session.activeConvId.value = 3120
    const w = track(mount(AiPane, { attachTo: document.body }))
    await flushPromises()
    expect([aiMode.value, kbSpaces.value, w.get('.pnh p').text().split(' · ').at(-1)]).toEqual(['kb', [3], '检索指定的 1 个空间'])
    // 1K 及以上默认打开，收起后点出处再打开
    expect([w.findAll('.src').length, w.find('.src[aria-current]').exists()]).toEqual([2, false])
    await w.get('[aria-label="收起出处"]').trigger('click')
    expect(w.find('.srcs').exists()).toBe(false)
    await w.findAll('.cite')[1]!.trigger('click')
    expect([w.get('.src[aria-current]').attributes('aria-label'), w.findAll('.cite').map((c) => c.attributes('aria-pressed'))]).toEqual(['出处 2', ['false', 'true']])
    await w.get('.src[aria-current] .lnk').trigger('click')
    expect(h.source).toHaveBeenCalledWith(sources[1])
    // 后面又有一个没有出处的回答：不再显示上一个的
    session.activeMessages.value = [msg('q1', 1), kb, msg('q2', 3), { ...answer, id: 'a2', seq: 4 }]
    await flushPromises()
    expect(w.find('.srcs').exists()).toBe(false)
    tier.value = 'narrow'
    session.activeMessages.value = [msg('q1', 1), kb]
    await flushPromises()
    expect(w.find('.srcs').exists()).toBe(false)
  })

  it('会话上的最后一条只有摘要要用的内容：文字和出处不全，模式和检索范围照样认得出', async () => {
    const kb = msg('a1', 2, { ...answer, ai: { ...answer.ai!, feature: 'kb', kb: { space_ids: [3], space_count: 1 } } })
    session.aiConvs.value = [{ ...chat, last_msg: { ...kb, content: { text: '前 200 字' }, ai: { ...kb.ai!, sources: kb.ai!.sources?.slice(0, 1) } } }]
    session.activeMessages.value = []
    session.activeConvId.value = 3120
    const w = track(mount(AiPane, { attachTo: document.body }))
    await flushPromises()
    const shown = () => [aiMode.value, kbSpaces.value, w.get('.pnh p').text().split(' · ').at(-1)]
    expect(shown()).toEqual(['kb', [3], '检索指定的 1 个空间'])
    expect(w.text()).not.toContain('前 200 字') // 不当成消息显示
    session.activeMessages.value = [msg('q1', 1), kb]
    await flushPromises()
    expect(shown()).toEqual(['kb', [3], '检索指定的 1 个空间'])
  })

  it('刷新后资料晚到、回答还没到就切走再回来：模式和检索范围、副标题都不变', async () => {
    const kb = msg('a1', 2, { ...answer, ai: { ...answer.ai!, feature: 'kb', kb: { space_ids: [3], space_count: 1 } } })
    session.aiConvs.value = []
    session.activeMessages.value = []
    session.activeConvId.value = 3120
    const w = track(mount(AiPane, { attachTo: document.body }))
    await flushPromises()
    expect(aiMode.value).toBe('chat')
    session.aiConvs.value = [{ ...chat, last_msg: kb }]
    await flushPromises()
    expect([aiMode.value, w.get('.range').text(), w.get('.pnh p').text()]).toEqual(['kb', '3/4', expect.stringMatching(/^知识库问答 · .*检索指定的 1 个空间$/)])
    // 又问了一个，还没有回答
    session.aiConvs.value = [{ ...chat, last_msg: msg('q2', 3) }, { ...chat, id: 3121, last_msg: msg('x', 1, { conv_id: 3121 }) }]
    session.activeMessages.value = [msg('q1', 1), kb, msg('q2', 3)]
    session.activeConvId.value = 3121
    session.activeMessages.value = []
    await flushPromises()
    expect([aiMode.value, kbSpaces.value]).toEqual(['chat', []])
    session.activeConvId.value = 3120
    await flushPromises()
    expect([aiMode.value, kbSpaces.value, w.get('.pnh p').text()]).toEqual(['kb', [3], expect.stringMatching(/^知识库问答 · /)])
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
    expect(w.get('.mdl').text()).toContain('“报销”会从你的对话列表里移除，不能恢复。')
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
  // 在工作台双击示例问题，第二下会落到这里
  w.get('.hrw').element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 2 }))
  expect(h.open).toHaveBeenCalledTimes(1)
  await w.get('.clt button').trigger('click')
  expect(h.create).toHaveBeenCalledTimes(1)
  await w.findAll('.sgf button')[1]!.trigger('click')
  expect([aiMode.value, w.get('.sgf [aria-pressed=true]').text()]).toEqual(['kb', '知识库问答'])
})
