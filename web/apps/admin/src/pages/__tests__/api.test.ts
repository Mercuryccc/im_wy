import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import { fileName } from '../../api/fetch'
import { download, fieldErrors, upload } from '../../api/http'
import { changedByOthers, merge } from '../../api/merge'
import { fileSize, shortTime } from '../../format'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('下载和上传', () => {
  it('POST 下载：内容存成文件，文件名取自响应头', async () => {
    const fetchMock = vi.fn(
      async () => new Response('xlsx', { status: 200, headers: { 'Content-Disposition': `attachment; filename*=UTF-8''${encodeURIComponent('人员-20261224.xlsx')}` } }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const saved: Blob[] = []
    URL.createObjectURL = (b) => (saved.push(b as Blob), 'blob:x')
    URL.revokeObjectURL = () => undefined
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    expect(await download('POST', '/admin/users/export', { user_ids: [1] })).toBe('人员-20261224.xlsx')
    expect(click).toHaveBeenCalledTimes(1)
    expect(saved[0]?.size).toBe(4)
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/v1/admin/users/export')
    expect(init.body).toBe('{"user_ids":[1]}')
  })

  it('下载失败时按接口错误抛出，不生成文件', async () => {
    vi.stubGlobal('fetch', async () => new Response('{"err":{"code":"passwords_unavailable","msg":"初始密码清单已下载过"}}', { status: 410 }))
    const err = await download('GET', '/admin/import/1/passwords').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).msg).toBe('初始密码清单已下载过')
  })

  it('上传拼成 multipart，类型头带同一个分隔串', async () => {
    let sent: RequestInit | undefined
    vi.stubGlobal('fetch', async (_url: string, init: RequestInit) => ((sent = init), new Response('{"id":7}', { status: 201 })))
    expect(await upload<{ id: number }>('/admin/import', new File(['abc'], '名单"1".xlsx'))).toEqual({ id: 7 })
    const boundary = /boundary=(.+)$/.exec((sent?.headers as Record<string, string>)['Content-Type'] ?? '')?.[1]
    expect(boundary).toBeTruthy()
    const reader = new FileReader()
    const text = await new Promise<string>((done) => {
      reader.onload = () => done(String(reader.result))
      reader.readAsText(sent?.body as Blob)
    })
    expect(text.startsWith(`--${boundary}\r\n`)).toBe(true)
    expect(text).toContain('name="file"; filename="名单_1_.xlsx"')
    expect(text.endsWith(`\r\n\r\nabc\r\n--${boundary}--\r\n`)).toBe(true)
  })
})

describe('和最新的内容合并', () => {
  const base = { name: '甲', depts: [1, 2], note: '' }
  it('只提交自己改过的，别人改的留着', () => {
    expect(merge(base, { ...base, name: '乙' }, { ...base, depts: [1] })).toEqual({ next: { name: '乙', depts: [1], note: '' }, patch: { name: '乙' }, clash: [] })
    expect(merge(base, { ...base, depts: [2] }, { ...base, depts: [2] })).toEqual({ next: { ...base, depts: [2] }, patch: undefined, clash: [] })
  })
  it('两边改了同一项：用最新的并指出来', () => {
    expect(merge(base, { ...base, depts: [2], note: '改' }, { ...base, depts: [1] })).toEqual({ next: { name: '甲', depts: [1], note: '改' }, patch: { note: '改' }, clash: ['depts'] })
  })
  it('没有提交时的说明：写明哪几项换成了最新的，自己的其他修改还在不在', () => {
    const say = (mine: object, latest: object): string => changedByOthers('资料', merge(base, { ...base, ...mine }, { ...base, ...latest }), (k) => ({ name: '姓名', depts: '部门', note: '备注' })[k])
    expect(say({ depts: [2] }, { depts: [1] })).toBe('资料刚被别人改过：“部门”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect(say({ depts: [2], name: '乙', note: '改' }, { depts: [1], name: '丙' })).toBe('资料刚被别人改过：“姓名”“部门”已换成最新的，你在这几项的修改没有保留；其他修改还在，请核对后再保存')
    expect(say({ name: '乙' }, { depts: [1] })).toBe('资料刚被别人改过，已换成最新的，你的修改都还在，请核对后再保存')
    expect(say({}, { depts: [1] })).toBe('资料刚被别人改过，已换成最新的，请核对')
  })
  it('按人合并的名单：加的、去掉的都算', () => {
    const [mine, latest]: Array<Record<string, string>> = [{ 1: 'a', 3: 'c' }, { 1: 'a', 2: 'b', 4: 'd' }]
    expect(merge<Record<string, string>>({ 1: 'a', 2: 'b' }, mine!, latest!)).toMatchObject({ next: { 1: 'a', 3: 'c', 4: 'd' }, clash: [] })
  })
})

describe('文字写法', () => {
  it('响应头里的文件名', () => {
    expect(fileName('attachment; filename="a.xlsx"')).toBe('a.xlsx')
    expect(fileName('')).toBe('下载')
  })
  it('字段错误翻成中文，页面可以给更具体的说法', () => {
    const e = new ApiError(400, 'invalid_request', '请求参数不对', { fields: { phone: 'invalid', depts: 'required' } })
    expect(fieldErrors(e, { 'phone.invalid': '手机号是 11 位数字' })).toEqual({ phone: '手机号是 11 位数字', depts: '必填' })
    expect(fieldErrors(new ApiError(403, 'forbidden', '', { fields: ['depts'] }))).toEqual({})
  })
  it('时间和大小', () => {
    const now = new Date(2026, 11, 24, 10, 0)
    expect(shortTime(new Date(2026, 11, 24, 8, 5).toISOString(), now)).toBe('今天 08:05')
    expect(shortTime(new Date(2026, 11, 23, 23, 59).toISOString(), now)).toBe('昨天 23:59')
    expect(shortTime(new Date(2026, 10, 30, 17, 5).toISOString(), now)).toBe('11-30 17:05')
    expect(shortTime(new Date(2025, 11, 30, 17, 5).toISOString(), now)).toBe('2025-12-30 17:05')
    expect(shortTime(null, now)).toBe('—')
    expect([fileSize(900), fileSize(24_500), fileSize(2 * 1024 ** 3)]).toEqual(['900 B', '24 KB', '2 GB'])
  })
})
