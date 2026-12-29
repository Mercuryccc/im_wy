import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ openSystem: vi.fn(), openBuiltin: vi.fn(), loadApps: vi.fn() }))
vi.mock('../../client', () => ({ im: { workbench: { iconUrl: (app: { icon_url?: string }) => app.icon_url } } }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/session', async () => ({ connection: (await import('vue')).ref('online') }))
vi.mock('../open', async () => ({ openSystem: h.openSystem, openBuiltin: h.openBuiltin, opening: (await import('vue')).reactive(new Set<number>()) }))
vi.mock('../../notices/state', async () => {
  const { ref } = await import('vue')
  return { unreadCount: ref(0), unreadKnown: ref(false) }
})
vi.mock('../state', async () => ({ apps: (await import('vue')).shallowRef(), loadApps: h.loadApps }))

const { connection } = (await import('../../im/session')) as unknown as { connection: { value: string } }
const { unreadCount, unreadKnown } = (await import('../../notices/state')) as unknown as { unreadCount: { value: number }; unreadKnown: { value: boolean } }
const { opening } = await import('../open')
const { apps } = (await import('../state')) as unknown as { apps: { value: unknown } }
const { default: AppsCard } = await import('../AppsCard.vue')

const notices = { kind: 'builtin', key: 'notices', name: '公告', desc: '单位和部门公告', available: true, badge: 120 }
const ai = { kind: 'builtin', key: 'ai', name: 'AI 助手', desc: '问答', available: true }
const system = { kind: 'sso', app_id: 5, name: '测试系统', icon_url: '/icon.png', home_url: 'https://sso-test.example/', available: true }
const show = (items: unknown[], passwordless = true) => (apps.value = { status: 'ready', data: { items, passwordless_enabled: passwordless } })
const tile = (w: ReturnType<typeof mount>, name: string) => w.findAll('.app').find((x) => x.text().includes(name))!

beforeEach(() => {
  vi.clearAllMocks()
  opening.clear()
  connection.value = 'online'
  unreadCount.value = 0
  unreadKnown.value = false
  show([notices, ai, system])
})

describe('我的应用', () => {
  it('按服务端给的顺序显示，点开自带功能和接入系统', async () => {
    const w = mount(AppsCard)
    expect(w.findAll('.app b').map((x) => x.text())).toEqual(['公告', 'AI 助手', '测试系统'])
    expect(tile(w, '公告').text()).toContain('99+')
    await tile(w, '公告').trigger('click')
    expect(h.openBuiltin).toHaveBeenCalledWith('notices')
    await tile(w, '测试系统').trigger('click')
    expect(h.openSystem).toHaveBeenCalledWith(system)
  })

  it('公告的角标跟着未读数变，都读完就消失；还没取到时用服务端给的', async () => {
    show([{ ...notices, badge: 2 }, ai])
    const w = mount(AppsCard)
    const badge = () => tile(w, '公告').find('.bdg')
    expect(badge().text()).toBe('2')
    unreadCount.value = 3
    unreadKnown.value = true
    await w.vm.$nextTick()
    expect(badge().text()).toBe('3')
    expect(badge().attributes('aria-label')).toBe('3 条未读')
    expect(tile(w, 'AI 助手').find('.bdg').exists()).toBe(false)
    unreadCount.value = 0
    await w.vm.$nextTick()
    expect(badge().exists()).toBe(false)
  })

  it('不能用的应用不是按钮，说明换成原因', async () => {
    show([{ ...ai, available: false, unavailable_msg: '今天的额度用完了' }])
    const w = mount(AppsCard)
    expect(tile(w, 'AI 助手').element.tagName).toBe('DIV')
    expect(w.text()).toContain('今天的额度用完了')
    await tile(w, 'AI 助手').trigger('click')
    expect(h.openBuiltin).not.toHaveBeenCalled()
  })

  it('降级模式：全部应用恢复连接后可用，都不能点', () => {
    connection.value = 'degraded'
    show([notices, { ...notices, key: 'spaces', name: '文件库' }, ai, system])
    const w = mount(AppsCard)
    expect(w.findAll('.app').map((x) => [x.element.tagName, x.text().includes('恢复连接后可用')])).toEqual(Array(4).fill(['DIV', true]))
  })

  it('免密打开的说明跟着开关变；没有接入系统时不显示', () => {
    expect(mount(AppsCard).text()).toContain('是登录码已过期，回到这里再点一次')
    show([system], false)
    expect(mount(AppsCard).text()).toContain('打开单位系统后要输入工号和密码')
    show([notices])
    expect(mount(AppsCard).find('.foot').exists()).toBe(false)
  })

  it('打开期间显示正在打开；图标加载不出来时显示名称首字', async () => {
    const w = mount(AppsCard)
    opening.add(5)
    await w.vm.$nextTick()
    expect(tile(w, '测试系统').text()).toContain('正在打开')
    await w.get('img').trigger('error')
    expect(w.find('img').exists()).toBe(false)
    expect(tile(w, '测试系统').text()).toContain('测')
  })

  it('没有取到时可以重试', async () => {
    apps.value = { status: 'failed', data: { items: [], passwordless_enabled: false } }
    const w = mount(AppsCard)
    expect(w.text()).toContain('我的应用没有取到')
    await w.get('button').trigger('click')
    expect(h.loadApps).toHaveBeenCalledTimes(1)
    connection.value = 'degraded'
    await w.vm.$nextTick()
    expect([w.get('[role=status]').text(), w.find('button').exists()]).toEqual(['恢复连接后可用', false])
  })
})
