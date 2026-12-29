/** 聊天区：真的消息流、输入区、上传引擎接在一起；会话数据和接口是假的。 */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, conversationCaps, type StoredConversation, type StoredMessage } from '@im/core'
import type { FileInfo } from '@im/protocol'
import { conv, member, nextFrame, track, useFakeLayout } from '../../test/support'

const h = vi.hoisted(() => ({
  content: vi.fn((): unknown => undefined), sendText: vi.fn(async () => {}), recall: vi.fn(), resend: vi.fn(), remind: vi.fn(), locate: vi.fn(),
  files: { policy: vi.fn(), createUpload: vi.fn(), getUpload: vi.fn(), putChunk: vi.fn(async (..._: unknown[]) => {}), complete: vi.fn(), cancelUpload: vi.fn(async () => {}) },
}))
vi.mock('../../client', () => ({
  APP_VERSION: '0.1.0',
  im: new Proxy({ state: 'online', files: h.files, serverNow: () => Date.now() } as Record<string, unknown>, {
    get: (o, key) => o[key as string] ?? (/^on[A-Z]/.test(String(key)) ? () => () => {} : undefined),
  }),
}))
vi.mock('../../shell/tier', async () => ({ tier: (await import('vue')).ref('narrow') })) // 不展开右侧的群信息
vi.mock('../../im/session', async (actual) => {
  const { computed, ref, shallowRef } = await import('vue')
  const activeConversation = shallowRef<StoredConversation>()
  return {
    ...(await actual<typeof import('../../im/session')>()),
    activeConversation, activeCaps: computed(() => activeConversation.value && conversationCaps(activeConversation.value, 9)),
    activeMessages: shallowRef<StoredMessage[]>([]), activeMembers: ref([]), activeReads: ref([]), hasOlder: ref(false), meId: ref(9),
    names: ref({ nameOf: (id: number) => ({ 9: '王强', 21: '李娜' })[id], roleOf: () => undefined }), avatarOf: () => undefined, originalText: () => (h.content() as { text: string } | undefined)?.text, originalContent: h.content,
    sendText: h.sendText, recall: h.recall, resend: h.resend, remindUnread: h.remind, locateMessage: h.locate,
  }
})

const { default: ChatPane } = await import('../ChatPane.vue')
const session = (await import('../../im/session')) as unknown as {
  activeConversation: { value: StoredConversation }
  activeMessages: { value: StoredMessage[] }
  activeMembers: { value: unknown[] }
  activeReads: { value: unknown[] }
  engine: { markRead: (convId: number, seq: number) => void }
}
const { clearDrafts } = await import('../drafts')
const transfers = await import('../../im/transfers')
const { book } = await import('../../im/session')
const { presence } = await import('../../im/presence')
const { dismissToast, toasts } = await import('../../im/notify')

useFakeLayout(600)

// 有的 jsdom 版本 Blob 没有 arrayBuffer
if (!Blob.prototype.arrayBuffer) {
  Blob.prototype.arrayBuffer = function (this: Blob) {
    return new Promise((resolve) => {
      const reader = new FileReader()
      reader.onload = () => resolve(reader.result as ArrayBuffer)
      reader.readAsArrayBuffer(this)
    })
  }
}

const msg = (seq: number, sender = 21): StoredMessage =>
  ({ id: `m${seq}`, conv_id: 2048, seq, kind: 'text', content: { text: `第 ${seq} 条` }, sender_kind: 'user', sender_id: sender, hlc: String(seq), created_at: new Date().toISOString() })
const upTo = (n: number) => Array.from({ length: n }, (_, i) => msg(i + 1))
const group = (more: Partial<StoredConversation> = {}) => conv({ id: 2048, name: '运维值班', role: 'member', status: 'active', member_count: 2, max_seq: 40, read_seq: 10, ...more })

async function open(messages = upTo(40), more: Partial<StoredConversation> = {}) {
  session.activeConversation.value = group(more)
  session.activeMessages.value = messages
  session.activeMembers.value = [member(9, '王强'), member(21, '李娜')]
  const w = track(mount(ChatPane, { props: { settingsOpen: false }, attachTo: document.body }))
  await nextFrame()
  await settle(w)
  return w
}
type Wrapper = Awaited<ReturnType<typeof open>>
const shown = (w: Wrapper) => w.findAll('.stream .bub').map((b) => b.text())
const button = (text: string, within = 'body') => Array.from(document.querySelectorAll<HTMLElement>(`${within} button`)).find((b) => b.textContent!.trim() === text)
async function scrollTo(w: Pick<Wrapper, 'get'>, top: number): Promise<void> {
  const el = w.get('.stream')
  el.element.scrollTop = top
  await el.trigger('scroll')
  await nextFrame()
}
/** 列表把位置设到总高度；浏览器会收到真正的最底部，再发 scroll 事件。 */
async function settle(w: Pick<Wrapper, 'get'>): Promise<void> {
  const el = w.get('.stream').element
  await scrollTo(w, Math.min(el.scrollTop, Math.max(0, el.scrollHeight - 600)))
}
const drop = (files: Array<File | 'folder'>) => ({
  types: ['Files'],
  items: files.map((f) => ({ kind: 'file', webkitGetAsEntry: () => ({ isDirectory: f === 'folder' }), getAsFile: () => (f === 'folder' ? null : f) })),
})

let markRead: ReturnType<typeof vi.spyOn>
beforeEach(() => {
  vi.clearAllMocks()
  transfers.resetTransfers()
  for (const t of [...toasts.value]) dismissToast(t.id)
  markRead = vi.spyOn(session.engine, 'markRead').mockImplementation(() => {})
  h.files.policy.mockResolvedValue({ max_file_size: 1000, type_rule: 'blacklist', extensions: ['exe'], chunk_size: 4, upload_parallel: 1 })
})

it('直连接着收上次没收完的文件：位置早就选好了，那里正有下载也不要求换名', async () => {
  const p2p = { state: 'pending', raw: '{}', saving: 'D:\\报告.docx' }
  const from = { ...msg(1), kind: 'file', origin: 'p2p', p2p, content: { file: { id: 0, name: '报告.docx', size: 9 } } } as unknown as StoredMessage
  await open([from])
  transfers.desktopHooks.downloads = { holder: () => ({ fileId: 8 }), reset: () => {} } as never
  button('接收', '.stream')!.click()
  await flushPromises()
  delete transfers.desktopHooks.downloads
  expect(toasts.value.map((t) => t.text)).toEqual(['对方恢复连接后会上传这个文件，到时再下载']) // 没有直连引擎时的回答：走到接收这一步了
})

it('文件名里改变显示方向的控制符：卡片上、交给浏览器保存时都去掉', async () => {
  const w = await open([{ ...msg(1), kind: 'file', content: { file: { id: 7, name: '工资表\u202excod.exe', size: 9 } } }])
  expect(w.get('.fc').attributes('aria-label')).toBe('文件 工资表xcod.exe')
  let saved = ''
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementationOnce(function (this: HTMLAnchorElement) {
    saved = this.download
  })
  transfers.saveUrl('/x', '工资表\u202excod.exe')
  expect(saved).toBe('工资表xcod.exe')
})

it('直连发来的文件类型、大小不合规定：点接收只说明，不选位置也不收', async () => {
  const files = [{ id: 0, name: '工具.exe', size: 9 }, { id: 0, name: '大文件.zip', size: 1001 }]
  for (const file of files) {
    await open([{ ...msg(1), kind: 'file', origin: 'p2p', p2p: { state: 'pending', raw: '{}', saving: 'D:\\收.zip' }, content: { file } } as unknown as StoredMessage])
    button('接收', '.stream')!.click()
    await flushPromises()
    expect(toasts.value.map((t) => t.text)).toEqual(['管理员不允许接收这种文件'])
    for (const t of [...toasts.value]) dismissToast(t.id)
    document.body.innerHTML = ''
  }
})

it('存进文件库的文件：卡片马上写明存到哪里，退出登录后没有', async () => {
  const w = await open([{ ...msg(1), kind: 'file', content: { file: { id: 7, name: '方案.docx', size: 1024 } } }])
  const size = () => w.get('.fc .num').text()
  expect(size()).toBe('1 KB')
  transfers.markStored(7, '信息技术部空间')
  await flushPromises()
  expect(size()).toBe('1 KB · 已存入信息技术部空间')
  transfers.resetTransfers()
  await flushPromises()
  expect(size()).toBe('1 KB')
})

it('单聊头部：状态、职务、部门；取不到状态时只写职务和部门，停用的写明', async () => {
  const user = { id: 21, display_name: '李娜', depts: [{ dept_id: 3, primary: true, title: '工程师' }] }
  const find = vi.spyOn(book, 'user').mockReturnValue(user as never)
  vi.spyOn(book, 'dept').mockReturnValue({ id: 3, name: '信息技术部' } as never)
  const w = await open([], { type: 'direct', peer_user: { id: 21, display_name: '李娜' } })
  const head = () => [w.get('.pnh p').text(), w.find('.pnh .dot').exists() && w.get('.pnh .dot').classes()[1]]
  expect(head()).toEqual(['工程师 · 信息技术部', false])
  const change = async (status: string, note?: string) => {
    presence.set(21, { user_id: 21, status, note } as never)
    await flushPromises()
    return head()
  }
  expect(await change('online')).toEqual(['在线 · 工程师 · 信息技术部', 's-ok'])
  expect(await change('busy', '会议中')).toEqual(['忙碌 · 会议中 · 工程师 · 信息技术部', 's-bad'])
  find.mockReturnValue({ ...user, disabled: true } as never)
  expect(await change('offline')).toEqual(['已停用 · 工程师 · 信息技术部', 's-neu'])
  presence.clear()
  vi.restoreAllMocks()
})

describe('消息列表', () => {
  it('打开时停在最新一条，只画屏幕附近的；看到的最大序号报已读，页面在后台时不报', async () => {
    const w = await open(upTo(400))
    expect(shown(w).at(-1)).toBe('第 400 条')
    expect(shown(w).length).toBeLessThan(40)
    expect(markRead).toHaveBeenLastCalledWith(2048, 400)
    markRead.mockClear()
    vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    session.activeMessages.value = upTo(401)
    await nextFrame()
    await settle(w)
    expect(shown(w).at(-1)).toBe('第 401 条')
    expect(markRead).not.toHaveBeenCalled()
  })

  it('往上翻着的时候来了新消息：不跟着走，写有几条，自己发的不算；点了回到底部', async () => {
    const w = await open()
    await scrollTo(w, 200)
    session.activeMessages.value = [...upTo(40), msg(41), msg(42, 9), msg(43)]
    await nextFrame()
    expect(w.get('.new-msgs').text()).toBe('2 条新消息')
    expect(shown(w)).not.toContain('第 43 条')
    expect(Math.max(...markRead.mock.calls.map((c) => c[1] as number))).toBe(40) // 没看到的不报已读
    await w.get('.new-msgs').trigger('click')
    await nextFrame()
    await settle(w)
    expect([shown(w).at(-1), w.find('.new-msgs').exists()]).toEqual(['第 43 条', false])
  })

  it('撤回、重发、提醒未读、点引用：交给会话去做', async () => {
    const quote = { msg_id: 'm1', seq: 1, sender_kind: 'user', sender_id: 21, kind: 'text', summary: '第 1 条' }
    const list = [msg(1), { ...msg(2, 9), content: { text: '收到', quote } }, { ...msg(3, 9), seq: undefined, local: { status: 'failed' as const, error: '没有网络' } }]
    session.activeReads.value = [21, 31].map((user_id) => ({ user_id, read_seq: 1, joined_seq: 0 }))
    const w = await open(list)
    await w.findAll('.stream [aria-label="消息操作"]')[1]!.trigger('click')
    Array.from(document.querySelectorAll<HTMLElement>('[role="menuitem"]')).find((b) => b.textContent!.trim().startsWith('撤回'))!.click()
    await w.get('.stream .stt button').trigger('click')
    await w.get('.stream button.rd').trigger('click')
    document.querySelector<HTMLElement>('.im-pop .ur input')!.click()
    await flushPromises()
    document.querySelector<HTMLElement>('.im-pop .rmd')!.click()
    await w.get('.stream .qt').trigger('click')
    session.activeReads.value = []
    expect([h.recall, h.resend, h.remind, h.locate].map((f) => f.mock.calls)).toEqual([[[2048, 'm2']], [[2048, 'm3']], [['m2', [21]]], [[2048, 1, 'm1']]])
  })

  it('撤回还剩多久：中途来了新消息也照实算，不提前收起', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    try {
      const w = await open([msg(1, 9)])
      await vi.advanceTimersByTimeAsync(2000)
      const mine = msg(2, 9)
      session.activeMessages.value = [msg(1, 9), mine]
      await nextFrame()
      await w.findAll('.stream [aria-label="消息操作"]')[1]!.trigger('click')
      // 上一次整分更新过去 39 秒了
      await vi.advanceTimersByTimeAsync(97_000)
      session.activeMessages.value = [msg(1, 9), mine, msg(3)]
      await nextFrame()
      await vi.advanceTimersByTimeAsync(1000)
      expect(document.querySelector('.im-pop')?.textContent).toContain('剩 22 秒')
    } finally {
      vi.useRealTimers()
    }
  })

  it('引用一条再发送：带上引用的那条，发出后引用条收起', async () => {
    const w = await open(upTo(2))
    await w.findAll('.stream [aria-label="消息操作"]')[0]!.trigger('click')
    button('引用回复')!.click()
    await flushPromises()
    await w.get('textarea').setValue('收到')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(h.sendText).toHaveBeenLastCalledWith('收到', expect.objectContaining({ quote: expect.objectContaining({ id: 'm1' }) }))
    await w.get('textarea').setValue('再说一句')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(h.sendText).toHaveBeenLastCalledWith('再说一句', expect.objectContaining({ quote: undefined }))
  })

  it('不能发言时没有输入框，写明原因；拖文件进来也不发', async () => {
    const w = await open(upTo(1), { readonly_reason: 'conv_muted' })
    expect([w.find('textarea').exists(), w.get('.cbox.ro').text()]).toEqual([false, '全员禁言中，只有群主和群管理员可以发言'])
    await w.get('.chat-pane').trigger('dragenter', { dataTransfer: drop([]) })
    expect(w.find('.drop').exists()).toBe(false)
    await w.get('.chat-pane').trigger('drop', { dataTransfer: drop([new File(['x'], 'a.txt')]) })
    await nextFrame()
    expect(transfers.uploadSnapshots.value).toEqual([])
  })
})

describe('草稿', () => {
  const box = (w: Pick<Wrapper, 'get'>) => w.get('textarea').element as HTMLTextAreaElement
  const go = async (more: Partial<StoredConversation>) => {
    session.activeConversation.value = group(more)
    await nextFrame()
  }
  /** 从 @ 面板选一个。 */
  const at = async (w: Wrapper, name: string) => {
    box(w).value = '@'
    box(w).setSelectionRange(1, 1)
    await w.get('textarea').trigger('input')
    await w.findAll('.at-panel [role="option"]').find((o) => o.text().includes(name))!.trigger('click')
    await w.get('textarea').setValue(`${box(w).value}名单先别外传`)
  }

  beforeEach(() => clearDrafts())

  it('只属于写它的会话：换会话、去不能发言的会话、离开页面再回来都还在，@ 照样算；发出后就没有', async () => {
    let w = await open(upTo(2), { role: 'admin' })
    await at(w, '所有人')
    await go({ id: 7, type: 'direct', peer_user: { id: 21, display_name: '李娜' } as never })
    expect(box(w).value).toBe('')
    await w.get('textarea').setValue('单独说')
    await go({ id: 8, readonly_reason: 'conv_muted' })
    expect(w.find('textarea').exists()).toBe(false)
    await go({ id: 7 })
    expect(box(w).value).toBe('单独说')
    w.unmount()
    w = await open(upTo(2), { role: 'admin' })
    expect(box(w).value).toBe('@所有人 名单先别外传')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(h.sendText).toHaveBeenLastCalledWith('@所有人 名单先别外传', expect.objectContaining({ mentionAll: true }))
    await go({ id: 7 })
    await go({ role: 'admin' })
    expect(box(w).value).toBe('')
  })

  it('光标在输入框里时换会话：还在新的输入框里；不在时不抢；换到不能发言的也没事', async () => {
    const w = await open(upTo(2))
    box(w).focus()
    const old = box(w)
    await go({ id: 7 })
    expect([document.activeElement === box(w), box(w) === old]).toEqual([true, false])
    box(w).blur()
    await go({ id: 9 })
    expect(document.activeElement).toBe(document.body)
    box(w).focus()
    await go({ id: 8, readonly_reason: 'conv_muted' })
    expect([w.find('textarea').exists(), document.activeElement]).toEqual([false, document.body])
  })

  it('退出登录就清空，输入区随后卸下时也不再存', async () => {
    const w = await open(upTo(2))
    await w.get('textarea').setValue('写了一半')
    clearDrafts()
    w.unmount()
    expect(box(await open(upTo(2))).value).toBe('')
  })

  it('重新编辑带引用的：引用条放回来；原消息也撤回了就不放', async () => {
    const recalled = { ...msg(2, 9), content: undefined, recalled: { by: 9, at: new Date().toISOString() } }
    const quote = { msg_id: 'm1' }
    h.content.mockReturnValue({ text: '收到', quote })
    for (const gone of [false, true]) {
      const w = await open([gone ? { ...msg(1), content: undefined, recalled: { by: 21, at: '' } } : msg(1), recalled])
      button('重新编辑')!.click()
      await flushPromises()
      expect(box(w).value).toBe('收到')
      await w.get('textarea').trigger('keydown', { key: 'Enter' })
      expect(h.sendText).toHaveBeenLastCalledWith('收到', expect.objectContaining({ quote: gone ? undefined : expect.objectContaining({ id: 'm1' }) }))
      w.unmount()
    }
  })
})

describe('文件上传', () => {
  const file: FileInfo = { id: 7001, name: '巡检.txt', size: 8, mime: 'text/plain' } as FileInfo
  const uploading = { upload_id: 'up_1', status: 'uploading', chunk_size: 4, chunk_count: 2, parallel: 1 }

  it('粘贴文件先确认；上传中暂停，继续时只传缺的那块；传完发到这个会话，卡片消失', async () => {
    const send = vi.fn(async () => 'm41')
    transfers.messageSender.send = send
    h.files.createUpload.mockResolvedValue({ ...uploading, received: '' })
    h.files.getUpload.mockResolvedValue({ ...uploading, received: btoa('\x80') })
    h.files.complete.mockResolvedValue({ ...uploading, status: 'completed', file })
    // 第二块卡住，直到暂停
    h.files.putChunk.mockResolvedValueOnce(undefined).mockImplementationOnce((...args) =>
      new Promise((_, reject) => (args[4] as AbortSignal).addEventListener('abort', () => reject(new DOMException('', 'AbortError')))))
    const w = await open(upTo(2))
    await w.get('textarea').trigger('paste', { clipboardData: { files: [new File(['12345678'], '巡检.txt')], items: [], types: ['Files'], getData: () => '' } })
    expect(document.querySelector('.mdl')!.textContent).toContain('巡检.txt')
    expect(h.files.createUpload).not.toHaveBeenCalled()
    button('发送', '.mdl')!.click()
    await vi.waitFor(() => expect(h.files.putChunk).toHaveBeenCalledTimes(2))
    expect(h.files.createUpload).toHaveBeenCalledWith(expect.objectContaining({ name: '巡检.txt', size: 8, purpose: 'chat', conv_id: 2048 }))
    const card = () => w.get('.stream .xf')
    await card().findAll('button').find((b) => b.text() === '暂停')!.trigger('click')
    await vi.waitFor(() => expect(card().get('[role=status]').text()).toBe('已暂停 · 50%'))
    await card().findAll('button').find((b) => b.text() === '继续')!.trigger('click')
    await vi.waitFor(() => expect(send).toHaveBeenCalledWith(2048, 'file', { file: { id: 7001, name: '巡检.txt', size: 8, mime: 'text/plain' } }))
    expect(h.files.putChunk.mock.calls.map((c) => c[1])).toEqual([0, 1, 1])
    await flushPromises()
    expect(w.find('.stream .xf').exists()).toBe(false)
  })

  it('取消：删掉服务端的上传，不发消息', async () => {
    const send = vi.fn(async () => 'm41')
    transfers.messageSender.send = send
    h.files.createUpload.mockResolvedValue({ ...uploading, received: '' })
    h.files.putChunk.mockImplementation(() => new Promise(() => {}))
    const w = await open(upTo(2))
    await w.get('.chat-pane').trigger('drop', { dataTransfer: drop([new File(['12345678'], '巡检.txt')]) })
    await vi.waitFor(() => expect(h.files.putChunk).toHaveBeenCalled())
    await w.get('.stream .xf').findAll('button').find((b) => b.text() === '取消')!.trigger('click')
    await flushPromises()
    expect([w.find('.stream .xf').exists(), h.files.cancelUpload.mock.calls, send.mock.calls]).toEqual([false, [['up_1']], []])
  })

  it('拖进来的：文件夹、不让传的、太大的不发并说明是哪个；服务端拒绝的把原因写在卡片上', async () => {
    h.files.createUpload.mockRejectedValue(new ApiError(403, 'forbidden', ''))
    const w = await open(upTo(2))
    await w.get('.chat-pane').trigger('dragenter', { dataTransfer: drop([]) })
    expect(w.get('.drop').text()).toContain('松开鼠标，发送给“运维值班”')
    await w.get('.chat-pane').trigger('drop', { dataTransfer: drop(['folder', new File(['1'], 'a.exe'), new File(['1'.repeat(1001)], 'b.txt'), new File(['1'], 'c.txt')]) })
    expect(w.find('.drop').exists()).toBe(false)
    await vi.waitFor(() => expect(w.get('.stream .xf .bad').text()).toContain('没有权限上传到这里'))
    expect(h.files.createUpload.mock.calls.map(([r]) => r.name)).toEqual(['c.txt'])
    const said = toasts.value.map((t) => t.text)
    expect(said[0]).toContain('不能直接发送文件夹')
    expect([said[1]!.startsWith('a.exe：'), said[2]!.startsWith('b.txt：')]).toEqual([true, true])
  })
})
