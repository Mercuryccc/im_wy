import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({
  api: { draft: vi.fn(), createDraft: vi.fn(), saveDraft: vi.fn(), publish: vi.fn(), scopeCount: vi.fn() },
  change: (() => {}) as (s: unknown) => void,
  add: vi.fn(),
  cancel: vi.fn(),
  toast: vi.fn(),
}))

vi.mock('../../client', () => ({ im: { notices: h.api } }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { meId: ref(9), noticesPath: ref(''), view: ref('messages') }
})
vi.mock('../../im/transfers', async () => {
  const { ref } = await import('vue')
  return {
    uploads: { onChange: (f: (s: unknown) => void) => (h.change = f), check: () => Promise.resolve(undefined), add: h.add },
    uploadSnapshots: ref([]),
    cancelUpload: h.cancel,
  }
})
vi.mock('../state', async () => {
  const { shallowRef } = await import('vue')
  return { composeOptions: shallowRef({ can_publish_all: true, all_user_count: 186, default_publish_dept: { id: 4, name: '综合办公室' }, scope_depts: [], publish_depts: [] }) }
})

type Ref<T> = { value: T }
const session = (await import('../../im/session')) as unknown as { meId: Ref<number>; noticesPath: Ref<string> }
const c = await import('../compose')

const settle = () => new Promise((r) => setTimeout(r, 0))
const at = async (path: string) => {
  session.noticesPath.value = path
  await settle()
}
const draft = (more = {}) => ({
  id: 15, title: '春节', body_html: '<p>通知</p>', important: true, scope: { kind: 'all' }, publish_dept: { id: 4, name: '综合办公室' }, attachments: [], updated_at: 't', ...more,
})

beforeEach(async () => {
  session.meId.value = 0
  await at('')
  vi.clearAllMocks()
  h.api.draft.mockResolvedValue(draft())
  session.meId.value = 9
  await at('compose')
})

describe('写公告', () => {
  it('发布前逐项检查', () => {
    const f = c.form.value!
    expect(c.missing(f)).toContain('标题')
    f.title = '放假'
    expect(c.missing(f)).toContain('正文')
    f.body = '<p><br></p>'
    expect(c.missing(f)).toContain('正文')
    f.body = '<p>放假三天</p>'
    f.kind = 'depts'
    expect(c.missing(f)).toContain('部门')
    f.kind = 'all'
    expect(c.missing(f)).toBe('')
    f.files.push({ name: 'a', size: 1, uploadId: 'u' })
    expect(c.missing(f)).toContain('附件')
  })

  it('没保存就离开，回来接着写；没改过的不留', async () => {
    c.form.value!.title = '写到一半'
    expect(c.dirty.value).toBe(true)
    await at('')
    expect(c.form.value).toBeUndefined()
    await at('compose')
    expect(c.form.value!.title).toBe('写到一半')
    await at('compose/15')
    expect(c.form.value).toMatchObject({ draftId: 15, title: '春节', important: true })
    await at('')
    await at('compose/15')
    expect(h.api.draft).toHaveBeenCalledTimes(2)
  })

  it('第一次存草稿新建，之后整体替换；文件库的附件换成草稿返回的 ID', async () => {
    const f = c.form.value!
    f.title = '春节'
    c.addLibraryFile({ name: '表.xlsx', size: 1, fileId: 7, source: '办公室空间' })
    expect(c.addLibraryFile({ name: '表.xlsx', size: 1, fileId: 7 })).toContain('已经添加')
    h.api.createDraft.mockResolvedValue(draft({ attachments: [{ file: { id: 71, name: '表.xlsx', size: 1 }, source: '办公室空间' }] }))
    expect(await c.saveDraft()).toBeUndefined()
    expect(h.api.createDraft.mock.calls[0]![0]).toMatchObject({ title: '春节', scope: { kind: 'all' }, attachment_file_ids: [7] })
    await settle()
    expect(session.noticesPath.value).toBe('compose/15')
    expect(c.form.value!.files[0]!.fileId).toBe(71)
    expect(c.dirty.value).toBe(false)
    h.api.saveDraft.mockResolvedValue(draft())
    await c.saveDraft()
    expect(h.api.saveDraft.mock.calls[0]![0]).toBe(15)
    expect(h.api.draft).not.toHaveBeenCalled()
  })

  it('草稿在别处删了：内容留着，再存成新的', async () => {
    await at('compose/15')
    c.form.value!.title = '改过'
    h.api.saveDraft.mockRejectedValue(new ApiError(404, 'not_found', ''))
    h.api.draft.mockRejectedValue(new ApiError(404, 'not_found', ''))
    expect(await c.saveDraft()).toContain('别处')
    await settle()
    expect(c.form.value).toMatchObject({ draftId: 0, title: '改过' })
  })

  it('附件传完才能发布；发布带草稿 ID，成功后到详情', async () => {
    await at('compose/15')
    h.add.mockReturnValue({ id: 'u1' })
    await c.addFiles([{ name: 'a.pdf', type: '', size: 3 } as File])
    expect(await c.publish()).toContain('附件')
    h.change({ id: 'u1', phase: 'done', meta: { notice: true }, file: { id: 55 } })
    h.api.publish.mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce({ id: 90, recipient_count: 8 })
    expect(await c.publish()).toContain('网络')
    expect(await c.publish()).toBeUndefined()
    const [first, second] = h.api.publish.mock.calls.map((x) => x[0] as { request_id: string })
    expect(first).toMatchObject({ draft_id: 15, attachment_file_ids: [55], scope: { kind: 'all' } })
    expect(second!.request_id).toBe(first!.request_id)
    expect(session.noticesPath.value).toBe('90')
  })

  it('范围超出权限时点出是哪几个', async () => {
    const f = c.form.value!
    Object.assign(f, { title: '一', body: '<p>二</p>', kind: 'depts', depts: [{ id: 3, name: '信息技术部' }, { id: 6, name: '保卫处' }] })
    h.api.publish.mockRejectedValue(new ApiError(403, 'notice_scope_not_allowed', '', { dept_ids: [6] }))
    expect(await c.publish()).toBe('你不能向保卫处发布，请移除后再试')
  })
})
