import { ApiError } from '@im/core'
import type { Robot } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ robots: vi.fn(), addRobot: vi.fn(), updateRobot: vi.fn(), enableRobot: vi.fn(), resetRobotKey: vi.fn(), resetRobotSecret: vi.fn(), removeRobot: vi.fn() }))
const toast = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { convs: api } }))
vi.mock('../../im/apps', () => ({ refreshRobot: vi.fn() }))
vi.mock('../../im/notify', () => ({ toast }))
const { blockedText, checkDraft, draftOf, parseIps, robotChanges, useRobots } = await import('../robots')

const robot = (id: number, more: Partial<Robot> = {}): Robot =>
  ({ id, conv_id: 1101, name: '告警机器人', desc: '巡检脚本', format: 'wecom', sign_enabled: false, ip_allowlist: [], status: 'active', disabled_by_admin: false, created_by: { id: 9, display_name: '王强' }, created_at: '', ...more }) as Robot

async function open(items: Robot[] = [robot(12)]) {
  api.robots.mockResolvedValue({ items, can_manage: true, max_robots: 10 })
  const bots = useRobots(() => 1101)
  await bots.load()
  return bots
}

beforeEach(() => {
  for (const f of Object.values(api)) f.mockReset()
  toast.mockReset()
})

describe('填写检查', () => {
  it('IP 白名单：换行、逗号、空格都能分开，重复的只留一个；写错的指出是哪个', () => {
    expect(parseIps(' 10.10.2.15，10.10.2.0/24\n10.10.2.15; fd00::1 ')).toEqual(['10.10.2.15', '10.10.2.0/24', 'fd00::1'])
    const ips = (text: string) => checkDraft({ ...draftOf(), name: '甲', ips: text }).ips
    expect(ips('10.10.2.15 0.0.0.0/0 fd00::/8')).toBeUndefined()
    for (const bad of ['10.10.2', '10.10.2.256', '10.10.2.1/33', '1.2.3.4.5', '1.2.3.4.', '01.2.3.4', 'localhost']) expect(ips(`10.10.2.15\n${bad}`), bad).toContain(`“${bad}”`)
    expect(ips(Array.from({ length: 21 }, (_, i) => `10.0.0.${i}`).join('\n'))).toContain('最多 20 条')
  })

  it('名称必填；不能用的原因', () => {
    expect(checkDraft({ ...draftOf(), name: '  ' }).name).toBe('请填写名称')
    expect([blockedText(undefined), blockedText('feature_disabled'), blockedText('robot_dept_not_allowed')]).toEqual(['', '系统管理员已关闭群机器人', '本群所在部门不能使用群机器人'])
  })
})

describe('管理机器人', () => {
  it('添加：地址和密钥都复制过才算存好；等结果的时候也算没存好', async () => {
    const bots = await open()
    let answer!: (v: unknown) => void
    api.addRobot.mockReturnValue(new Promise((r) => (answer = r)))
    const before = robotChanges.value
    const done = bots.add({ name: ' 机房环境监测 ', desc: '', format: 'native', sign: true, ips: '10.10.2.15' })
    expect([bots.busy.value, bots.unsaved.value]).toEqual([true, true])
    expect(await bots.remove(robot(12))).toBe(false) // 一次只做一件
    answer({ robot: robot(14, { name: '机房环境监测' }), credentials: { webhook_url: 'https://im.local/hooks/robot/k', sign_secret: 'SEC1' } })
    expect(await done).toBe(true)
    expect(api.addRobot).toHaveBeenCalledWith(1101, { name: '机房环境监测', desc: '', format: 'native', sign_enabled: true, ip_allowlist: ['10.10.2.15'] })
    expect(bots.robots.value.map((r) => r.id)).toEqual([12, 14])
    expect(robotChanges.value).toBe(before + 1)
    bots.secret.value!.copied.push('https://im.local/hooks/robot/k')
    expect(bots.unsaved.value).toBe(true)
    bots.secret.value!.copied.push('SEC1')
    expect(bots.unsaved.value).toBe(false)
  })

  it('修改：只发改过的；没改动不发；刚启用签名时给出密钥', async () => {
    const r = robot(12, { ip_allowlist: ['10.10.2.15'] })
    const bots = await open([r])
    expect(await bots.update(r, draftOf(r))).toBe(true)
    expect(api.updateRobot).not.toHaveBeenCalled()
    api.updateRobot.mockResolvedValue({ robot: { ...r, desc: '' } })
    await bots.update(r, { ...draftOf(r), desc: ' ', ips: '' })
    expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { desc: '', ip_allowlist: [] })
    expect(bots.secret.value).toBeUndefined()
    api.updateRobot.mockResolvedValue({ robot: { ...r, sign_enabled: true }, credentials: { sign_secret: 'SEC2' } })
    await bots.update(r, { ...draftOf(r), sign: true })
    expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { sign_enabled: true })
    expect(bots.secret.value).toMatchObject({ key: 'SEC2', url: undefined })
  })

  it('出错：写在对应的栏目下面，其余弹提示，并重新取列表', async () => {
    const bots = await open()
    api.addRobot.mockRejectedValue(new ApiError(400, 'invalid_request', '参数不正确', { fields: { ip_allowlist: 'invalid' } }))
    expect(await bots.add({ ...draftOf(), name: '甲', ips: 'fd00::zz' })).toBe(false)
    expect([Object.keys(bots.errors.value), toast.mock.calls.length, bots.unsaved.value]).toEqual([['ips'], 0, false])
    api.enableRobot.mockRejectedValue(new ApiError(403, 'robot_disabled_by_admin', '这个机器人被系统管理员停用，不能自行启用'))
    api.robots.mockResolvedValue({ items: [robot(12, { status: 'disabled', disabled_by_admin: true })], can_manage: true, max_robots: 10 })
    await bots.setEnabled(robot(12), true)
    expect(toast.mock.lastCall![0]).toContain('系统管理员停用')
    await vi.waitFor(() => expect(bots.robots.value[0]!.disabled_by_admin).toBe(true))
  })

  it('重置时没收到回应：说明旧地址可能已经失效，不留半截状态', async () => {
    const bots = await open()
    api.resetRobotKey.mockRejectedValue(new TypeError('Failed to fetch'))
    await bots.resetUrl(robot(12))
    expect(toast.mock.lastCall![0]).toContain('旧地址可能已经失效')
    expect([bots.busy.value, bots.unsaved.value, bots.secret.value]).toEqual([false, false, undefined])
  })

  it('删除以后，晚到的旧列表不把它带回来', async () => {
    const bots = await open()
    let late!: (v: unknown) => void
    api.robots.mockReturnValue(new Promise((r) => (late = r)))
    void bots.load()
    api.removeRobot.mockResolvedValue(undefined)
    await bots.remove(robot(12))
    late({ items: [robot(12)], can_manage: true, max_robots: 10 })
    await Promise.resolve()
    expect(bots.robots.value).toEqual([])
  })
})
