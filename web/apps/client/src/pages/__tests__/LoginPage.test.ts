import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type ImClient, type ImState } from '@im/core'
import LoginPage from '../LoginPage.vue'
import { ssoEntryOf } from '../sso'

/** 登录页用到的那一部分连接层。 */
function fakeClient(over: { login?: () => Promise<never>; latest?: unknown } & Partial<ImClient> = {}): ImClient {
  return {
    state: 'anonymous',
    onStateChange: () => () => undefined,
    rest: { resolveUrl: (p: string) => p, get: async () => over.latest ?? { package: null } },
    ...over,
  } as unknown as ImClient
}

const pkg = { file_name: 'im.msi', url: '/api/v1/client/files/im.msi', size: 10 * 1024 * 1024, min_os: 'Windows 10 / 11' }

beforeEach(() => vi.stubGlobal('fetch', async () => new Response('{"status":"ready"}')))
afterEach(() => vi.unstubAllGlobals())

describe('登录页', () => {
  it('退出时连不上服务器：显示提示；补上后撤掉', async () => {
    const w = mount(LoginPage, { props: { client: fakeClient(), notice: '已在本机退出登录' } })
    expect(w.get('[data-test=login-note]').text()).toBe('已在本机退出登录')
    await w.setProps({ notice: undefined })
    expect(w.find('[data-test=login-note]').exists()).toBe(false)
    w.unmount()
  })

  it('介绍不说“留在内网”“不出内网”“不连公网”：管理员可以开公网模型', () => {
    const w = mount(LoginPage, { props: { client: fakeClient() } })
    const text = w.get('aside').text()
    expect(text).toContain('数据存在单位内网')
    expect(text).not.toMatch(/留在内网|不出内网|公网|只存在/)
    w.unmount()
  })

  it('服务器状态探测过才写“正常”，连不上时如实写', async () => {
    const w = mount(LoginPage, { props: { client: fakeClient() } })
    expect(w.get('.srv').text()).toBe('正在检查内网连接…')
    await vi.waitFor(() => expect(w.get('.srv').text()).toBe(`内网连接正常 · 服务器 ${location.host}`))
    vi.stubGlobal('fetch', async () => Promise.reject(new TypeError('failed')))
    window.dispatchEvent(new Event('offline'))
    await vi.waitFor(() => expect(w.get('.srv').text()).toBe(`连不上服务器 ${location.host}`))
    w.unmount()
  })

  it('没改初始密码就刷新页面：会话恢复以后还是改密页，不用重新登录', async () => {
    let notify!: (s: ImState) => void
    const passwordPolicy = vi.fn(async () => Promise.reject(new TypeError('failed')))
    const changePassword = vi.fn(async () => undefined)
    const off = vi.fn()
    const w = mount(LoginPage, { props: { client: fakeClient({ onStateChange: (cb) => ((notify = cb), off), passwordPolicy, changePassword }) } })
    expect(w.find('#lg-acc').exists()).toBe(true)
    notify('must-change-password')
    await flushPromises()
    expect([w.find('#lg-acc').exists(), passwordPolicy.mock.calls.length]).toEqual([false, 1])
    const inputs = w.findAll('input[type=password]')
    for (const [i, v] of ['Init1234', 'NewPass123', 'NewPass123'].entries()) await inputs[i]!.setValue(v)
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(changePassword).toHaveBeenCalledWith('Init1234', 'NewPass123')
    expect(w.emitted('logged-in')).toHaveLength(1)
    w.unmount()
    expect(off).toHaveBeenCalledTimes(1)
  })

  it('有安装包才显示下载，大小和系统取自接口', async () => {
    const none = mount(LoginPage, { props: { client: fakeClient() } })
    await flushPromises()
    expect(none.text()).not.toContain('下载 Windows 客户端')
    none.unmount()
    const w = mount(LoginPage, { props: { client: fakeClient({ latest: { package: pkg } }) } })
    await flushPromises()
    expect(w.get('a[download]').attributes('href')).toContain(pkg.url)
    expect(w.text()).toContain('支持 Windows 10 / 11 · 约 10')
    w.unmount()
  })

  it('注册被退回：带着工号、密码和原因去改申请', async () => {
    const login = async () => Promise.reject(new ApiError(403, 'registration_rejected', '', { reason: '工号不一致' }))
    const w = mount(LoginPage, { props: { client: fakeClient({ login }) } })
    await w.get('#lg-acc').setValue('IT0040')
    await w.get('#lg-pw').setValue('x')
    await w.get('form').trigger('submit')
    await flushPromises()
    await w.get('.lnk').trigger('click')
    expect(w.emitted('go-register')).toEqual([[{ username: 'IT0040', password: 'x', rejectReason: '工号不一致' }]])
    w.unmount()
  })

  it('接入系统的名称以英文开头：和前面的中文隔开', async () => {
    const sso = { request: async () => ({ status: 'login_required', app: { id: 5, name: 'CAS 测试客户端' }, protocol: 'cas' }), iconUrl: () => undefined }
    const w = mount(LoginPage, { props: { client: { ...fakeClient({}), sso } as unknown as ImClient, sso: { reqId: 'sr_1' } } })
    await flushPromises()
    expect(w.get('button[type=submit]').text()).toBe('登录并返回 CAS 测试客户端')
    w.unmount()
  })

  it('从接入系统跳来：登录只交给统一认证接口，不登录聊天；密码不对留在表单里', async () => {
    const chat = vi.fn()
    const sso = {
      request: async () => ({ status: 'login_required', app: { id: 5, name: '单点登录测试系统' }, protocol: 'oidc', login_hint: 'IT0002' }),
      login: vi.fn(async () => Promise.reject(new ApiError(401, 'wrong_password', '密码错误，还可尝试 4 次'))),
      iconUrl: () => undefined,
    }
    const w = mount(LoginPage, { props: { client: { ...fakeClient({ login: chat }), sso } as unknown as ImClient, sso: { reqId: 'sr_1' } } })
    expect(w.find('form').exists()).toBe(false)
    await flushPromises()
    expect(w.get('.ssoc').text()).toContain('单点登录测试系统请求用你的账号登录')
    expect(w.get('button[type=submit]').text()).toBe('登录并返回单点登录测试系统')
    expect((w.get('#lg-acc').element as HTMLInputElement).value).toBe('IT0002')
    await w.get('#lg-pw').setValue('x')
    await w.get('form').trigger('submit')
    await flushPromises()
    expect(sso.login).toHaveBeenCalledWith('sr_1', 'IT0002', 'x')
    expect(chat).not.toHaveBeenCalled()
    expect(w.text()).toContain('密码错误，还可尝试 4 次')
    expect(w.get('button[type=submit]').attributes('disabled')).toBeUndefined()
    w.unmount()
  })

  it('应用已停用：从工作台、接入系统带着错误码跳来时只有说明，不请求接口', async () => {
    const request = vi.fn()
    const w = mount(LoginPage, { props: { client: { ...fakeClient(), sso: { request } } as unknown as ImClient, sso: ssoEntryOf({ pathname: '/login', search: '?sso_error=app_unavailable' }) } })
    await flushPromises()
    expect(w.get('h2').text()).toBe('无法登录')
    expect(w.get('[data-test=sso-problem]').text()).toBe('该系统已停用单点登录，请联系信息技术部门。')
    expect([w.find('form').exists(), request.mock.calls]).toEqual([false, []])
    w.unmount()
  })

  it('无权访问：只有说明，没有表单', async () => {
    const sso = {
      request: async () => ({ status: 'access_denied', app: { id: 5, name: '测试系统' }, protocol: 'oidc', user: { id: 21, display_name: '李娜' } }),
      iconUrl: () => undefined,
    }
    const w = mount(LoginPage, { props: { client: { ...fakeClient(), sso } as unknown as ImClient, sso: { reqId: 'sr_1' } } })
    await flushPromises()
    expect(w.get('h2').text()).toBe('无权访问')
    expect(w.get('[data-test=sso-problem]').text()).toBe('你（李娜）不在测试系统的可登录范围内，请联系信息技术部门开通。')
    expect(w.find('form').exists()).toBe(false)
    w.unmount()
  })
})
