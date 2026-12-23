// @vitest-environment node
import { computed } from 'vue'
import { conversationTitle, senderLabel } from '@im/core'
import { beforeEach, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ lookup: vi.fn(), state: 'reconnecting' }))
vi.mock('../../client', () => ({ im: { get state() { return h.state }, apps: { lookup: h.lookup, iconUrl: (a?: { icon_url?: string }) => a?.icon_url } } }))
const { appInfo, appSender, clearApps, keepApps, refreshApp, refreshApps, robotInfo } = await import('../apps')

const app = (id: number, name: string, more = {}) => ({ id, name, desc: '', builtin: false, can_do: [], cannot_do: [], status: 'active', ...more })
const robot = { id: 12, conv_id: 1101, name: '告警机器人', desc: '巡检脚本', format: 'wecom', status: 'active' }
const tick = () => new Promise((r) => setTimeout(r, 0))
const none = () => undefined

beforeEach(() => {
  clearApps()
  h.state = 'reconnecting'
  h.lookup.mockReset().mockImplementation((apps: number[], robots: number[]) =>
    Promise.resolve({ apps: apps.includes(7) ? [app(7, '巡检脚本', { icon_url: '/icon' })] : [], robots: robots.includes(12) ? [robot] : [] }))
})

it('显示到的凑成一批去查，查到后名称、来源自动更新；没有的不反复查', async () => {
  const names = computed(() => [senderLabel({ sender_kind: 'app', sender_id: 7 }, none), senderLabel({ sender_kind: 'robot', sender_id: 12 }, none), conversationTitle({ type: 'app', peer_app_id: 7 }), senderLabel({ sender_kind: 'app', sender_id: 9 }, none)])
  expect(names.value).toEqual(['应用', '机器人', '应用通知', '应用'])
  await tick()
  expect(names.value).toEqual(['巡检脚本', '告警机器人', '巡检脚本', '应用'])
  await tick()
  expect(h.lookup.mock.calls).toEqual([[[7, 9], [12]]])
  expect([appSender('app', 7), appSender('robot', 12), appSender('user', 7)]).toEqual([{ icon: '/icon', from: '巡检脚本' }, { from: '巡检脚本' }, {}])
  // AI 对话有自己的标题
  expect(conversationTitle({ type: 'app', peer_app_id: 7, title: '差旅标准' })).toBe('差旅标准')
})

it('没查成的重新连上后再查；已经查过的也重新查', async () => {
  h.lookup.mockRejectedValueOnce(new Error('断网'))
  appInfo(7)
  await tick()
  appInfo(7)
  await tick()
  expect(h.lookup).toHaveBeenCalledTimes(1)
  refreshApps()
  await tick()
  expect(appInfo(7)?.name).toBe('巡检脚本')
  h.lookup.mockResolvedValue({ apps: [app(7, '机房巡检')], robots: [] })
  refreshApps()
  await tick()
  expect(appInfo(7)?.name).toBe('机房巡检')
})

it('连着服务器时没查成：过 5 秒、15 秒、60 秒再查，查到为止；退出登录后不再查', async () => {
  vi.useFakeTimers()
  try {
    h.state = 'online'
    h.lookup.mockRejectedValue(new Error('500'))
    appInfo(7)
    const calls = async (ms: number) => (await vi.advanceTimersByTimeAsync(ms), h.lookup.mock.calls.length)
    expect([await calls(0), await calls(4_999), await calls(1), await calls(15_000), await calls(59_999)]).toEqual([1, 1, 2, 3, 3])
    h.lookup.mockResolvedValueOnce({ apps: [app(7, '巡检脚本')], robots: [] })
    expect(await calls(1)).toBe(4)
    expect(appInfo(7)?.name).toBe('巡检脚本')
    expect(await calls(600_000)).toBe(4)
    // 查到过以后重新从 5 秒算起
    robotInfo(12)
    expect([await calls(0), await calls(5_000)]).toEqual([5, 6])
    clearApps()
    expect(await calls(600_000)).toBe(6)
  } finally {
    vi.useRealTimers()
  }
})

it('打开应用信息时再查一次：查到之前显示旧的，之后能看到已停用', async () => {
  appInfo(7)
  await tick()
  h.lookup.mockResolvedValue({ apps: [app(7, '巡检脚本', { status: 'disabled' })], robots: [] })
  refreshApp(undefined)
  refreshApp(7)
  expect(appInfo(7)?.status).toBe('active')
  await tick()
  expect(appInfo(7)?.status).toBe('disabled')
  expect(h.lookup).toHaveBeenCalledTimes(2)
})

it('桌面端存一份在本机，下次启动先用；换账号后晚到的结果不要', async () => {
  const write = vi.fn()
  await keepApps(() => Promise.resolve(undefined), write)
  robotInfo(12)
  await tick()
  expect(write).toHaveBeenCalledWith({ apps: [], robots: [robot] })
  clearApps()
  h.lookup.mockRejectedValue(new Error('断网'))
  await keepApps(() => Promise.resolve({ apps: [app(7, '旧名')], robots: [] }), write)
  expect(appInfo(7)?.name).toBe('旧名')
  // 读本机的慢了、已经从服务器查到时，不用旧的盖掉
  h.lookup.mockResolvedValue({ apps: [app(7, '新名')], robots: [] })
  await keepApps(async () => {
    refreshApps()
    await tick()
    return { apps: [app(7, '旧名')], robots: [] }
  }, write)
  expect(appInfo(7)?.name).toBe('新名')

  let done!: (v: unknown) => void
  h.lookup.mockReturnValue(new Promise((r) => (done = r)))
  robotInfo(12)
  await tick()
  clearApps()
  done({ apps: [], robots: [robot] })
  await tick()
  h.lookup.mockResolvedValue({ apps: [], robots: [] })
  expect(robotInfo(12)).toBeUndefined()
})
