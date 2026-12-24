import { ApiError } from '@im/core'
import type { Robot } from '@im/protocol'
import { effectScope } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ robots: vi.fn(), addRobot: vi.fn(), updateRobot: vi.fn(), enableRobot: vi.fn(), resetRobotKey: vi.fn(), resetRobotSecret: vi.fn(), removeRobot: vi.fn() }))
const toast = vi.hoisted(() => vi.fn())
vi.mock('../../client', () => ({ im: { convs: api } }))
vi.mock('../../im/apps', () => ({ refreshRobot: vi.fn() }))
vi.mock('../../im/notify', () => ({ toast }))
const { blockedText, checkDraft, draftOf, parseIps, rebase, robotChanges, useRobots } = await import('../robots')

const robot = (id: number, more: Partial<Robot> = {}): Robot =>
  ({ id, conv_id: 1101, name: '告警机器人', desc: '巡检脚本', format: 'wecom', sign_enabled: false, ip_allowlist: [], status: 'active', disabled_by_admin: false, created_by: { id: 9, display_name: '王强' }, created_at: '', ...more }) as Robot

async function open(items: Robot[] = [robot(12)]) {
  api.robots.mockResolvedValue({ items, can_manage: true, max_robots: 10 })
  const bots = useRobots(() => 1101, () => 9)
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
    expect(await bots.update(r, draftOf(r), draftOf(r))).toBe(true)
    expect(api.updateRobot).not.toHaveBeenCalled()
    api.updateRobot.mockResolvedValue({ robot: { ...r, desc: '' } })
    await bots.update(r, draftOf(r), { ...draftOf(r), desc: ' ', ips: '' })
    expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { desc: '', ip_allowlist: [] })
    expect(bots.secret.value).toBeUndefined()
    api.updateRobot.mockResolvedValue({ robot: { ...r, sign_enabled: true }, credentials: { sign_secret: 'SEC2' } })
    await bots.update(r, draftOf(r), { ...draftOf(r), sign: true })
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

  it('停用没收到结果：不说没有连上服务器，让人看列表里的状态', async () => {
    const bots = await open()
    api.enableRobot.mockRejectedValue(new ApiError(504, 'internal', '请求失败（504）'))
    api.robots.mockResolvedValue({ items: [robot(12, { status: 'disabled' })], can_manage: true, max_robots: 10 })
    await bots.setEnabled(robot(12), false)
    expect(toast.mock.lastCall![0]).toBe('没有收到“告警机器人”的停用结果，请看看列表里是不是已经停用')
  })

  it('启用、停用、重置、删除没做成：都写明是哪个机器人，等结果时可能已经打开了别的', async () => {
    const r = robot(12)
    const bots = await open([r, robot(13, { name: '构建通知' })])
    const cases = [
      [api.enableRobot, () => bots.setEnabled(r, false), '“告警机器人”没有停用'],
      [api.enableRobot, () => bots.setEnabled(r, true), '“告警机器人”没有启用'],
      [api.resetRobotKey, () => bots.resetUrl(r), '“告警机器人”的地址没有重置'],
      [api.resetRobotSecret, () => bots.resetKey(r), '“告警机器人”的签名密钥没有重置'],
      [api.removeRobot, () => bots.remove(r), '“告警机器人”没有删除'],
    ] as const
    for (const [call, act, refused] of cases) {
      call.mockRejectedValueOnce(new ApiError(404, 'not_found', '机器人不存在'))
      await act()
      expect(toast.mock.lastCall![0]).toBe(`${refused}：机器人不存在`)
      call.mockRejectedValueOnce(new ApiError(504, 'internal', '请求失败（504）'))
      await act()
      expect(toast.mock.lastCall![0]).toMatch(/^没有收到“告警机器人”的(停用|启用|重置|删除)结果，/)
    }
  })

  it('添加时启用了签名、没收到结果：说明地址和密钥都要重置，多出来的那个提醒没有拿到密钥', async () => {
    const same = robot(12, { name: '甲', sign_enabled: true })
    const bots = await open([same])
    api.addRobot.mockRejectedValue(new ApiError(504, 'internal', '请求失败（504）'))
    api.robots.mockResolvedValue({ items: [same, robot(14, { name: '甲', sign_enabled: true })], can_manage: true, max_robots: 10 })
    await bots.add({ ...draftOf(), name: '甲 ', sign: true })
    expect(toast.mock.lastCall![0]).toContain('把地址和签名密钥各重置一次')
    await vi.waitFor(() => expect(bots.keyless.value).toEqual([14]))
    await bots.add({ ...draftOf(), name: '乙' })
    expect(toast.mock.lastCall![0]).toContain('把地址重置一次')
  })

  it('没有拿到密钥的提醒：不认到别人加的同名机器人上；拿到别的机器人的密钥后还在', async () => {
    const others = robot(20, { name: '甲', sign_enabled: true, created_by: { id: 12, display_name: '赵磊' } })
    const mine = robot(101, { name: '甲', sign_enabled: true })
    const lose = async (...items: Robot[]) => {
      const bots = await open([])
      api.addRobot.mockRejectedValueOnce(new ApiError(504, 'internal', '请求失败（504）'))
      api.robots.mockResolvedValue({ items, can_manage: true, max_robots: 10 })
      await bots.add({ ...draftOf(), name: '甲', sign: true })
      await vi.waitFor(() => expect(bots.unsureAdd.value).toBeUndefined())
      return bots
    }
    expect((await lose(others)).keyless.value).toEqual([]) // 本人的没有建成
    const bots = await lose(others, mine)
    expect(bots.keyless.value).toEqual([101])
    api.addRobot.mockResolvedValue({ robot: robot(102, { name: '乙', sign_enabled: true }), credentials: { webhook_url: 'https://im.local/hooks/robot/k', sign_secret: 'SEC' } })
    await bots.add({ ...draftOf(), name: '乙', sign: true })
    expect([bots.secret.value?.key, bots.keyless.value]).toEqual(['SEC', [101]])
  })

  it('保存前取最新的：接着要拿密钥的，从取的时候起就算没存好', async () => {
    const bots = await open()
    for (const forKey of [true, false]) {
      let answer!: (v: unknown) => void
      api.robots.mockReturnValueOnce(new Promise((r) => (answer = r)))
      const done = bots.recheck(forKey)
      expect([bots.busy.value, bots.unsaved.value]).toEqual([true, forKey])
      answer({ items: [robot(12)], can_manage: true, max_robots: 10 })
      expect([await done, bots.busy.value, bots.unsaved.value]).toEqual([true, false, false])
    }
  })

  it('添加没收到结果、列表也没取到：取到以前不能再添加；别的操作成功后自己重新取', async () => {
    const bots = await open()
    api.addRobot.mockRejectedValue(new TypeError('Failed to fetch'))
    api.robots.mockRejectedValue(new ApiError(502, 'internal', '请求失败（502）'))
    await bots.add({ ...draftOf(), name: '甲' })
    await vi.waitFor(() => expect(bots.failed.value).toBe(true))
    expect(await bots.add({ ...draftOf(), name: '甲' })).toBe(false)
    expect(api.addRobot).toHaveBeenCalledTimes(1)
    api.robots.mockResolvedValue({ items: [robot(12), robot(14, { name: '甲' })], can_manage: true, max_robots: 10 })
    api.enableRobot.mockResolvedValue(robot(12))
    await bots.setEnabled(robot(12), true)
    await vi.waitFor(() => expect(bots.unsureAdd.value).toBeUndefined())
    expect([bots.failed.value, bots.robots.value.map((r) => r.id)]).toEqual([false, [12, 14]])
  })

  it('添加被拒绝（4xx）：不算没收到结果，改了就能再添加', async () => {
    const bots = await open()
    api.addRobot.mockRejectedValue(new ApiError(409, 'conflict', '机器人数量已达上限'))
    await bots.add({ ...draftOf(), name: '甲' })
    expect([bots.unsureAdd.value, toast.mock.lastCall![0]]).toEqual([undefined, '机器人数量已达上限'])
  })

  it('重置时没收到回应、代理超时或服务端正在切换：说明旧地址可能已经失效，不留半截状态', async () => {
    const bots = await open()
    for (const e of [new TypeError('Failed to fetch'), new ApiError(502, 'internal', '请求失败（502）'), new ApiError(504, 'internal', '请求失败（504）')]) {
      toast.mockReset()
      api.resetRobotKey.mockRejectedValue(e)
      await bots.resetUrl(robot(12))
      expect(toast.mock.lastCall![0]).toContain('旧地址可能已经失效')
      expect([bots.busy.value, bots.unsaved.value, bots.secret.value]).toEqual([false, false, undefined])
    }
  })

  it('保存失败、别人又改过：没动过的栏目换成新值，再保存只发自己改的', async () => {
    const old = robot(12)
    const now = robot(12, { sign_enabled: true, ip_allowlist: ['10.10.2.15'], desc: '乙写的' })
    const [base, draft] = [draftOf(old), { ...draftOf(old), name: '新名称', desc: '甲写的' }]
    const bots = await open([old])
    api.updateRobot.mockRejectedValueOnce(new ApiError(503, 'internal', '请求失败（503）'))
    api.robots.mockResolvedValue({ items: [now], can_manage: true, max_robots: 10 })
    await bots.update(old, base, draft)
    await vi.waitFor(() => expect(bots.robots.value[0]!.sign_enabled).toBe(true))
    expect(rebase(base, draft, draftOf(now))).toEqual(['desc']) // 两人都改了说明：提醒核对
    expect(draft).toMatchObject({ name: '新名称', desc: '甲写的', sign: true, ips: '10.10.2.15' })
    api.updateRobot.mockResolvedValue({ robot: now })
    await bots.update(now, base, draft)
    expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { name: '新名称', desc: '甲写的' })
  })

  it('保存被拒绝、没收到结果：提示里都写明是哪个机器人', async () => {
    const r = robot(12)
    const bots = await open([r])
    const save = async (e: unknown, sign: boolean) => {
      api.updateRobot.mockRejectedValueOnce(e)
      await bots.update(r, draftOf(r), { ...draftOf(r), desc: '新说明', sign })
      return toast.mock.lastCall![0] as string
    }
    expect(await save(new ApiError(504, 'internal', '请求失败（504）'), true)).toBe('没有收到“告警机器人”的保存结果，请看看有没有保存上；签名校验如果已经启用，请重置一次它的签名密钥')
    expect(await save(new TypeError('Failed to fetch'), false)).toBe('没有收到“告警机器人”的保存结果，请看看有没有保存上')
    expect(await save(new ApiError(404, 'not_found', '机器人不存在'), false)).toBe('“告警机器人”没有保存：机器人不存在')
  })

  it('启用签名其实上次已经成功：这次没有密钥，提醒重置，拿到后不再提醒', async () => {
    const r = robot(12)
    const bots = await open([r])
    api.updateRobot.mockResolvedValue({ robot: { ...r, sign_enabled: true } })
    await bots.update(r, draftOf(r), { ...draftOf(r), sign: true })
    expect([toast.mock.lastCall![0], bots.keyless.value]).toEqual([expect.stringContaining('请重置一次签名密钥'), [12]])
    api.resetRobotSecret.mockResolvedValue({ sign_secret: 'SEC3' })
    await bots.resetKey(r)
    expect([bots.secret.value?.key, bots.keyless.value]).toEqual(['SEC3', []])
  })

  it('等结果时界面已经关掉：说明地址没有显示出来', async () => {
    api.robots.mockResolvedValue({ items: [robot(12)], can_manage: true, max_robots: 10 })
    const scope = effectScope()
    const bots = scope.run(() => useRobots(() => 1101, () => 9))!
    let answer!: (v: unknown) => void
    api.resetRobotKey.mockReturnValue(new Promise((r) => (answer = r)))
    const done = bots.resetUrl(robot(12))
    scope.stop()
    answer({ webhook_url: 'https://im.local/hooks/robot/new' })
    await done
    expect(toast.mock.lastCall![0]).toContain('没有显示出来')
    expect(toast.mock.lastCall![0]).not.toContain('hooks')
  })

  it('已经不在群里：去掉管理入口，只通知一次；断网时不去掉', async () => {
    const lost = vi.fn()
    api.robots.mockResolvedValue({ items: [robot(12)], can_manage: true, max_robots: 10 })
    const bots = useRobots(() => 1101, () => 9, lost)
    await bots.load()
    api.robots.mockRejectedValue(new TypeError('Failed to fetch'))
    await bots.load()
    expect([bots.list.value!.can_manage, lost.mock.calls.length]).toEqual([true, 0])
    api.robots.mockRejectedValue(new ApiError(403, 'not_member', '你不是这个群的成员'))
    await bots.load()
    await bots.load()
    expect([bots.list.value!.can_manage, lost.mock.calls.length]).toEqual([false, 1])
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
