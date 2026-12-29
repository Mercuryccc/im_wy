import { beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { OrgContact, SearchFileHit, SearchMessageHit, SearchNoticeHit } from '@im/protocol'
import { customTimeRange, formatResultTime, presetTimeRange, type SearchBucket, type SearchSnapshot, type SearchStatus, type StoredMessage } from '@im/core'
import { contact, track } from '../../test/support'

// 搜索页从 session 拿关键词、会话范围、调度器和各种动作：整个换成本文件里的假货（本人固定是王强 9）
const fake = vi.hoisted(() => ({
  listeners: new Set<(snapshot: unknown) => void>(),
  searcher: {
    current: undefined as unknown,
    search: vi.fn(),
    cancel: vi.fn(),
    loadMore: vi.fn(async () => {}),
  },
  /** 会话列表里的会话。 */
  convs: [] as Array<{ id: number; type: string; name?: string; peer_user?: { id: number; display_name: string }; max_seq: number; status?: string; member_count?: number; readonly_reason?: string }>,
  unlisted: [] as Array<{ id: number; type: string; name?: string; member_count?: number; status?: string; max_seq: number }>,
  contacts: [] as OrgContact[],
  bookSearch: vi.fn(),
  loadMessageContext: vi.fn<(...args: unknown[]) => Promise<unknown>>(),
  locateMessage: vi.fn(async () => {}),
  ensureConversation: vi.fn(async () => {}),
  openDirect: vi.fn(async () => {}),
  openConversation: vi.fn(async () => {}),
  goFiles: vi.fn(),
  goNotices: vi.fn(),
  blocked: vi.fn(() => false),
  openPreview: vi.fn(),
  downloadFile: vi.fn(async () => true),
}))

vi.mock('../../im/session', async () => {
  const { customRef, computed, ref } = await import('vue')
  const names: Record<number, string> = { 9: '王强', 21: '李娜', 17: '张伟' }
  return {
    searchKeyword: ref(''),
    searchConvId: ref(0),
    searcher: {
      get current() {
        return fake.searcher.current
      },
      subscribe: (listener: (snapshot: unknown) => void) => {
        fake.listeners.add(listener)
        return () => {
          fake.listeners.delete(listener)
        }
      },
      search: fake.searcher.search,
      cancel: fake.searcher.cancel,
      loadMore: fake.searcher.loadMore,
    },
    aiAppId: computed(() => undefined),
    avatarOf: () => undefined,
    book: { search: fake.bookSearch, dept: () => undefined },
    bookTick: computed(() => 0),
    connection: ref('online'),
    convEntries: customRef(() => ({ get: () => fake.convs.map((conv) => ({ kind: 'conv' as const, conv, unread: 0 })), set: () => undefined })),
    unlistedGroups: computed(() => fake.unlisted),
    convDisplay: (entry: { conv: { name?: string; peer_user?: { display_name: string } } }) => ({
      title: entry.conv.name ?? entry.conv.peer_user?.display_name ?? '',
      preview: '',
      time: 0,
      mention: false,
    }),
    conversationOf: (id: number) => fake.convs.find((c) => c.id === id),
    conversationPeople: vi.fn(async () => []),
    ensureConversation: fake.ensureConversation,
    loadMessageContext: fake.loadMessageContext,
    locateMessage: fake.locateMessage,
    meId: computed(() => 9),
    names: computed(() => ({ nameOf: (id: number) => names[id], roleOf: () => undefined })),
    openDirect: fake.openDirect,
    openConversation: fake.openConversation,
  }
})

vi.mock('../../im/direct', () => ({ needsServer: (name: string) => name, blockedOffline: fake.blocked }))
vi.mock('../../files/state', () => ({ go: fake.goFiles }))
vi.mock('../../notices/route', () => ({ go: fake.goNotices }))
vi.mock('../../im/transfers', () => ({ downloadFile: fake.downloadFile }))
vi.mock('../../preview/state', () => ({ openPreview: fake.openPreview }))

import { connection, searchConvId, searchKeyword } from '../../im/session'
import FilterPick from '../FilterPick.vue'
import SearchPane from '../SearchPane.vue'

const S = '\uE000'
const E = '\uE001'
const KW = '评审'
/** 一小时前：一定是“今天”；期望的时间用同一个函数算。 */
const AT = Date.now() - 3_600_000
const AT_TEXT = formatResultTime(AT)

function bucket<T>(items: T[] = [], partial: Partial<SearchBucket<T>> = {}): SearchBucket<T> {
  return {
    status: 'ready',
    items,
    total: items.length,
    totalCapped: false,
    nextCursor: undefined,
    loadingMore: false,
    moreError: undefined,
    degraded: false,
    scanned: undefined,
    suggest: [],
    error: undefined,
    local: false,
    fallback: undefined,
    ...partial,
  }
}

function snap(partial: Partial<SearchSnapshot> = {}, keyword = KW): SearchSnapshot {
  return { keyword, messages: bucket<SearchMessageHit>(), files: bucket<SearchFileHit>(), spaces: bucket<SearchFileHit>(), notices: bucket<SearchNoticeHit>(), ...partial }
}

function emit(snapshot: SearchSnapshot): void {
  fake.searcher.current = snapshot
  for (const listener of fake.listeners) listener(snapshot)
}

function hit(partial: Partial<SearchMessageHit['message']> & { conv_id: number; seq: number; sender_id: number }): SearchMessageHit {
  return {
    message: {
      id: `m${partial.seq}`,
      sender_kind: 'user',
      kind: 'text',
      content: { text: '明天上午十点评审，地点三楼 301，记得带电脑。' },
      hlc: String((BigInt(AT) << 16n) | BigInt(partial.seq)),
      created_at: new Date(AT).toISOString(),
      origin: 'online',
      ...partial,
    },
    highlight: `明天的${S}${KW}${E}记得来`,
  }
}

function fileHit(partial: Partial<SearchFileHit> & { id: number; name: string }): SearchFileHit {
  return { file: { id: partial.id, name: partial.name, size: 180 * 1024, mime: 'application/pdf' }, name_highlight: partial.name, ...partial }
}

function stored(convId: number, seq: number, senderId: number, text: string): StoredMessage {
  return {
    conv_id: convId,
    seq,
    id: `m${seq}`,
    sender_kind: senderId ? 'user' : 'system',
    sender_id: senderId,
    kind: 'text',
    content: { text },
    hlc: String((BigInt(AT) << 16n) | BigInt(seq)),
    created_at: new Date(AT).toISOString(),
  }
}

const groupConv = { id: 1024, type: 'group', name: '信息技术部', max_seq: 400 }
const directConv = { id: 2048, type: 'direct', peer_user: { id: 17, display_name: '张伟' }, max_seq: 40 }

function mountPane() {
  return track(mount(SearchPane, { attachTo: document.body }))
}

beforeEach(() => {
  vi.clearAllMocks()
  fake.listeners.clear()
  fake.searcher.current = snap({}, '')
  searchKeyword.value = ''
  searchConvId.value = 0
  connection.value = 'online'
  fake.convs.splice(0, fake.convs.length, groupConv, directConv, { id: 1030, type: 'group', name: '项目周会', max_seq: 20 })
  fake.contacts.splice(0, fake.contacts.length, contact({ id: 21, display_name: '李娜' }), contact({ id: 17, display_name: '张伟' }))
  fake.bookSearch.mockImplementation((q: string) => fake.contacts.filter((c) => c.display_name.includes(q)))
  fake.loadMessageContext.mockResolvedValue([])
})

describe('搜索页', () => {
  it('没有关键词时说明搜什么；会话内搜索写明在哪个会话里，也没有联系人、公告页签', async () => {
    const wrapper = mountPane()
    expect(wrapper.find('.sqb').text()).toContain('搜索聊天记录和文件')
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual(['消息', '文件', '联系人', '公告'])
    searchConvId.value = 1024
    await nextTick()
    expect(wrapper.find('.sqb').text()).toContain('在“信息技术部”里搜索')
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual(['消息', '文件'])
    // 关键词为空也交给调度器：由它把结果清掉（它不会发请求，见 @im/core 的 search.test.ts）
    expect(fake.searcher.search).toHaveBeenLastCalledWith(expect.objectContaining({ keyword: '', convId: 1024 }))
  })

  it('关键词、会话范围、发送人、时间变成一次搜索；默认最近 30 天', async () => {
    mountPane()
    searchKeyword.value = ' 评审 '
    await nextTick()
    expect(fake.searcher.search).toHaveBeenLastCalledWith({ keyword: ' 评审 ', convId: undefined, senderId: undefined, ...presetTimeRange('30d') })
    searchConvId.value = 1024
    await nextTick()
    expect(fake.searcher.search).toHaveBeenLastCalledWith({ keyword: ' 评审 ', convId: 1024, senderId: undefined, ...presetTimeRange('30d') })
  })

  it('关键词超过 100 个字：提示删短，不列结果、不显示数量', () => {
    searchKeyword.value = '字'.repeat(101)
    const wrapper = mountPane()
    expect(wrapper.find('.sqb').text()).toContain('关键词最多 100 个字')
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual(['消息', '文件', '联系人', '公告'])
    expect(wrapper.find('.info.ctx').exists()).toBe(false)
    expect(wrapper.find('.sqi').classes()).toContain('is-err')
  })

  it('消息结果：会话名、发送人、时间、高亮片段；默认选中第一条，右侧是命中前后的聊天', async () => {
    fake.loadMessageContext.mockResolvedValue([
      stored(1024, 355, 17, '前一条'),
      stored(1024, 356, 21, '明天上午十点评审，地点三楼 301'),
      stored(1024, 357, 9, '收到'),
    ])
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap({ messages: bucket([hit({ conv_id: 1024, seq: 356, sender_id: 21 }), hit({ conv_id: 2048, seq: 12, sender_id: 17 })]) }))
    await flushPromises()

    const rows = wrapper.findAll('[role="option"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.find('.cb').text()).toBe(`信息技术部李娜${AT_TEXT}明天的评审记得来`)
    expect(rows[0]!.find('mark').text()).toBe('评审')
    expect(rows[1]!.find('.cb').text()).toBe(`张伟单聊${AT_TEXT}明天的评审记得来`)
    expect(rows[0]!.attributes('aria-selected')).toBe('true')
    expect(rows[1]!.attributes('aria-selected')).toBe('false')
    expect(wrapper.find('.sqe').text()).toBe('共 2 条消息 · 按时间从近到远 · 点一条在右侧看前后的聊天')
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual(['消息2', '文件0', '联系人0', '公告0'])

    expect(fake.loadMessageContext).toHaveBeenCalledWith(1024, 356)
    const ctx = wrapper.find('.info.ctx')
    expect(ctx.find('.inh h2').text()).toBe('信息技术部')
    expect(ctx.findAll('.bub').map((b) => b.text())).toEqual(['前一条', '明天上午十点评审，地点三楼 301', '收到'])
    expect(ctx.find('.bub.hit mark').text()).toBe('评审')
    expect(ctx.findAll('.mine')).toHaveLength(1)
    // 另一个会话的结果不算“这个会话里的其他结果”
    expect(ctx.find('.cxo .sech').text()).toBe('这个会话里的其他结果0 条')
  })

  it('点另一条：选中并换成它的上下文；“其他结果”能切回去；“定位到聊天”跳到聊天区的那条消息', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(
      snap({
        messages: bucket([
          hit({ conv_id: 1024, seq: 356, sender_id: 21 }),
          hit({ conv_id: 1024, seq: 300, sender_id: 17 }),
          hit({ conv_id: 2048, seq: 12, sender_id: 17 }),
        ]),
      }),
    )
    await flushPromises()
    const rows = wrapper.findAll('[role="option"]')
    await rows[2]!.trigger('click')
    await flushPromises()
    expect(rows[2]!.attributes('aria-selected')).toBe('true')
    expect(rows[0]!.attributes('aria-selected')).toBe('false')
    expect(fake.loadMessageContext).toHaveBeenLastCalledWith(2048, 12)
    expect(wrapper.find('.info.ctx .inh h2').text()).toBe('张伟')

    await wrapper.find('.info.ctx .btn-p').trigger('click')
    expect(fake.locateMessage).toHaveBeenCalledWith(2048, 12, 'm12')

    // 回到群里的第一条：同一个会话的另一条结果列在“其他结果”里，点它切过去
    await rows[0]!.trigger('click')
    await flushPromises()
    const other = wrapper.find('.info.ctx .sm1')
    expect(other.find('small').text()).toBe(`张伟 · ${AT_TEXT}`)
    await other.trigger('click')
    expect(rows[1]!.attributes('aria-selected')).toBe('true')
  })

  it('列表里的 ↑ ↓ 移动选中项', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap({ messages: bucket([hit({ conv_id: 1024, seq: 356, sender_id: 21 }), hit({ conv_id: 2048, seq: 12, sender_id: 17 })]) }))
    await flushPromises()
    const rows = wrapper.findAll('[role="option"]')
    await rows[0]!.trigger('keydown', { key: 'ArrowDown' })
    expect(rows[1]!.attributes('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(rows[1]!.element)
  })

  it('搜到了但是没有结果：空态；会话内搜索退回 MySQL 时另加一条提示', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap())
    await flushPromises()
    expect(wrapper.find('.sqb').text()).toContain('没有找到消息')
    expect(wrapper.find('.sqb').text()).toContain('没有找到包含“评审”的消息')
    expect(wrapper.find('.info.ctx').exists()).toBe(false)

    emit(snap({ messages: bucket([hit({ conv_id: 1024, seq: 356, sender_id: 21 })], { degraded: true, scanned: 10000 }) }))
    await flushPromises()
    expect(wrapper.find('.note.s-info').text()).toBe('搜索服务暂不可用。只搜索了这个会话最近 1 万条消息')
  })

  it.each<[SearchStatus, Partial<Omit<SearchBucket<SearchMessageHit>, 'items'>>, string]>([
    ['too-broad', { suggest: ['conv_id'] }, '结果过多，请缩小范围。可以限定会话'],
    ['unavailable', {}, '搜索服务暂不可用。会话内搜索仍然可用'],
    ['rate-limited', {}, '搜索过于频繁'],
    ['not-member', {}, '只能搜索你参与的会话'],
    ['failed', { error: '网络开小差了' }, '网络开小差了'],
  ])('状态 %s：显示对应的提示', async (status, patch, text) => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap({ messages: bucket<SearchMessageHit>([], { status, ...patch }) }))
    await flushPromises()
    expect(wrapper.find('.sqb').text()).toContain(text)
    expect(wrapper.find('[role="option"]').exists()).toBe(false)
  })

  it('搜索出错：点“重试”、在关键词框里按回车都再搜一次；输入法选字按的回车不算', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap({ messages: bucket<SearchMessageHit>([], { status: 'failed', error: '网络开小差了' }) }))
    await flushPromises()
    const calls = () => fake.searcher.search.mock.calls.length
    const before = calls()
    await wrapper.findAll('.note .btn').find((b) => b.text() === '重试')!.trigger('click')
    expect([calls(), fake.searcher.search.mock.lastCall![0]]).toEqual([before + 1, expect.objectContaining({ keyword: KW })])
    const input = wrapper.get('.sqi input')
    await input.trigger('keydown', { key: 'Enter', isComposing: true })
    expect(calls()).toBe(before + 1)
    await input.trigger('keydown', { key: 'Enter' })
    expect(calls()).toBe(before + 2)
    // 再搜也一样的不给重试
    emit(snap({ messages: bucket<SearchMessageHit>([], { status: 'too-broad' }) }))
    await flushPromises()
    expect(wrapper.find('.note .btn').exists()).toBe(false)
  })

  it('文件页签：聊天文件、文件库文件分组显示，带正文里的命中片段', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(
      snap({
        files: bucket([
          fileHit({
            id: 5200,
            name: `V1 技术设计${S}评审${E}意见.docx`,
            conv_id: 1024,
            msg_id: 'm20',
            seq: 20,
            sender_kind: 'user',
            sender_id: 17,
            sent_at: new Date(AT).toISOString(),
            content_highlights: [`第 3 页：${S}评审${E}意见如下`],
          }),
        ]),
        spaces: bucket(
          [fileHit({ id: 5601, name: '评审会议纪要.pdf', space_id: 3, entry_id: 9, path: '技术方案/评审', modified_by: 21, modified_at: new Date(AT).toISOString() })],
          { total: 1 },
        ),
      }),
    )
    await flushPromises()
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual(['消息0', '文件2', '联系人0', '公告0'])
    await wrapper.findAll('[role="tab"]')[1]!.trigger('click')

    expect(wrapper.findAll('.sq-gl').map((h) => h.text())).toEqual(['聊天文件', '文件库文件'])
    const rows = wrapper.findAll('.rf')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.find('.cb').text()).toBe(`V1 技术设计评审意见.docx信息技术部 · 张伟 · ${AT_TEXT} · 180 KB正文第 3 页：评审意见如下`)
    expect(rows[0]!.find('.cn mark').text()).toBe('评审')
    expect(rows[0]!.find('.fi').classes()).toContain('doc')
    expect(rows[1]!.find('.cb').text()).toBe(`评审会议纪要.pdf技术方案/评审 · 李娜 · ${AT_TEXT} · 180 KB`)
    expect(rows[1]!.find('.fi').classes()).toContain('pdf')
    expect(rows[0]!.findAll('.fa button').map((b) => b.text())).toEqual(['预览', '定位', '下载'])
    await rows[0]!.findAll('.fa button')[1]!.trigger('click')
    expect(fake.locateMessage).toHaveBeenLastCalledWith(1024, 20, 'm20')
    await rows[0]!.findAll('.fa button')[2]!.trigger('click')
    expect(fake.downloadFile).toHaveBeenLastCalledWith(expect.objectContaining({ id: 5200 }))
    await rows[0]!.findAll('.fa button')[0]!.trigger('click')
    // 大小由预览自己写，这里不带
    expect(fake.openPreview).toHaveBeenLastCalledWith({ file: expect.objectContaining({ id: 5200 }), info: `信息技术部 · 张伟 · ${AT_TEXT}`, library: false })
    fake.blocked.mockReturnValueOnce(true)
    await rows[1]!.findAll('.fa button')[1]!.trigger('click')
    expect(fake.blocked).toHaveBeenLastCalledWith('文件库')
    expect(fake.goFiles).not.toHaveBeenCalled()
    await rows[1]!.findAll('.fa button')[1]!.trigger('click')
    expect(fake.goFiles).toHaveBeenLastCalledWith({ at: 'entry', spaceId: 3, entryId: 9 })
    expect(wrapper.find('.info.ctx').exists()).toBe(false)
  })

  it('联系人页签：通讯录里的人和会话列表里的群，点一行就打开', async () => {
    searchKeyword.value = '项目'
    const wrapper = mountPane()
    await wrapper.findAll('[role="tab"]')[2]!.trigger('click')
    expect(wrapper.find('[aria-label="群聊"]').text()).toContain('项目周会')
    expect(wrapper.find('[aria-label="群聊"]').text()).toContain('0 人 · 群聊')
    await wrapper.find('[aria-label="群聊"] button').trigger('click')
    expect(fake.openConversation).toHaveBeenCalledWith(1030)

    // 从列表移除了的群也搜得到
    fake.unlisted.push({ id: 1099, type: 'group', name: '安静的群', member_count: 3, status: 'active', max_seq: 0 })
    searchKeyword.value = '安静'
    await nextTick()
    expect(wrapper.find('[aria-label="群聊"]').text()).toContain('3 人 · 群聊')
    await wrapper.find('[aria-label="群聊"] button').trigger('click')
    expect(fake.openConversation).toHaveBeenLastCalledWith(1099)

    searchKeyword.value = '李'
    await nextTick()
    expect(wrapper.find('[aria-label="联系人"]').text()).toContain('李娜')
    expect(wrapper.find('[aria-label="联系人"]').text()).toContain('发消息')
    await wrapper.find('[aria-label="联系人"] button').trigger('click')
    expect(fake.openDirect).toHaveBeenCalledWith(21)

    fake.contacts.push(contact({ id: 9, display_name: '王强' }))
    searchKeyword.value = '王强'
    await nextTick()
    expect(wrapper.find('[aria-label="联系人"] .lk').text()).toBe('文件传输助手') // 自己
  })

  const noticeHit = (id: number, patch: Partial<SearchNoticeHit> = {}): SearchNoticeHit => ({
    notice_id: id,
    title: '评审安排',
    title_highlight: `${S}评审${E}安排`,
    body_highlights: [`周五下午${S}评审${E}方案`],
    publisher_id: 21,
    published_at: new Date(AT).toISOString(),
    important: false,
    ...patch,
  })
  const noticeTab = async () => {
    const wrapper = mountPane()
    await wrapper.findAll('[role="tab"]')[3]!.trigger('click')
    return wrapper
  }

  it('公告页签：标题和正文高亮、重要标记、发布人和时间、数量；点一条打开公告详情；能加载更多', async () => {
    searchKeyword.value = KW
    const wrapper = await noticeTab()
    emit(snap({ notices: bucket([noticeHit(88, { important: true }), noticeHit(87, { publisher_id: 404, body_highlights: undefined })], { total: 60, nextCursor: 'c2' }) }))
    await flushPromises()
    expect(wrapper.findAll('[role="tab"]')[3]!.text()).toBe('公告60')
    expect(wrapper.find('.sqn').text()).toBe('只搜索发给你的和你发布的公告')
    const rows = wrapper.findAll('.nhr')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.findAll('mark').map((m) => m.text())).toEqual(['评审', '评审'])
    expect(rows[0]!.text()).toContain('重要公告')
    expect(rows[0]!.text()).toContain('周五下午评审方案')
    expect(rows[0]!.find('small').text()).toBe(`李娜 · ${AT_TEXT}`)
    // 看不到发布人的名字时只写时间
    expect(rows[1]!.text()).not.toContain('重要公告')
    expect(rows[1]!.find('small').text()).toBe(AT_TEXT)
    fake.blocked.mockReturnValueOnce(true)
    await rows[1]!.trigger('click')
    expect(fake.blocked).toHaveBeenLastCalledWith('公告')
    expect(fake.goNotices).not.toHaveBeenCalled()
    await rows[1]!.trigger('click')
    expect(fake.goNotices).toHaveBeenCalledWith({ at: 'detail', id: 87 })
    await wrapper.find('.sq-more').trigger('click')
    expect(fake.searcher.loadMore).toHaveBeenCalledWith('notices')
  })

  it('公告搜不了时说清楚：服务不可用、连不上服务器、选了发送人', async () => {
    searchKeyword.value = KW
    const wrapper = await noticeTab()
    const text = () => wrapper.find('.sqb').text()
    emit(snap({ notices: bucket<SearchNoticeHit>([], { status: 'unavailable' }) }))
    await flushPromises()
    expect(text()).toContain('搜索服务暂不可用')
    expect(text()).toContain('现在不能搜公告')
    expect(text()).not.toContain('会话内搜索')
    connection.value = 'reconnecting'
    emit(snap({ notices: bucket<SearchNoticeHit>([], { status: 'failed', error: '搜索没有完成，请稍后再试' }) }))
    await flushPromises()
    expect(text()).toContain('连不上服务器，现在不能搜公告')
    connection.value = 'online'
    wrapper.findAllComponents(FilterPick)[1]!.vm.$emit('update:modelValue', 21)
    await flushPromises()
    expect(text()).toContain('选了发送人时不搜公告')
    expect(wrapper.find('.nhr').exists()).toBe(false)
  })

  it('筛选里的“会话”选一个会话：搜索限定到它，并记到 session 的会话范围里', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    await wrapper.find('.flt button.ipt').trigger('click')
    await flushPromises()
    const option = [...document.body.querySelectorAll<HTMLElement>('[role="option"]')].find((o) => o.textContent?.includes('项目周会'))
    option!.click()
    await flushPromises()
    expect(searchConvId.value).toBe(1030)
    expect(fake.searcher.search).toHaveBeenLastCalledWith(expect.objectContaining({ convId: 1030 }))
    expect(wrapper.find('.flt button.ipt').text()).toBe('项目周会')
  })

  it('自定义时间填错时不搜，提示改日期；两个都不填是全部时间', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    await wrapper.find('select').setValue('custom')
    const dates = wrapper.findAll('input[type="date"]')
    // 没填的显示名称，说明和日期框在一起；点进去、填好以后照浏览器的显示
    const names = () => wrapper.findAll('.sqr .ph').map((p) => p.text())
    expect([names(), wrapper.get('.sqr .sq-dh').text()]).toEqual([['起始日期', '截止日期'], '两个日期都不填就是全部时间'])
    await dates[0]!.trigger('focus')
    expect(names()).toEqual(['截止日期'])
    await dates[0]!.trigger('blur')
    expect(names()).toEqual(['起始日期', '截止日期'])
    await dates[0]!.setValue('2026-12-20')
    await dates[1]!.setValue('2026-12-01')
    // 只填了起始日期时搜了一次；截止日期一填变成起始晚于截止，就不再搜
    expect(fake.searcher.search).toHaveBeenLastCalledWith({ keyword: KW, convId: undefined, senderId: undefined, ...customTimeRange('2026-12-20', '') })
    const calls = fake.searcher.search.mock.calls.length
    expect(fake.searcher.cancel).toHaveBeenCalled()
    expect(wrapper.find('.sqb').text()).toContain('时间范围不对')
    expect(names()).toEqual([])
    expect(wrapper.find('.sq-dh').text()).toBe('日期不对，或者起始日期晚于截止日期')
    expect(fake.searcher.search.mock.calls.length).toBe(calls)

    await dates[0]!.setValue('')
    await dates[1]!.setValue('')
    expect(fake.searcher.search).toHaveBeenLastCalledWith({ keyword: KW, convId: undefined, senderId: undefined })
  })

  it('结果里有不在会话列表里的会话：去取它的资料；取到之前这一行只写“会话”', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    expect(fake.ensureConversation).not.toHaveBeenCalled()
    emit(snap({ messages: bucket([hit({ conv_id: 9900, seq: 5, sender_id: 21 }), hit({ conv_id: 1024, seq: 356, sender_id: 21 })]) }))
    await flushPromises()
    expect(fake.ensureConversation).toHaveBeenCalledExactlyOnceWith(9900)
    expect(wrapper.findAll('[role="option"] .cn').map((n) => n.text())).toEqual(['会话', '信息技术部'])
  })

  it('在不在会话列表里的会话里搜：去取它的资料，“会话”筛选不写“全部会话”', async () => {
    searchConvId.value = 5555
    searchKeyword.value = KW
    const wrapper = mountPane()
    await flushPromises()
    expect(fake.ensureConversation).toHaveBeenCalledExactlyOnceWith(5555)
    expect(wrapper.findAll('.flt button.ipt').map((b) => b.text())).toEqual(['这个会话', '全部'])
  })

  it('“会话”筛选里，不在里面的群写明原因，不写“0 人”', async () => {
    const group = { type: 'group', max_seq: 1, member_count: 0 }
    fake.convs = [
      { ...group, id: 1, name: '在的群', status: 'active', member_count: 11 },
      { ...group, id: 2, name: '退出的群', status: 'left', readonly_reason: 'left' },
      { ...group, id: 3, name: '解散的群', status: 'dissolved', readonly_reason: 'dissolved' },
    ]
    searchKeyword.value = KW
    const wrapper = mountPane()
    await flushPromises()
    const { source } = wrapper.findAllComponents(FilterPick)[0]!.props() as { source: (q: string) => Array<{ hint?: string }> }
    expect(source('').map((o) => o.hint)).toEqual(['11 人', '你已退出该群聊', '该群聊已解散'])
  })

  it('停在“联系人”“公告”时限定会话：换到“消息”，不留着全部联系人；停在“文件”的不动', async () => {
    searchKeyword.value = '李'
    const wrapper = mountPane()
    const tabs = () => wrapper.findAll('[role="tab"]').map((t) => [t.text().slice(0, 2), t.attributes('aria-selected'), t.attributes('tabindex')])
    const choose = async (tab: number) => {
      searchConvId.value = 0
      await nextTick()
      await wrapper.findAll('[role="tab"]')[tab]!.trigger('click')
      searchConvId.value = 1024
      await nextTick()
    }
    await choose(2)
    expect(tabs()).toEqual([['消息', 'true', '0'], ['文件', 'false', '-1']])
    expect(wrapper.find('[aria-label="联系人"]').exists()).toBe(false)
    await choose(3)
    expect(tabs()).toEqual([['消息', 'true', '0'], ['文件', 'false', '-1']])
    await choose(1)
    expect(tabs()).toEqual([['消息', 'false', '-1'], ['文件', 'true', '0']])
  })

  it('打开搜索页时结果已经在（回到搜索页）：不在会话列表里的会话也去取资料', async () => {
    searchKeyword.value = KW
    fake.searcher.current = snap({ messages: bucket([hit({ conv_id: 9900, seq: 5, sender_id: 21 })]) })
    const wrapper = mountPane()
    await flushPromises()
    expect(fake.ensureConversation).toHaveBeenCalledExactlyOnceWith(9900)
    expect(wrapper.find('[role="option"] .cn').text()).toBe('会话')
  })

  it('还有下一页时可以加载更多', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    emit(snap({ messages: bucket([hit({ conv_id: 1024, seq: 356, sender_id: 21 })], { total: 80, nextCursor: '50' }) }))
    await flushPromises()
    await wrapper.find('.sq-more').trigger('click')
    expect(fake.searcher.loadMore).toHaveBeenCalledWith('messages')
  })

  it('Esc：有关键词时先清空，没有关键词时取消搜索（回到原来那一页）', async () => {
    searchKeyword.value = KW
    const wrapper = mountPane()
    const input = wrapper.find('.sqi input')
    await input.trigger('keydown', { key: 'Escape' })
    expect(searchKeyword.value).toBe('')
    expect(wrapper.emitted('close')).toBeUndefined()
    await input.trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('close')).toHaveLength(1)
    await wrapper.find('.sqh .btn-g').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(2)
  })
})
