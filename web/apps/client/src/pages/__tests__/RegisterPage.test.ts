import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type ImClient } from '@im/core'
import type { AuthRegisterUpdateRequest, AuthRegistration } from '@im/protocol'
import RegisterPage from '../RegisterPage.vue'

const reg: AuthRegistration = {
  status: 'rejected',
  username: 'IT0040',
  name: '吴涛',
  dept_id: 3,
  dept_name: '信息技术部',
  phone: '13800000000',
  submitted_at: '2026-12-21T01:26:00Z',
  reject_reason: '工号与人事记录不一致',
}

function fakeClient() {
  const api = {
    registerDepartments: async () => ({ items: [{ id: 3, name: '信息技术部' }] }),
    passwordPolicy: async () => ({ min_length: 8, rules: ['digit'] }),
    register: vi.fn(),
    registerStatus: vi.fn(async () => reg),
    registerUpdate: vi.fn(async (_req: AuthRegisterUpdateRequest) => ({ ...reg, status: 'pending', reject_reason: undefined })),
  }
  return { api, client: { api, rest: { resolveUrl: (p: string) => p } } as unknown as ImClient }
}

beforeEach(() => vi.stubGlobal('fetch', async () => new Response('{"status":"ready"}')))
afterEach(() => vi.unstubAllGlobals())

describe('注册页', () => {
  it('必填没填：写在对应的输入框下面，不提交', async () => {
    const { api, client } = fakeClient()
    const w = mount(RegisterPage, { props: { client } })
    await flushPromises()
    for (const text of ['由系统管理员或部门管理员处理', '账号由系统管理员或所选部门的部门管理员审核开通']) expect(w.text()).toContain(text)
    await w.get('form').trigger('submit')
    expect(w.findAll('.errt').map((e) => e.text())).toEqual(['请填写姓名', '请选择部门', '请填写工号', '请填写手机号', '请设置密码'])
    expect(api.register).not.toHaveBeenCalled()
    w.unmount()
  })

  it('部门列表没有取到：说明原因，点“重试”再取，填好的留着，选好后能提交', async () => {
    const { api, client } = fakeClient()
    const items = [{ id: 3, name: '信息技术部' }]
    api.registerDepartments = vi.fn().mockRejectedValueOnce(new TypeError('Failed to fetch')).mockResolvedValue({ items })
    api.register.mockResolvedValue({ ...reg, status: 'pending' })
    const w = mount(RegisterPage, { props: { client } })
    await flushPromises()
    for (const [id, v] of [['name', '吴涛'], ['username', 'IT0040'], ['phone', '13800000000'], ['password', 'Abcd1234']]) await w.get(`#rf-${id}`).setValue(v)
    await w.get('form').trigger('submit')
    expect(w.findAll('.errt').map((e) => e.text().replace(/\s+/g, ''))).toEqual(['部门列表没有取到重试'])
    expect(api.register).not.toHaveBeenCalled()
    await w.get('.errt button').trigger('click')
    await flushPromises()
    expect(w.findAll('#rf-dept option').map((o) => o.text())).toEqual(['请选择部门', '信息技术部'])
    expect(w.text()).not.toContain('没有取到')
    await w.get('#rf-dept').setValue(3)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(api.register).toHaveBeenCalledWith(expect.objectContaining({ name: '吴涛', dept_id: 3 }))
    w.unmount()
  })

  it('被退回后重新申请：填好上次的内容，密码不填沿用原来的，走修改接口', async () => {
    const { api, client } = fakeClient()
    const w = mount(RegisterPage, { props: { client, initialUsername: 'IT0040', initialPassword: 'x', rejectReason: '工号不一致' } })
    await flushPromises()
    expect((w.get('#rf-name').element as HTMLInputElement).value).toBe('吴涛')
    await w.get('#rf-username').setValue('IT0041')
    await w.get('form').trigger('submit')
    await flushPromises()
    const req = api.registerUpdate.mock.calls[0]![0]
    expect([req.username, req.password, req.application.username, req.application.password]).toEqual(['IT0040', 'x', 'IT0041', undefined])
    expect(w.get('#rs-t').text()).toBe('已提交，等待管理员审核')
    expect(w.findAll('dt').find((x) => x.text() === '审核人')!.element.nextElementSibling!.textContent!.trim()).toBe('管理员')
    w.unmount()
  })

  it('工号不合规定：太长和含有别的字符分开写明', async () => {
    const { api, client } = fakeClient()
    const w = mount(RegisterPage, { props: { client, initialUsername: 'IT0040', initialPassword: 'x' } })
    await flushPromises()
    for (const [reason, text] of [['too_long', '工号最多 32 个字符'], ['invalid', '工号只能用字母、数字、- 和 _']]) {
      api.registerUpdate.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '请求参数不对', { fields: { username: reason } }))
      await w.get('form').trigger('submit')
      await flushPromises()
      expect(w.findAll('.errt').map((e) => e.text())).toEqual([text])
    }
    w.unmount()
  })
})
