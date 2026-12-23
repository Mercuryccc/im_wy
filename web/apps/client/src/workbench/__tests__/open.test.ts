import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({
  loginCode: vi.fn(),
  invoke: vi.fn(),
  desktop: false,
  toast: vi.fn(),
  loadApps: vi.fn(),
  openAi: vi.fn(),
  goNotices: vi.fn(),
  goFiles: vi.fn(),
}))

vi.mock('../../client', () => ({ im: { workbench: { loginCode: h.loginCode } } }))
vi.mock('../../desktop/bridge', () => ({ isDesktop: () => h.desktop, invoke: h.invoke }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { meId: ref(9), hasAiEntry: ref(false), openAiEntry: h.openAi }
})
vi.mock('../../notices/route', () => ({ go: h.goNotices }))
vi.mock('../../files/state', () => ({ go: h.goFiles }))
vi.mock('../state', async () => {
  const { shallowRef } = await import('vue')
  return { apps: shallowRef(), loadApps: h.loadApps }
})

type Ref<T> = { value: T }
const session = (await import('../../im/session')) as unknown as { meId: Ref<number>; hasAiEntry: Ref<boolean> }
const state = (await import('../state')) as unknown as { apps: Ref<unknown> }
const { openBuiltin, openSystem, opening } = await import('../open')

const HOME = 'https://sso-test.example/'
const OPEN = 'https://im.example/sso/workbench?code=wl_secret&app_id=5'
const app = { kind: 'sso', app_id: 5, name: '测试系统', home_url: HOME, available: true }
const code = { code: 'wl_secret', open_url: OPEN, expires_in: 60 }

/** 假的新标签页。 */
const tab = () => ({ opener: {} as unknown, closed: false, close: vi.fn(), location: { replace: vi.fn() }, document: { title: '', body: { textContent: '' } } })
let page: ReturnType<typeof tab>
const open = vi.fn()
const passwordless = (on: boolean) => (state.apps.value = { status: 'ready', data: { items: [app], passwordless_enabled: on } })
const toasts = () => h.toast.mock.calls.map((c) => String(c[0]))

beforeEach(() => {
  vi.clearAllMocks()
  page = tab()
  open.mockReturnValue(page)
  vi.stubGlobal('window', { open })
  h.desktop = false
  h.loginCode.mockResolvedValue(code)
  h.invoke.mockResolvedValue(undefined)
  session.meId.value = 9
  passwordless(true)
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('打开接入系统：浏览器端', () => {
  it('点击时就开好空白页，换到登录码后原样打开地址', async () => {
    const done = openSystem(app)
    // 还没等到服务器，标签页已经开了，并且不能反过来操作聊天页
    expect(open).toHaveBeenCalledWith('', '_blank')
    expect(page.opener).toBeNull()
    expect(page.location.replace).not.toHaveBeenCalled()
    await done
    expect(h.loginCode.mock.calls[0]?.[0]).toBe(5)
    expect(page.location.replace).toHaveBeenCalledWith(OPEN)
    expect(h.toast).not.toHaveBeenCalled()
  })

  it('打开期间再点不重复换码；打开完再点重新换', async () => {
    const first = openSystem(app)
    expect(opening.has(5)).toBe(true)
    await openSystem(app)
    await first
    expect(h.loginCode).toHaveBeenCalledTimes(1)
    await openSystem(app)
    expect(h.loginCode).toHaveBeenCalledTimes(2)
  })

  it('新标签页被拦截：说明原因，不去换登录码', async () => {
    open.mockReturnValue(null)
    await openSystem(app)
    expect(toasts()[0]).toContain('浏览器拦截了新标签页')
    expect(h.loginCode).not.toHaveBeenCalled()
    expect(opening.size).toBe(0)
  })

  it('免密打开已关闭：不换登录码，直接打开首页并说明要输密码', async () => {
    passwordless(false)
    await openSystem(app)
    expect(h.loginCode).not.toHaveBeenCalled()
    expect(page.location.replace).toHaveBeenCalledWith(HOME)
    expect(toasts()[0]).toContain('请在打开的页面输入工号和密码')
  })

  it('点开时才发现开关刚被关掉：改为打开首页，并刷新应用列表', async () => {
    h.loginCode.mockRejectedValue(new ApiError(403, 'feature_disabled', ''))
    await openSystem(app)
    expect(page.location.replace).toHaveBeenCalledWith(HOME)
    expect(h.loadApps).toHaveBeenCalledTimes(1)
    expect(toasts()[0]).toContain('免密打开已关闭')
  })

  it.each([
    [new ApiError(404, 'not_found', ''), '无法打开这个系统', 1],
    [new ApiError(429, 'rate_limited', ''), '打开得太频繁了', 0],
    [new TypeError('Failed to fetch'), '登录码没有换到', 0],
  ])('换取失败（%s）：关掉空白页并说明', async (error, text, reloads) => {
    h.loginCode.mockRejectedValue(error)
    await openSystem(app)
    expect(page.close).toHaveBeenCalledTimes(1)
    expect(page.location.replace).not.toHaveBeenCalled()
    expect(toasts()[0]).toContain(text)
    expect(h.loadApps).toHaveBeenCalledTimes(reloads)
    expect(opening.size).toBe(0)
  })

  it('拿到登录码时已经过期：不打开，提示再点一次', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    h.loginCode.mockImplementation(async () => {
      vi.setSystemTime(Date.now() + 61_000)
      return code
    })
    await openSystem(app)
    expect(page.location.replace).not.toHaveBeenCalled()
    expect(page.close).toHaveBeenCalled()
    expect(toasts()[0]).toContain('登录码已过期')
  })

  it('服务器一直不回：10 秒后放弃，不留空白页', async () => {
    vi.useFakeTimers()
    h.loginCode.mockImplementation((_id: number, signal: AbortSignal) => new Promise((_, no) => signal.addEventListener('abort', () => no(new Error('aborted')))))
    const done = openSystem(app)
    await vi.advanceTimersByTimeAsync(10_000)
    await done
    expect(page.close).toHaveBeenCalled()
    expect(toasts()[0]).toContain('登录码没有换到')
  })

  it('等待期间退出登录：不替上一个人打开', async () => {
    const done = openSystem(app)
    session.meId.value = 0
    await done
    expect(page.location.replace).not.toHaveBeenCalled()
    expect(page.close).toHaveBeenCalled()
    expect(h.toast).not.toHaveBeenCalled()
  })

  it('等待期间自己关掉了空白页：不再打开，也不提示', async () => {
    const done = openSystem(app)
    page.closed = true
    await done
    expect(page.location.replace).not.toHaveBeenCalled()
    expect(h.toast).not.toHaveBeenCalled()
  })

  it.each(['javascript:alert(1)', 'file:///C:/a.exe', '', undefined])('登记的地址不是网址（%s）：不打开', async (url) => {
    passwordless(false)
    await openSystem({ ...app, home_url: url })
    expect(page.location.replace).not.toHaveBeenCalled()
    expect(toasts()[0]).toContain('地址不正确')
  })
})

describe('打开接入系统：桌面端', () => {
  beforeEach(() => {
    h.desktop = true
  })

  it('交给系统默认浏览器，不开桌面端自己的窗口', async () => {
    await openSystem(app)
    expect(open).not.toHaveBeenCalled()
    expect(h.invoke).toHaveBeenCalledWith('open_external', { url: OPEN })
  })

  it('默认浏览器打不开：提示里不带登录码', async () => {
    h.invoke.mockRejectedValue(new Error(`打不开 ${OPEN}`))
    await openSystem(app)
    expect(toasts()).toEqual(['没能打开系统的默认浏览器，请再试一次'])
  })
})

it('登录码不进日志、提示和界面状态', async () => {
  const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
  await openSystem(app)
  h.desktop = true
  h.invoke.mockRejectedValue(new Error(OPEN))
  await openSystem(app)
  for (const log of logs) expect(log).not.toHaveBeenCalled()
  expect(JSON.stringify([toasts(), state.apps.value, [...opening]])).not.toContain('wl_secret')
})

it('自带功能打开对应的页面；没有 AI 对话时给出说明', () => {
  openBuiltin('notices')
  expect(h.goNotices).toHaveBeenCalledWith({ at: 'list', tab: 'all' })
  openBuiltin('spaces')
  expect(h.goFiles).toHaveBeenCalledWith({ at: 'home' })
  openBuiltin('ai')
  expect(toasts()).toEqual(['还没有 AI 对话'])
  session.hasAiEntry.value = true
  openBuiltin('ai')
  expect(h.openAi).toHaveBeenCalledTimes(1)
})
