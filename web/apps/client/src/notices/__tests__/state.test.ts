import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({
  api: { list: vi.fn(), published: vi.fn(), get: vi.fn(), read: vi.fn(), ack: vi.fn(), composeOptions: vi.fn() },
  toast: vi.fn(),
}))

vi.mock('../../client', () => ({ im: { notices: h.api, onPush: () => () => {} } }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { connection: ref('connecting'), meId: ref(0), noticesPath: ref(''), view: ref('messages') }
})

type Ref<T> = { value: T }
const session = (await import('../../im/session')) as unknown as { connection: Ref<string>; meId: Ref<number>; noticesPath: Ref<string>; view: Ref<string> }
const { go, noticesPathOf, parseNoticesPath } = await import('../route')
const state = await import('../state')

const summary = (id: number, more = {}) => ({ id, title: `公告${id}`, important: true, read_at: null, acked_at: null, ...more })
const page = (items: unknown[], unread = items.length) => ({ items, unread_count: unread, unacked_count: items.length })
const push = (d: unknown) => state.onNoticePush({ v: 1, t: 'event.push', d } as never)
const settle = () => new Promise((r) => setTimeout(r, 0))

beforeEach(async () => {
  session.meId.value = 0
  session.view.value = 'messages'
  session.noticesPath.value = ''
  session.connection.value = 'connecting'
  await settle()
  vi.clearAllMocks()
  h.api.list.mockResolvedValue(page([summary(88), summary(87)]))
  h.api.composeOptions.mockRejectedValue(new ApiError(403, 'forbidden', ''))
  session.meId.value = 9
  session.connection.value = 'online'
  await settle()
})

describe('公告页的位置', () => {
  it('地址和位置互相转换，认不出来的当作列表', () => {
    for (const path of ['', 'unread', 'published', 'drafts', '88', 'compose', 'compose/15']) expect(noticesPathOf(parseNoticesPath(path))).toBe(path)
    expect(parseNoticesPath('abc')).toEqual({ at: 'list', tab: 'all' })
  })
})

describe('重要公告弹窗', () => {
  it('登录和每次重连后都重新取，没点“已阅”的一直弹', async () => {
    expect(h.api.list).toHaveBeenCalledWith({ filter: 'unacked', limit: 30 })
    expect(state.popup.value?.id).toBe(88)
    session.connection.value = 'reconnecting'
    await settle()
    h.api.list.mockClear()
    session.connection.value = 'online'
    await settle()
    expect(h.api.list).toHaveBeenCalledTimes(1)
  })

  it('降级时收起，不挡住聊天；恢复后按服务端的列表再弹', async () => {
    session.connection.value = 'reconnecting'
    expect(state.popup.value?.id).toBe(88)
    session.connection.value = 'degraded'
    await settle()
    expect(state.popup.value).toBeUndefined()
    h.api.list.mockResolvedValue(page([summary(87)]))
    session.connection.value = 'online'
    await settle()
    expect(state.popup.value?.id).toBe(87)
  })

  it('点“已阅”后弹下一条；没提交成功的留着并说明原因', async () => {
    h.api.ack.mockRejectedValueOnce(new TypeError('offline'))
    expect(await state.ack(88)).toContain('网络')
    expect(state.popup.value?.id).toBe(88)
    h.api.ack.mockResolvedValueOnce({ read_at: 't', acked_at: 't' })
    h.api.list.mockResolvedValue(page([summary(87)]))
    expect(await state.ack(88)).toBeUndefined()
    expect(state.popup.value?.id).toBe(87)
  })

  it('看全文时先不弹，没点就离开的再弹出来', async () => {
    h.api.get.mockResolvedValue({ ...summary(88), is_recipient: true })
    h.api.read.mockResolvedValue({ read_at: 't', acked_at: null })
    go({ at: 'detail', id: 88 })
    await settle()
    expect(h.api.read).toHaveBeenCalledWith(88)
    expect(state.popup.value).toBeUndefined()
    session.view.value = 'messages'
    expect(state.popup.value?.id).toBe(88)
  })

  it('在线时收到重要公告立即弹，普通公告不弹', () => {
    push({ kind: 'notice_new', notice: summary(90, { important: false }) })
    expect(state.popup.value?.id).toBe(88)
    push({ kind: 'notice_new', notice: summary(91) })
    expect(state.popup.value?.id).toBe(91)
  })

  it('撤回、在别的终端点过“已阅”的，弹窗收起', () => {
    push({ kind: 'notice_recalled', notice_id: 88 })
    expect(state.popup.value?.id).toBe(87)
    push({ kind: 'notice_state', notice_id: 87, read_at: 't', acked_at: 't' })
    expect(state.popup.value).toBeUndefined()
  })
})

describe('详情', () => {
  it('已撤回或无权访问时说明，并从列表里去掉', async () => {
    h.api.get.mockRejectedValue(new ApiError(410, 'notice_recalled', ''))
    go({ at: 'detail', id: 88 })
    await settle()
    expect(state.detail.value).toMatchObject({ status: 'gone', error: '这条公告已撤回' })
    h.api.get.mockRejectedValue(new ApiError(404, 'not_found', ''))
    go({ at: 'detail', id: 99 })
    await settle()
    expect(state.detail.value).toMatchObject({ status: 'gone', error: '无权访问，或内容已删除' })
  })

  it('不能发布的人没有发布入口', async () => {
    expect(state.composeOptions.value).toBeUndefined()
    h.api.composeOptions.mockResolvedValue({ can_publish_all: true })
    session.connection.value = 'reconnecting'
    await settle()
    session.connection.value = 'online'
    await settle()
    expect(state.composeOptions.value).toMatchObject({ can_publish_all: true })
  })
})
