import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type ImClient } from '@im/core'
import LoginPage from '../LoginPage.vue'

/** 登录页用到的那一部分连接层。 */
function fakeClient(over: { login?: () => Promise<never>; latest?: unknown } = {}): ImClient {
  return {
    state: 'anonymous',
    login: over.login,
    rest: { resolveUrl: (p: string) => p, get: async () => over.latest ?? { package: null } },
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

  it('服务器状态探测过才写“正常”，连不上时如实写', async () => {
    const w = mount(LoginPage, { props: { client: fakeClient() } })
    expect(w.get('.srv').text()).toBe('正在检查内网连接…')
    await vi.waitFor(() => expect(w.get('.srv').text()).toBe(`内网连接正常 · 服务器 ${location.host}`))
    vi.stubGlobal('fetch', async () => Promise.reject(new TypeError('failed')))
    window.dispatchEvent(new Event('offline'))
    await vi.waitFor(() => expect(w.get('.srv').text()).toBe(`连不上服务器 ${location.host}`))
    w.unmount()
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
})
