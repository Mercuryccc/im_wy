import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Router } from 'vue-router'
import { createAdminRouter } from '../../router'
import { useAuthStore } from '../../auth'
import App from '../../App.vue'
import LoginPage from '../LoginPage.vue'

const client = vi.hoisted(() => ({ loadSession: vi.fn(), login: vi.fn(), me: vi.fn(), cluster: vi.fn() }))
vi.mock('../../client', () => ({ adminClient: { ...client, rest: { get: (path: string) => (path === '/auth/me' ? client.me() : client.cluster()) } } }))
// 这里只测路由和布局，业务页面有自己的测试
vi.mock('../org/UsersPage.vue', () => ({ default: { render: () => null } }))

const ME = { id: 9, username: 'IT0021', display_name: '王强', roles: [{ role: 'sysadmin' }] }

const routers: Router[] = []
const openRouter = () => {
  const router = createAdminRouter()
  routers.push(router)
  return router
}
/** 只换地址，不触发 popstate：真实页面打开时也没有这个事件。 */
const setAddress = (hash: string) => history.replaceState(null, '', location.pathname + hash)

describe('后台路由和登录', () => {
  // 真实页面只有一个路由。前面用例的路由不停掉，会接着监听地址变化，把取会话的次数算到后面的用例上
  afterEach(() => routers.splice(0).forEach((r) => r.options.history.destroy()))

  beforeEach(() => {
    setActivePinia(createPinia())
    setAddress('')
    client.loadSession.mockReset().mockResolvedValue('anonymous')
    client.login.mockReset().mockResolvedValue('ok')
    client.me.mockReset().mockResolvedValue(ME)
    client.cluster.mockReset().mockRejectedValue(new Error('取不到'))
  })

  it('没有登录：打开任何页面都到登录页，地址在 # 后面', async () => {
    const router = openRouter()
    await router.push('/overview')
    expect(router.currentRoute.value.path).toBe('/login')
    expect(location.hash).toBe('#/login')
  })

  it('登录成功：进入首页，不再重新加载会话', async () => {
    const router = openRouter()
    await router.push('/login')
    client.loadSession.mockClear()
    const page = mount(LoginPage, { global: { plugins: [router] } })
    await page.get('input[type=text]').setValue('IT0021')
    await page.get('input[type=password]').setValue('x')
    await page.get('button').trigger('click')
    await flushPromises()
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/overview'))
    expect(client.loadSession).not.toHaveBeenCalled()
  })

  it('整个后台挂上真实路由：打开是登录页，登录后换成首页', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const app = mount(App, { global: { plugins: [pinia, openRouter()] } })
    await vi.waitFor(() => expect(app.find('input[type=password]').exists()).toBe(true))
    expect(app.find('.sidebar').exists()).toBe(false)

    await app.get('input[type=text]').setValue('IT0021')
    await app.get('input[type=password]').setValue('x')
    await app.get('button').trigger('click')
    await vi.waitFor(() => expect(app.find('.sidebar').exists()).toBe(true))
    expect(app.find('input[type=password]').exists()).toBe(false)
    expect(app.get('.crumb [aria-current]').text()).toBe('概览与监控')
    await vi.waitFor(() => expect(app.get('.cluster').text()).toBe('主备状态没有取到'))
    expect(app.get('.user-name').text()).toBe('王强')
    expect(location.hash).toBe('#/overview')
    app.unmount()
  })

  it('部门管理员：首页是人员与部门，进不了别的页面，不查主备状态', async () => {
    client.me.mockResolvedValue({ ...ME, roles: [{ role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }] })
    client.loadSession.mockResolvedValue('ok')
    const pinia = createPinia()
    setActivePinia(pinia)
    const router = openRouter()
    const app = mount(App, { global: { plugins: [pinia, router] } })
    await vi.waitFor(() => expect(app.findAll('.menu-item').map((e) => e.text())).toEqual(['人员与部门']))
    expect(router.currentRoute.value.path).toBe('/org/users')
    await router.push('/oplog')
    expect(router.currentRoute.value.path).toBe('/org/users')
    expect(client.cluster).not.toHaveBeenCalled()
    app.unmount()
  })

  it('没改初始密码就刷新页面：回登录页，说明到聊天客户端改', async () => {
    client.loadSession.mockResolvedValue('must-change-password')
    const pinia = createPinia()
    setActivePinia(pinia)
    const app = mount(App, { global: { plugins: [pinia, openRouter()] } })
    await vi.waitFor(() => expect(app.text()).toContain('请先在聊天客户端登录并修改密码'))
    expect([useAuthStore().isLoggedIn, client.me.mock.calls.length]).toEqual([false, 0])
    app.unmount()
  })

  it('会话有效时直接打开或刷新登录页：进入首页；之后退出登录能停在登录页', async () => {
    client.loadSession.mockResolvedValue('ok')
    const router = openRouter()
    await router.push('/login')
    expect(router.currentRoute.value.path).toBe('/overview')
    await router.replace('/login')
    expect([router.currentRoute.value.path, client.loadSession.mock.calls.length]).toEqual(['/login', 1])
  })

  it('打开时服务器出错：登录页说明连不上，这次只取一次；恢复后换地址就能进', async () => {
    client.loadSession.mockResolvedValue('unreachable')
    const pinia = createPinia()
    setActivePinia(pinia)
    setAddress('#/org/users')
    const router = openRouter()
    const app = mount(App, { global: { plugins: [pinia, router] } })
    await vi.waitFor(() => expect(app.text()).toContain('暂时连不上服务器'))
    expect([router.currentRoute.value.path, client.loadSession.mock.calls.length]).toEqual(['/login', 1])
    client.loadSession.mockResolvedValue('ok')
    await router.push('/org/users')
    expect(router.currentRoute.value.path).toBe('/org/users')
    app.unmount()
  })

  it('没有后台角色的人凭聊天页的会话打开后台：登录页说明没有权限', async () => {
    client.loadSession.mockResolvedValue('ok')
    client.me.mockResolvedValue({ ...ME, roles: [] })
    const pinia = createPinia()
    setActivePinia(pinia)
    const app = mount(App, { global: { plugins: [pinia, openRouter()] } })
    await vi.waitFor(() => expect(app.text()).toContain('没有后台管理权限'))
    app.unmount()
  })

  it('没有后台角色：留在登录页并说明原因', async () => {
    client.me.mockResolvedValue({ ...ME, roles: [] })
    const router = openRouter()
    await router.push('/login')
    const page = mount(LoginPage, { global: { plugins: [router] } })
    await page.get('button').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/login')
    expect(page.text()).toContain('没有后台管理权限')
    expect(useAuthStore().hasAdminRole()).toBe(false)
  })
})
