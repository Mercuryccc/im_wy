import { ApiError } from '@im/core'
import { createPinia, setActivePinia } from 'pinia'
import type { Router } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({
  state: 'online',
  onState: undefined as ((s: string) => void) | undefined,
  onWipe: undefined as ((msg: string) => void) | undefined,
  me: vi.fn(),
  get: vi.fn(),
}))
/** 同连接层：状态变成未登录时马上通知。 */
const signedOut = () => {
  h.state = 'anonymous'
  h.onState?.('anonymous')
}
vi.mock('../../client', () => ({
  adminClient: {
    get state() {
      return h.state
    },
    onStateChange: (cb: (s: string) => void) => ((h.onState = cb), () => (h.onState = undefined)),
    onWiped: (cb: (msg: string) => void) => ((h.onWipe = cb), () => (h.onWipe = undefined)),
    api: { me: h.me },
    login: async () => ((h.state = 'online'), 'ok'),
    rest: { get: h.get },
    logout: async () => signedOut(),
  },
}))
const closeBoxes = vi.hoisted(() => vi.fn())
vi.mock('../../components/common/useConfirm', () => ({ closeMessageBoxes: closeBoxes }))
const { useAuthStore } = await import('../../auth')
const { watchSession } = await import('../../session')

const me = (...roles: string[]) => ({ id: 9, username: 'IT0021', display_name: '王强', roles: roles.map((role) => ({ role })) })
const FIVE_MIN = 5 * 60_000
const replace = vi.fn()
let stop: () => void
let path = '/users'
let arrived: ((to: { path: string }) => void) | undefined

async function open(roles?: string[]) {
  h.me.mockResolvedValue(me('sysadmin'))
  const router = {
    replace,
    currentRoute: { get value() { return { path, meta: { roles } } } },
    afterEach: (cb: typeof arrived) => ((arrived = cb), () => (arrived = undefined)),
  }
  stop = watchSession(router as unknown as Router)
  const auth = useAuthStore()
  await auth.fetchMe()
  return auth
}

beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  h.state = 'online'
  path = '/users'
  for (const f of [h.me, h.get, replace, closeBoxes]) f.mockReset()
})
afterEach(() => {
  stop()
  vi.useRealTimers()
})

it('会话失效：清掉身份、回登录页并说明；本人退出登录不说明', async () => {
  const auth = await open()
  signedOut()
  expect([auth.identity, auth.notice]).toEqual([undefined, '登录已失效，请重新登录。'])
  expect(replace.mock.calls).toEqual([['/login']])
  h.onWipe?.('本设备的数据已被管理员清除')
  expect(auth.notice).toBe('本设备的数据已被管理员清除')

  auth.notice = ''
  h.state = 'online'
  await auth.fetchMe()
  await auth.logout()
  expect([auth.identity, auth.notice, replace.mock.calls.length]).toEqual([undefined, '', 1])
})

it('每 5 分钟重新取角色：连不上时不动；进不了现在这页的回首页；没有角色了回登录页', async () => {
  const auth = await open(['sysadmin'])
  h.me.mockRejectedValueOnce(new TypeError('断网'))
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.isSysadmin, replace.mock.calls.length]).toEqual([true, 0])
  h.me.mockResolvedValue(me('dept_admin'))
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.isDeptAdmin, auth.isSysadmin, replace.mock.calls]).toEqual([true, false, [['/']]])
  h.me.mockResolvedValue(me())
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect(auth.identity).toBeUndefined()
  expect(auth.notice).toContain('管理权限已取消')
  expect(replace).toHaveBeenLastCalledWith('/login')
  // 退出后不再取
  const asked = h.me.mock.calls.length
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect(h.me).toHaveBeenCalledTimes(asked)
})

it('取角色时令牌已被吊销：经 rest 刷新令牌再取；刷新被拒就回登录页', async () => {
  const auth = await open()
  const denied = new ApiError(401, 'unauthorized', '登录已失效，请重新登录')
  h.me.mockRejectedValueOnce(denied)
  h.get.mockResolvedValueOnce({})
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.isSysadmin, h.get.mock.calls]).toEqual([true, [['/auth/me']]])
  h.me.mockRejectedValueOnce(denied)
  h.get.mockImplementationOnce(async () => (signedOut(), Promise.reject(denied)))
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.identity, replace.mock.calls]).toEqual([undefined, [['/login']]])
})

it('同一浏览器换了人登录：不把页面交给那个人，回登录页', async () => {
  const auth = await open()
  h.me.mockResolvedValue({ ...me('sysadmin'), id: 21 })
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.identity, auth.notice, replace.mock.calls]).toEqual([undefined, '登录已失效，请重新登录。', [['/login']]])
})

it('取角色的途中退出了：不把身份又放回来', async () => {
  const auth = await open()
  h.me.mockImplementationOnce(async () => (void auth.logout(), me('sysadmin')))
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect(auth.identity).toBeUndefined()
})

it('到了登录页就关掉确认框，去别的页不关', async () => {
  await open()
  arrived?.({ path: '/users' })
  expect(closeBoxes).not.toHaveBeenCalled()
  arrived?.({ path: '/login' })
  expect(closeBoxes).toHaveBeenCalledTimes(1)
})

it('没有后台权限的账号停在登录页：之后失效了不留提示，换管理员登录再退出也看不到', async () => {
  const auth = await open()
  path = '/login'
  h.me.mockResolvedValue(me())
  await auth.fetchMe()
  await vi.advanceTimersByTimeAsync(FIVE_MIN)
  expect([auth.identity, auth.notice]).toEqual([undefined, ''])
  auth.notice = '以前留下的'
  h.me.mockResolvedValue(me('sysadmin'))
  await auth.login('IT0021', 'x')
  expect(auth.notice).toBe('')
  auth.notice = '以前留下的'
  await auth.logout()
  expect(auth.notice).toBe('')
})
