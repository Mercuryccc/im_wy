import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { RouterView, createRouter, createWebHashHistory, type Router } from 'vue-router'
import AdminLayout from '../../layouts/AdminLayout.vue'
import { useAuthStore } from '../../auth'
import { guardPasswords } from '../org/leave'
import { byText, click, open, pageText, reset, shows } from './fake'
import { sent, signOut } from './fake-client'
import { watchSession } from '../../session'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const unsaved = ref(true)
const Guarded = defineComponent({
  setup() {
    guardPasswords(() => unsaved.value)
    return () => h('p', '有密码没保存的页面')
  },
})
const page = (text: string): object => ({ template: `<p>${text}</p>` })
const ask = '初始密码还没有保存，离开这个页面？'
const boxes = (): number => [...document.querySelectorAll('.el-message-box')].filter((b) => b.textContent!.includes(ask) && !b.closest('[style*="display: none"]')).length

/** 真的后退要用 # 地址的路由：内存路由看不出地址和页面不一致。 */
async function start(routes: Array<{ path: string; component: object; children?: Array<{ path: string; component: object }> }>, ...visits: string[]): Promise<Router> {
  location.hash = ''
  const router = createRouter({ history: createWebHashHistory(), routes })
  await router.push(visits[0]!)
  await open({ render: () => h(RouterView) }, {}, 'sysadmin', [], [router])
  for (const to of visits.slice(1)) await router.push(to)
  return router
}

describe('初始密码没保存时离开页面', () => {
  beforeEach(() => {
    reset()
    unsaved.value = true
  })

  it.each([['离开', '/a', '页面甲'], ['取消', '/users', '有密码没保存的页面']])('连着后退两次：只问一次，点“%s”以后地址和页面一致', async (answer, path, text) => {
    const router = await start([{ path: '/a', component: page('页面甲') }, { path: '/b', component: page('页面乙') }, { path: '/users', component: Guarded }], '/a', '/b', '/users')
    history.back()
    await vi.waitFor(() => expect(boxes()).toBe(1))
    history.back()
    await vi.waitFor(() => expect(location.hash).toBe('#/a'))
    expect(boxes()).toBe(1)
    await click('.el-message-box button', answer)
    await vi.waitFor(() => expect([location.hash, router.currentRoute.value.path]).toEqual([`#${path}`, path]))
    await new Promise((r) => setTimeout(r, 300)) // 等地址恢复完
    expect([location.hash, router.currentRoute.value.path, boxes()]).toEqual([`#${path}`, path, 0])
    expect(document.body.textContent).toContain(text)
    // 下次后退重新问
    if (answer !== '取消') return
    history.back()
    await vi.waitFor(() => expect(boxes()).toBe(1))
    await click('.el-message-box button', '离开')
    await vi.waitFor(() => expect(location.hash).toBe('#/b'))
  })

  it('连着后退两次，退到了更早的同一个页面：点“取消”以后地址和页面一致', async () => {
    unsaved.value = false
    const router = await start([{ path: '/b', component: page('页面乙') }, { path: '/users', component: Guarded }], '/users', '/b', '/users')
    unsaved.value = true
    history.back()
    await vi.waitFor(() => expect(boxes()).toBe(1))
    history.back()
    await vi.waitFor(() => expect(location.hash).toBe('#/users'))
    await click('.el-message-box button', '取消')
    await new Promise((r) => setTimeout(r, 300))
    expect([location.hash, router.currentRoute.value.path, boxes()]).toEqual(['#/users', '/users', 0])
    expect(document.body.textContent).toContain('有密码没保存的页面')
  })

  it('登录已经失效：不问，直接去登录页；正问着时失效也一样', async () => {
    const routes = [{ path: '/login', component: page('登录页') }, { path: '/users', component: Guarded }]
    let router = await start(routes, '/users')
    useAuthStore().identity = undefined
    await router.replace('/login')
    expect([router.currentRoute.value.path, boxes()]).toEqual(['/login', 0])
    router = await start(routes, '/users')
    void router.push('/login')
    await vi.waitFor(() => expect(boxes()).toBe(1))
    useAuthStore().identity = undefined
    await router.replace('/login')
    expect(router.currentRoute.value.path).toBe('/login')
    await click('.el-message-box button', '取消') // 真的页面里由会话处理关掉
    await new Promise((r) => setTimeout(r, 300))
    expect([location.hash, router.currentRoute.value.path]).toEqual(['#/login', '/login'])
  })

  it.each([[false, '没有在问'], [true, '正在问']])('连接层报告会话失效：直接回登录页，不留确认框（%s：%s）', async (asking) => {
    const router = await start([{ path: '/login', component: page('登录页') }, { path: '/a', component: page('页面甲') }, { path: '/users', component: Guarded }], '/users')
    const stop = watchSession(router)
    if (asking) {
      void router.push('/a')
      await vi.waitFor(() => expect(boxes()).toBe(1))
    }
    signOut()
    await vi.waitFor(() => expect([location.hash, router.currentRoute.value.path, boxes()]).toEqual(['#/login', '/login', 0]))
    await new Promise((r) => setTimeout(r, 300)) // 刚才那次换页不能再把页面换走
    expect([location.hash, router.currentRoute.value.path, boxes()]).toEqual(['#/login', '/login', 0])
    expect([useAuthStore().isLoggedIn, useAuthStore().notice]).toEqual([false, '登录已失效，请重新登录。'])
    stop()
  })

  it('退出登录：先问，点“取消”还在登录状态，点“离开”才退出', async () => {
    const router = await start([{ path: '/login', component: page('登录页') }, { path: '/', component: AdminLayout, children: [{ path: 'org/devices', component: Guarded }] }], '/org/devices')
    const logout = async (): Promise<void> => {
      if (!document.querySelector('.user-menu')) document.querySelector<HTMLElement>('.user')!.click()
      await vi.waitFor(() => byText('[role=menuitem]', '退出登录'))
      await click('[role=menuitem]', '退出登录')
    }
    await logout()
    await shows(ask)
    await click('.el-message-box button', '取消')
    expect([router.currentRoute.value.path, useAuthStore().isLoggedIn, sent('LOGOUT ').length]).toEqual(['/org/devices', true, 0])
    expect(pageText()).toContain('登录与终端')
    await logout()
    await vi.waitFor(() => click('.el-message-box button', '离开'))
    await shows('登录页')
    expect([useAuthStore().isLoggedIn, sent('LOGOUT ').length]).toEqual([false, 1])
  })
})
