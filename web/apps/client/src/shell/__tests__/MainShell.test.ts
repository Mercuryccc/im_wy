import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import ChatPane from '../../chat/ChatPane.vue'
import { im } from '../../client'
import ConversationList from '../../conversations/ConversationList.vue'
import { aiStatus } from '../../im/ai'
import { activeConvId, dissolveGroup, view } from '../../im/session'
import { imageViewerOpen, transferPanelReachable } from '../../im/transfers'
import { closePreview, openPreview } from '../../preview/state'
import MainShell from '../MainShell.vue'
import { member, track, useFakeLayout } from '../../test/support'

// 外壳带进来的模块多，加载时各自登记回调：on 开头的都给空的
vi.mock('../../client', () => ({
  APP_VERSION: '0.1.0',
  im: new Proxy({ state: 'anonymous', convs: { get: vi.fn(), members: vi.fn() } } as Record<string, unknown>, {
    get: (o, key) => o[key as string] ?? (/^on[A-Z]/.test(String(key)) ? () => () => {} : undefined),
  }),
}))
vi.mock('../../im/session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../im/session')>()
  const { ref } = await import('vue')
  // 换会话、换页面只看外壳的反应，不真的去取消息
  const view = ref('messages')
  return { ...actual, unlistedGroups: ref([{ id: 7, type: 'group', name: '丙群' }]), meId: ref(9), view, activeConvId: ref(1), activeConversation: ref({ id: 1 }), openSearch: () => (view.value = 'search'), dissolveGroup: vi.fn() }
})

useFakeLayout(800)

const NAMES: Record<number, string> = { 1: '甲群', 2: '乙群' }

/** 机器人页里有没有还没复制的地址。 */
const unsaved = ref(false)
const stay = vi.fn()
const RobotPanel = {
  props: ['convId', 'manager'],
  setup(_: unknown, { expose }: { expose: (x: object) => void }) {
    expose({ unsaved, count: 1, load: () => {}, back: () => false, stay })
    return () => null
  },
}

/** 只留外壳、群设置抽屉和确认弹窗，其余的子组件换成空壳。 */
function open(stubs = {}) {
  return track(mount(MainShell, { shallow: true, global: { stubs: { GroupSettingsDrawer: false, ImDialog: false, RobotPanel, ...stubs } }, attachTo: document.body }))
}

type Wrapper = ReturnType<typeof open>

async function groupSettings(w: Wrapper, convId: number): Promise<void> {
  w.findComponent(ConversationList).vm.$emit('groupSettings', convId)
  await flushPromises()
}

const button = (w: Wrapper, selector: string, text: string) => w.findAll(selector).find((b) => b.text().includes(text))!

describe('群设置抽屉', () => {
  beforeEach(() => {
    unsaved.value = false
    view.value = 'messages'
    activeConvId.value = 1
    vi.mocked(im.convs.get).mockReset()
    vi.mocked(im.convs.get).mockImplementation(async (id) => ({
      id, type: 'group', name: NAMES[id], owner_id: 9, role: 'owner', status: 'active', member_count: id + 1, max_seq: 1, joined_seq: 0, read_seq: 1,
      unread: 0, pinned: false, muted: false, created_at: '2026-12-01T00:00:00.000Z',
    }))
    vi.mocked(im.convs.members).mockReset()
    vi.mocked(im.convs.members).mockImplementation(async (id) => ({
      items: [member(9, '王强', 'owner'), member(12, '赵磊'), member(21, '李娜')].slice(0, id + 1),
    }))
    vi.mocked(dissolveGroup).mockReset()
    vi.mocked(dissolveGroup).mockResolvedValue(true)
  })

  it('甲群的没关就点乙群：标题、人数、解散确认和解散的群都是乙群', async () => {
    const w = open()
    await groupSettings(w, 1)
    expect(w.get('#gs-title').text()).toContain('甲群')
    expect(w.get('.drh .num').text()).toContain('2 人')

    await groupSettings(w, 2)
    expect(w.get('#gs-title').text()).toContain('乙群')
    expect(w.get('.drh .num').text()).toContain('3 人')
    expect(vi.mocked(im.convs.members)).toHaveBeenLastCalledWith(2)

    await button(w, '[role="tab"]', '设置').trigger('click')
    await button(w, '.dz .btn', '解散群聊').trigger('click')
    expect(w.get('.mdl').text()).toContain('解散“乙群”')
    await button(w, '.mdf .btn', '解散').trigger('click')
    await flushPromises()
    expect(vi.mocked(dissolveGroup).mock.calls).toEqual([[2]])
    expect(w.find('#gs-title').exists()).toBe(false)
  })

  it('有还没复制的地址就换群：先问，回去复制时还是甲群，仍然关闭才换成乙群', async () => {
    const w = open()
    await groupSettings(w, 1)
    unsaved.value = true
    await groupSettings(w, 2)
    expect([w.get('#gs-title').text(), w.get('.mdl').text()]).toEqual([expect.stringContaining('甲群'), expect.stringContaining('还没有复制')])
    await button(w, '.mdf .btn', '回去复制').trigger('click')
    expect([w.get('#gs-title').text(), w.find('.mdl').exists()]).toEqual([expect.stringContaining('甲群'), false])
    await groupSettings(w, 2)
    await button(w, '.mdf .btn', '仍然关闭').trigger('click')
    await flushPromises()
    expect(w.get('#gs-title').text()).toContain('乙群')
  })

  it('要问的时候先收起机器人页自己的框；在选人页点“回去复制”直接回到机器人页', async () => {
    const w = open()
    await groupSettings(w, 1)
    unsaved.value = true
    await button(w, 'button', '添加成员').trigger('click')
    expect(w.find('[role="tab"]').exists()).toBe(false)
    stay.mockClear()
    activeConvId.value = 2
    await flushPromises()
    expect([stay.mock.calls.length, w.findAll('.mdl').length]).toEqual([1, 1])
    await button(w, '.mdf .btn', '回去复制').trigger('click')
    expect(w.get('[role="tab"][aria-selected="true"]').text()).toContain('群机器人')
  })

  it('退出群聊：有没复制的地址时，确认框里写明不能自己重置', async () => {
    vi.mocked(im.convs.get).mockImplementation(async (id) => ({
      id, type: 'group', name: '甲群', owner_id: 12, role: 'admin', status: 'active', member_count: 2, max_seq: 1, joined_seq: 0, read_seq: 1,
      unread: 0, pinned: false, muted: false, created_at: '2026-12-01T00:00:00.000Z',
    }))
    const w = open()
    await groupSettings(w, 1)
    await button(w, '[role="tab"]', '设置').trigger('click')
    await button(w, '.dz .btn', '退出群聊').trigger('click')
    expect(w.get('.mdl').text()).not.toContain('还没有复制')
    unsaved.value = true
    await nextTick()
    expect(w.get('.mdl').text()).toContain('机器人的新地址或密钥还没有复制，退出后不能再查看，也不能自己重置。')
  })

  it.each([
    ['换会话', () => (activeConvId.value = 2)],
    ['换页面', () => (view.value = 'contacts')],
    ['打开搜索', () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true }))],
  ])('从聊天标题栏打开，%s：没有未复制的直接关，有就先问', async (_, leave) => {
    const w = open()
    const fromChat = async () => {
      view.value = 'messages'
      activeConvId.value = 1
      await nextTick()
      w.findComponent(ChatPane).vm.$emit('groupSettings', 1, 'settings')
      await flushPromises()
    }
    await fromChat()
    expect(w.get('[role="tab"][aria-selected="true"]').text()).toBe('设置')
    leave()
    await flushPromises()
    expect(w.find('#gs-title').exists()).toBe(false)
    await fromChat()
    unsaved.value = true
    leave()
    await flushPromises()
    expect([w.find('#gs-title').exists(), w.get('.mdl').text()]).toEqual([true, expect.stringContaining('还没有复制')])
  })
})

it('从列表移除了的群交给会话列表，搜索时找得到', () => {
  view.value = 'messages'
  expect(open().getComponent(ConversationList).props('unlistedGroups')?.map((g) => g.name)).toEqual(['丙群'])
})

it('预览文件库的文件：开着面板时标题栏不放按钮，焦点跟着换；聊天文件没有', async () => {
  aiStatus.value = { features: [] } as never
  const FileAsk = { emits: ['close'], template: '<textarea id="file-ask" />' }
  const w = open({ FilePreview: { template: '<div><slot name="tools" /><slot name="ask" /></div>' }, FileAsk })
  openPreview({ file: { id: 1 } })
  await nextTick()
  expect([w.find('#ask-file').exists(), w.find('#file-ask').exists()]).toEqual([false, false])
  openPreview({ file: { id: 2, name: 'a.pdf' }, library: true })
  await nextTick()
  if (w.find('#ask-file').exists()) await w.get('#ask-file').trigger('click') // 窄窗口默认收起
  await flushPromises()
  expect([w.find('#ask-file').exists(), w.find('#file-ask').exists()]).toEqual([false, true])
  w.getComponent(FileAsk).vm.$emit('close')
  await flushPromises()
  expect([w.find('#file-ask').exists(), document.activeElement?.id]).toEqual([false, 'ask-file'])
  await w.get('#ask-file').trigger('click')
  await flushPromises()
  expect(document.activeElement?.id).toBe('file-ask')
  closePreview()
  aiStatus.value = undefined
})

it('传输列表看不看得到：只有消息页打开着会话、没有预览、大图盖着时', async () => {
  view.value = 'messages'
  open()
  const seen = [transferPanelReachable.value]
  openPreview({ file: { id: 1 } })
  await nextTick()
  seen.push(transferPanelReachable.value)
  closePreview()
  imageViewerOpen.value = true
  await nextTick()
  seen.push(transferPanelReachable.value)
  imageViewerOpen.value = false
  view.value = 'files'
  await nextTick()
  seen.push(transferPanelReachable.value)
  view.value = 'messages'
  await nextTick()
  expect([...seen, transferPanelReachable.value]).toEqual([true, false, false, false, true])
})
