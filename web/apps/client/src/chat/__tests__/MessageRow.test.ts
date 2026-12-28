/** 消息行：由 buildRows 算好的显示数据挂真的 MessageRow，看显示什么、能做什么。 */
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { conversationCaps, encodeHlc, type StoredMessage } from '@im/core'
import { dismissToast, toasts } from '../../im/notify'
import { conv, track } from '../../test/support'
import MessageRow from '../MessageRow.vue'
import { buildRows, type RowContext, type RowVM } from '../rows'

const NOW = Date.parse('2026-12-25T02:00:00Z')
const NAMES: Record<number, string> = { 9: '王强', 12: '赵磊', 17: '张伟', 21: '李娜' }
const ago = (ms: number) => new Date(NOW - ms).toISOString()

const msg = (over: Partial<StoredMessage> = {}): StoredMessage =>
  ({ id: 'm1', conv_id: 2048, seq: 12, kind: 'text', content: { text: '你好' }, sender_kind: 'user', sender_id: 21, hlc: '1', created_at: ago(30_000), ...over })

const context = (role = 'member', convType = 'group'): RowContext => ({
  meId: 9, convType, nameOf: (id) => NAMES[id], roleOf: (id) => (id === 12 ? 'admin' : undefined), caps: conversationCaps(conv({ id: 2048, type: convType, role, owner_id: role === 'owner' ? 9 : 21, status: 'active' }), 9),
  reads: [9, 12, 17, 21].map((user_id) => ({ user_id, read_seq: user_id === 21 ? 12 : 3, joined_seq: 0 })),
  serverNow: NOW, wallNow: NOW, recallWindowMs: 120_000, originalText: () => '原来写的',
})

/** 最后一行（前面是日期分隔条、被引用的消息）。 */
const row = (messages: StoredMessage[], role?: string, more: Partial<RowContext> = {}): RowVM => buildRows(messages, { ...context(role, more.convType), ...more }).at(-1)!
const open = (vm: RowVM, more: object = {}) =>
  track(mount(MessageRow, { props: { vm, avatarOf: () => undefined, nameOf: (id: number) => NAMES[id], highlight: false, now: NOW, ...more }, attachTo: document.body }))
type Wrapper = ReturnType<typeof open>

const panel = () => document.querySelector<HTMLElement>('.im-pop')
const items = () => Array.from(panel()?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])
const item = (text: string) => items().find((b) => b.textContent!.trim().startsWith(text))
const menu = (w: Wrapper) => w.get('[aria-label="消息操作"]').trigger('click')

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  for (const t of [...toasts.value]) dismissToast(t.id)
})

describe('消息行', () => {
  it('别人的：姓名、群管理员、时间、@ 到的人；没有已读人数，普通成员不能撤回', async () => {
    const w = open(row([msg({ sender_id: 12, content: { text: '@王强 看一下 https://im.example.local/a', mentions: [9] } })]))
    expect(w.get('.who b').text()).toBe('赵磊')
    expect(w.get('.who .tg').text()).toBe('群管理员')
    expect(w.get('.at').text()).toBe('@王强')
    expect(w.get('.bub a').attributes('href')).toBe('https://im.example.local/a')
    expect(w.find('.rd').exists()).toBe(false)
    await menu(w)
    expect(items().map((b) => b.textContent!.trim())).toEqual(['引用回复', '转发', '多选', '复制'])
  })

  it('点别人的头像弹出资料卡；本人的、应用和 AI 的没有', async () => {
    const w = open(row([msg()]))
    const face = w.get('[aria-label="查看 李娜 的资料"]')
    await face.trigger('click')
    expect(w.emitted('person')).toEqual([[21, '李娜', face.element]])
    for (const other of [msg({ sender_id: 9 }), msg({ sender_kind: 'app', sender_id: 3 })]) expect(open(row([other])).find('.fcb').exists()).toBe(false)
  })

  it('本人的：已读人数，点开是名单；提醒后名单收起；和菜单不同时打开', async () => {
    const w = open(row([msg({ sender_id: 9 })]))
    expect(w.get('.rd').text()).toBe('1 人已读')
    await w.get('.rd').trigger('click')
    expect(Array.from(panel()!.querySelectorAll('.ur > span:last-of-type')).map((e) => e.textContent)).toEqual(['赵磊', '张伟'])
    await menu(w)
    expect([document.querySelector('.rdp'), items().length > 0]).toEqual([null, true])
    await w.get('.rd').trigger('click')
    expect(items()).toEqual([])
    panel()!.querySelector<HTMLElement>('.rmd')!.click()
    await flushPromises()
    expect([w.emitted('remind')?.length, panel()]).toEqual([1, null])
  })

  it('单聊里本人的：只写已读、未读，没有名单；文件传输助手里没有', () => {
    const text = (convType: string, read_seq = 0, user_id = 21) => {
      const w = open(row([msg({ sender_id: 9 })], undefined, { convType, reads: [{ user_id: 9, read_seq: 12, joined_seq: 0 }, { user_id, read_seq, joined_seq: 0 }] }))
      return w.find('.rd').exists() && [w.get('.rd').text(), w.find('button.rd').exists()]
    }
    expect([text('direct', 11), text('direct', 12), text('self', 12, 9)]).toEqual([['未读', false], ['已读', false], false])
    expect(open(row([msg({ sender_id: 9 })], undefined, { convType: 'direct', reads: [] })).find('.rd').exists()).toBe(false) // 还没取到
  })

  it('发出超过 3 天的不能再提醒', async () => {
    const day = 86_400_000
    for (const [age, off] of [[3 * day - 1000, false], [3 * day + 1000, true]] as const) {
      const w = open(row([msg({ sender_id: 9, created_at: ago(age) })]))
      await w.get('.rd').trigger('click')
      expect(panel()!.querySelector<HTMLButtonElement>('.rmd')!.disabled).toBe(off)
      w.unmount()
    }
  })

  it('撤回自己的：写着还剩多久，菜单开着时到了 2 分钟就收起并说明', async () => {
    vi.useFakeTimers({ now: NOW })
    const w = open(row([msg({ sender_id: 9, created_at: ago(55_000) })]))
    await menu(w)
    expect(item('撤回')!.textContent).toContain('剩 1 分 5 秒')
    await vi.advanceTimersByTimeAsync(6000)
    expect(item('撤回')!.textContent).toContain('剩 59 秒')
    await vi.advanceTimersByTimeAsync(60_000)
    expect([panel(), toasts.value.at(-1)?.text, w.emitted('recall')]).toEqual([null, '超过 2 分钟，不能再撤回', undefined])
  })

  it('后台改了时限：剩余时间、说明和到时的提示都按新的', async () => {
    vi.useFakeTimers({ now: NOW })
    const at = (recallWindowMs: number, age = 3_600_000) => row([msg({ sender_id: 9, created_at: ago(age) })], undefined, { recallWindowMs })
    const w = open(at(86_400_000))
    await menu(w)
    expect(item('撤回')!.textContent).toContain('剩 23 小时 0 分')
    expect(panel()!.textContent).toContain('发出 24 小时内可撤回')
    await w.setProps({ vm: at(5_400_000) }) // 开着菜单时改的
    await vi.advanceTimersByTimeAsync(1000)
    expect(item('撤回')!.textContent).toContain('剩 29 分 59 秒')
    expect(panel()!.textContent).toContain('发出 1 小时 30 分钟内可撤回')
    await w.setProps({ vm: at(300_000) })
    await vi.advanceTimersByTimeAsync(1000)
    expect([panel(), toasts.value.at(-1)?.text]).toEqual([null, '超过 5 分钟，不能再撤回'])
  })

  it('自己发的早就过了 2 分钟：菜单里没有撤回，一直开着也不收起、不提示', async () => {
    vi.useFakeTimers({ now: NOW })
    await menu(open(row([msg({ sender_id: 9, created_at: ago(3_600_000) })])))
    await vi.advanceTimersByTimeAsync(5000)
    expect([items().map((b) => b.textContent!.trim()), toasts.value]).toEqual([['引用回复', '转发', '多选', '复制'], []])
  })

  it('别人的消息不能撤回：菜单里没有撤回的说明，也没有多余的分隔线；自己的过了时限仍写明为什么没有', async () => {
    await menu(open(row([msg()])))
    expect([panel()!.querySelector('.mnote'), panel()!.querySelector('hr')]).toEqual([null, null])
    document.body.innerHTML = ''
    await menu(open(row([msg({ sender_id: 9, created_at: ago(3_600_000) })])))
    expect([item('撤回'), panel()!.querySelector('.mnote')?.textContent?.includes('内可撤回')]).toEqual([undefined, true])
    // 说明自己有上边线，没有撤回时不再画一条
    expect(panel()!.querySelector('hr')).toBeNull()
  })

  it('一项操作都没有的消息不给“…”', () => {
    const vm = { ...row([msg()]), canQuote: false, forward: 'none', copy: '' } as RowVM
    expect(open(vm).find('[aria-label="消息操作"]').exists()).toBe(false)
  })

  it('发送中打开菜单，发出去以后补上“撤回”和剩余时间', async () => {
    vi.useFakeTimers({ now: NOW })
    const w = open(row([msg({ sender_id: 9, seq: undefined, created_at: undefined, hlc: encodeHlc({ millis: NOW, counter: 0 }), local: { status: 'sending' } })]))
    await menu(w)
    expect(item('撤回')).toBeUndefined()
    await w.setProps({ vm: row([msg({ sender_id: 9, created_at: ago(0) })]) })
    await vi.advanceTimersByTimeAsync(1000)
    expect(item('撤回')!.textContent).toContain('剩 1 分 59 秒')
  })

  it('直连时 10 分钟前发的，开着菜单时补传完：本来就没有倒计时，不收起、不提示', async () => {
    vi.useFakeTimers({ now: NOW })
    const old = { sender_id: 9, hlc: encodeHlc({ millis: NOW - 600_000, counter: 0 }), origin: 'p2p' } as const
    const w = open(row([msg({ ...old, seq: undefined, created_at: undefined, p2p: { state: 'pending' } })]))
    await menu(w)
    await w.setProps({ vm: row([msg({ ...old, created_at: ago(0), p2p: { state: 'archived' } })]) })
    await vi.advanceTimersByTimeAsync(3000)
    expect([items().length > 0, item('撤回'), toasts.value]).toEqual([true, undefined, []])
  })

  it('群主、群管理员撤回自己的也没有时限：不写剩余时间，到 2 分钟也不收起', async () => {
    vi.useFakeTimers({ now: NOW })
    for (const role of ['admin', 'owner']) for (const age of [118_000, 3_600_000]) {
      const w = open(row([msg({ sender_id: 9, created_at: ago(age) })], role))
      await menu(w)
      await vi.advanceTimersByTimeAsync(5000)
      expect([item('撤回')?.textContent!.trim(), toasts.value], `${role} ${age}`).toEqual(['撤回', []])
      w.unmount()
    }
  })

  it('群管理员撤回别人的：没有时限；普通成员自己的过了 2 分钟就不能', async () => {
    const w = open(row([msg({ created_at: ago(3_600_000) })], 'admin'))
    await menu(w)
    expect(item('撤回')!.textContent!.trim()).toBe('撤回')
    item('撤回')!.click()
    expect(w.emitted('recall')?.[0]?.[0]).toMatchObject({ key: 'm1' })
    w.unmount()
    await menu(open(row([msg({ sender_id: 9, created_at: ago(3_600_000) })])))
    expect([items().length > 0, item('撤回')]).toEqual([true, undefined])
  })

  it('撤回后：只剩一行说明，自己撤回的文字能重新编辑', async () => {
    const mine = open(row([msg({ sender_id: 9, content: undefined, recalled: { by: 9, at: ago(0) } })]))
    expect(mine.get('.sys span').text()).toContain('你撤回了一条消息')
    await mine.get('button').trigger('click')
    expect(mine.emitted('reedit')).toEqual([['原来写的', 'm1']])
    const other = open(row([msg({ content: undefined, recalled: { by: 21, at: ago(0) } })]))
    expect([other.text(), other.find('button').exists()]).toEqual(['李娜撤回了一条消息', false])
  })

  it('发送中、没发出去：写明状态和原因，能重发；都不能撤回、转发，没有已读人数', async () => {
    const local = (status: 'sending' | 'failed', error?: string) => open(row([msg({ sender_id: 9, seq: undefined, local: { status, error } })]))
    const sending = local('sending')
    expect([sending.get('.stt').text(), sending.find('.rd').exists()]).toEqual(['发送中…', false])
    await menu(sending)
    expect([item('撤回'), item('转发')]).toEqual([undefined, undefined])
    const failed = local('failed', '群里全员禁言')
    expect(failed.get('.stt').text()).toContain('群里全员禁言')
    await failed.get('.stt button').trigger('click')
    expect(failed.emitted('resend')?.[0]?.[0]).toMatchObject({ key: 'm1' })
  })

  it('引用：写谁说的什么，点了去原处；原消息撤回后不再显示内容', async () => {
    const quote = { msg_id: 'q', seq: 5, sender_kind: 'user', sender_id: 17, kind: 'text', summary: '周五值班' }
    const first = msg({ id: 'q', seq: 5, sender_id: 17, content: { text: '周五值班' } })
    const w = open(row([first, msg({ content: { text: '收到', quote } })]))
    expect(w.get('.qt').text()).toBe('张伟周五值班')
    await w.get('.qt').trigger('click')
    expect(w.emitted('locate')).toEqual([[5, 'q']])
    const gone = open(row([{ ...first, content: undefined, recalled: { by: 17, at: ago(0) } }, msg({ content: { text: '收到', quote } })]))
    expect(gone.get('.qt').text()).toBe('张伟该消息已撤回')
  })

  it('没有上传完的文件：不能下载、存入文件库；上传完的都有', async () => {
    const file = (id: number) => row([msg({ sender_id: 9, kind: 'file', content: { file: { id, name: '巡检表.xlsx', size: 2048, mime: '' } } })])
    const local = open(file(0))
    await menu(local)
    expect([items().length > 0, item('下载'), item('存入文件库')]).toEqual([true, undefined, undefined])
    local.unmount()
    const w = open(file(31))
    await menu(w)
    item('存入文件库')!.click()
    await menu(w)
    item('下载')!.click()
    expect([w.emitted('store')?.length, w.emitted('download')?.length]).toEqual([1, 1])
  })
})
