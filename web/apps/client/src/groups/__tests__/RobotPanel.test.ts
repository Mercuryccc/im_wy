import { flushPromises, mount } from '@vue/test-utils'
import { ApiError } from '@im/core'
import type { Robot } from '@im/protocol'
import { beforeEach, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const api = vi.hoisted(() => ({ robots: vi.fn(), addRobot: vi.fn(), updateRobot: vi.fn(), enableRobot: vi.fn(), removeRobot: vi.fn(), resetRobotKey: vi.fn() }))
const copyText = vi.hoisted(() => vi.fn(async () => true))
vi.mock('../../client', () => ({ im: { convs: api } }))
vi.mock('../../im/apps', () => ({ refreshRobot: vi.fn() }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
const toast = vi.hoisted(() => vi.fn())
vi.mock('../../im/notify', () => ({ toast }))
vi.mock('../../im/clipboard', () => ({ copyText }))
const { default: RobotPanel } = await import('../RobotPanel.vue')

const robot = (id: number, name: string, more: Partial<Robot> = {}) =>
  ({ id, conv_id: 1101, name, desc: '巡检脚本', format: 'wecom', sign_enabled: false, status: 'active', disabled_by_admin: false, created_by: { id: 9, display_name: '王强' }, created_at: '', ...more }) as Robot

async function open(res: object) {
  api.robots.mockResolvedValue({ items: [], can_manage: true, max_robots: 10, ...res })
  const w = track(mount(RobotPanel, { props: { convId: 1101, manager: true, me: 9 }, attachTo: document.body }))
  await flushPromises()
  return w
}
type W = Awaited<ReturnType<typeof open>>
const labels = (w: W) => w.findAll('button').map((b) => b.text())
const press = async (w: W, text: string) => {
  await w.findAll('button').filter((b) => b.text() === text).at(-1)!.trigger('click')
  await flushPromises()
}

beforeEach(() => {
  for (const f of Object.values(api)) f.mockReset()
  toast.mockReset()
})

it('普通成员：只看列表，没有添加、停用、删除、设置', async () => {
  const w = await open({ items: [robot(12, '告警机器人')], can_manage: false })
  expect(w.text()).toContain('巡检脚本 · 企业微信格式')
  expect(labels(w)).toEqual([])
  expect(w.find('form').exists()).toBe(false)
})

it('被关闭、部门不允许：说明原因，不能添加和修改，仍能停用、删除、重置地址', async () => {
  const w = await open({ items: [robot(12, '告警机器人')], blocked_reason: 'robot_dept_not_allowed' })
  expect(w.get('.note').text()).toContain('本群所在部门不能使用群机器人')
  expect([w.find('form').exists(), labels(w)]).toEqual([false, ['设置', '停用', '删除']])
  await press(w, '设置')
  expect([w.find('form').exists(), labels(w)]).toEqual([false, ['返回列表', '重置地址']])
})

it('系统管理员停用的没有启用按钮；到上限时说明，不再显示表单', async () => {
  const w = await open({ items: [robot(12, '甲', { status: 'disabled', disabled_by_admin: true }), robot(13, '乙', { status: 'disabled' })], max_robots: 2 })
  expect(w.findAll('.rb').map((c) => c.findAll('button').map((b) => b.text()))).toEqual([['设置', '删除'], ['设置', '启用', '删除']])
  expect(w.text()).toContain('系统管理员已停用')
  expect([w.find('form').exists(), w.text().includes('已达上限（2 个）')]).toEqual([false, true])
})

it('添加：成功后显示一次地址；没复制就点完成会先问，复制过直接关', async () => {
  const w = await open({})
  await w.get('form').trigger('submit')
  expect(w.get('.errt').text()).toBe('请填写名称')
  expect(api.addRobot).not.toHaveBeenCalled()
  await w.get('input[type=text]').setValue('机房环境监测')
  api.addRobot.mockResolvedValue({ robot: robot(14, '机房环境监测'), credentials: { webhook_url: 'https://im.local/hooks/robot/k' } })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect((w.get('.whk input').element as HTMLInputElement).value).toBe('https://im.local/hooks/robot/k')
  await press(w, '完成')
  expect(w.find('[role=alertdialog]').exists()).toBe(true)
  await press(w, '回去复制')
  await press(w, '复制')
  expect(copyText).toHaveBeenCalledWith('https://im.local/hooks/robot/k')
  await press(w, '完成')
  expect([w.find('.whk').exists(), w.text().includes('机房环境监测')]).toEqual([false, true])
  expect((w.get('input[type=text]').element as HTMLInputElement).value).toBe('') // 换了一张空表单
})

it('删除要先确认', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '删除')
  expect(api.removeRobot).not.toHaveBeenCalled()
  api.removeRobot.mockResolvedValue(undefined)
  await press(w, '删除')
  expect(api.removeRobot).toHaveBeenCalledWith(1101, 12)
  expect(w.findAll('.rb')).toHaveLength(0)
})

it('转让群主以后马上没有管理入口，不等列表重新取', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  expect(labels(w)).toContain('停用')
  await w.setProps({ manager: false })
  expect([labels(w), w.find('form').exists()]).toEqual([[], false])
})

it('设置里没保存的改动：重置地址、点完成以后还在', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  await w.get('textarea').setValue('10.10.2.15')
  api.resetRobotKey.mockResolvedValue({ webhook_url: 'https://im.local/hooks/robot/new' })
  await press(w, '重置地址')
  await press(w, '重置')
  expect(w.find('.whk').exists()).toBe(true)
  await press(w, '复制')
  await press(w, '完成')
  expect((w.get('textarea').element as HTMLTextAreaElement).value).toBe('10.10.2.15')
  expect(api.updateRobot).not.toHaveBeenCalled()
})

it('保存失败、别人改过同一项：说明改成了什么，核对后再保存', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  await w.get('input[type=text]').setValue('甲起的名')
  // 取过最新的以后、提交的时候别人才改
  api.updateRobot.mockImplementationOnce(async () => {
    api.robots.mockResolvedValue(list(robot(12, '乙起的名', { ip_allowlist: ['10.10.2.15'] })))
    throw new ApiError(503, 'internal', '请求失败（503）')
  })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateRobot).toHaveBeenCalledTimes(1)
  expect(w.get('.note').text()).toContain('名称改成了“乙起的名”')
  expect((w.get('textarea').element as HTMLTextAreaElement).value).toBe('10.10.2.15')
  api.updateRobot.mockResolvedValue({ robot: robot(12, '甲起的名') })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { name: '甲起的名' })
})

const list = (...items: Robot[]) => ({ items, can_manage: true, max_robots: 10 })
const ips = (w: W) => (w.get('textarea').element as HTMLTextAreaElement).value

it('打开抽屉以后别人改过：点“设置”时换成最新的', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  api.robots.mockResolvedValue(list(robot(12, '告警机器人', { ip_allowlist: ['10.10.2.15'] })))
  await press(w, '设置')
  expect(ips(w)).toBe('10.10.2.15')
})

it('保存前别人刚改了同一项：先不提交，说明改成了什么；再点一次才换成自己的', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  await w.get('textarea').setValue('10.10.9.9')
  api.robots.mockResolvedValue(list(robot(12, '乙起的名', { ip_allowlist: ['10.10.2.15'] })))
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateRobot).not.toHaveBeenCalled()
  expect(w.get('.note').text()).toContain('IP 白名单改成了“10.10.2.15”')
  api.updateRobot.mockResolvedValue({ robot: robot(12, '乙起的名', { ip_allowlist: ['10.10.9.9'] }) })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateRobot.mock.calls).toEqual([[1101, 12, { ip_allowlist: ['10.10.9.9'] }]])
})

it('保存前没取到最新的、机器人已经被删：不提交，说明没有保存', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  await w.get('textarea').setValue('10.10.9.9')
  api.robots.mockRejectedValue(new TypeError('Failed to fetch'))
  await w.get('form').trigger('submit')
  await flushPromises()
  expect([toast.mock.lastCall![0], ips(w)]).toEqual([expect.stringContaining('这次没有保存'), '10.10.9.9'])
  api.robots.mockResolvedValue(list())
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(toast.mock.lastCall![0]).toContain('已经被别人删除')
  expect(api.updateRobot).not.toHaveBeenCalled()
})

/** 打开第一个的设置、改好、点保存，按住取列表的回应。 */
async function hold(change: (w: W) => Promise<void>) {
  const w = await open({ items: [robot(12, '告警机器人'), robot(13, '构建通知')] })
  await w.findAll('.rb')[0]!.findAll('button').find((b) => b.text() === '设置')!.trigger('click')
  await flushPromises()
  await change(w)
  let answer!: (v: unknown) => void
  api.robots.mockReturnValueOnce(new Promise((r) => (answer = r)))
  await w.get('form').trigger('submit')
  return { w, answer }
}
const setIp = async (w: W) => void (await w.get('textarea').setValue('10.10.9.9'))

it('保存途中返回列表、打开另一个机器人：仍然存到原来那个上，新打开的不收起来', async () => {
  const { w, answer } = await hold(setIp)
  await press(w, '返回列表')
  await w.findAll('.rb')[1]!.findAll('button').find((b) => b.text() === '设置')!.trigger('click')
  await flushPromises()
  api.updateRobot.mockResolvedValue({ robot: robot(12, '告警机器人', { ip_allowlist: ['10.10.9.9'] }) })
  answer(list(robot(12, '告警机器人'), robot(13, '构建通知')))
  await flushPromises()
  expect(api.updateRobot.mock.calls).toEqual([[1101, 12, { ip_allowlist: ['10.10.9.9'] }]])
  expect([(w.get('input[type=text]').element as HTMLInputElement).value, ips(w)]).toEqual(['构建通知', ''])
})

it('保存途中只返回列表：照常保存，不说成被删除', async () => {
  const { w, answer } = await hold(setIp)
  await press(w, '返回列表')
  api.updateRobot.mockResolvedValue({ robot: robot(12, '告警机器人', { ip_allowlist: ['10.10.9.9'] }) })
  answer(list(robot(12, '告警机器人'), robot(13, '构建通知')))
  await flushPromises()
  expect(api.updateRobot).toHaveBeenCalledTimes(1)
  expect(toast.mock.calls.map((c) => c[0])).toEqual(['已保存'])
})

it('保存途中关了抽屉，别人又改了同一项：说明没有保存', async () => {
  const { w, answer } = await hold(setIp)
  w.unmount()
  answer(list(robot(12, '告警机器人', { ip_allowlist: ['10.1.1.1'] })))
  await flushPromises()
  expect(api.updateRobot).not.toHaveBeenCalled()
  expect(toast.mock.lastCall![0]).toContain('没有保存')
})

it('保存前别人已经启用签名：说明没有新的密钥；别的栏目照常保存', async () => {
  const sign = async (w: W) => void (await w.get('input[type=checkbox]').setValue(true))
  const first = await hold(sign)
  answerSigned(first.answer)
  await flushPromises()
  expect(api.updateRobot).not.toHaveBeenCalled()
  expect([toast.mock.lastCall![0], labels(first.w).includes('返回列表')]).toEqual([expect.stringContaining('没有新的密钥'), false])
  const second = await hold(async (w) => (await sign(w), await setIp(w)))
  api.updateRobot.mockResolvedValue({ robot: robot(12, '告警机器人', { sign_enabled: true, ip_allowlist: ['10.10.9.9'] }) })
  answerSigned(second.answer)
  await flushPromises()
  expect(api.updateRobot.mock.calls).toEqual([[1101, 12, { ip_allowlist: ['10.10.9.9'] }]])
  expect(toast.mock.lastCall![0]).toContain('没有新的密钥')
})
const answerSigned = (answer: (v: unknown) => void) => answer(list(robot(12, '告警机器人', { sign_enabled: true }), robot(13, '构建通知')))

it('等保存、添加的结果时，兼容格式不能改', async () => {
  const { w, answer } = await hold(setIp)
  const formats = () => w.findAll('[role=group][aria-label="兼容格式"] button').map((b) => (b.element as HTMLButtonElement).disabled)
  expect(formats()).toEqual([true, true, true])
  api.updateRobot.mockRejectedValue(new ApiError(404, 'not_found', '机器人不存在'))
  answer(list(robot(12, '告警机器人'), robot(13, '构建通知')))
  await flushPromises()
  expect(formats()).toEqual([false, false, false])
})

it('启用签名没收到结果、列表也没取到，再点一次保存：说请重置，不说去问别人', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  await w.get('input[type=checkbox]').setValue(true)
  api.updateRobot.mockImplementationOnce(async () => {
    api.robots.mockRejectedValue(new ApiError(502, 'internal', '请求失败（502）'))
    throw new ApiError(504, 'internal', '请求失败（504）')
  })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(toast.mock.lastCall![0]).toContain('没有收到“告警机器人”的保存结果')
  api.robots.mockResolvedValue(list(robot(12, '告警机器人', { sign_enabled: true })))
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(toast.mock.lastCall![0]).toContain('请重置一次')
  expect(toast.mock.lastCall![0]).not.toContain('别人')
  expect(api.updateRobot).toHaveBeenCalledTimes(1)
})

it('保存途中返回列表、又打开同一个，遇到别人改了同一项：说明没有保存', async () => {
  const { w, answer } = await hold(setIp)
  await press(w, '返回列表')
  const now = list(robot(12, '告警机器人', { ip_allowlist: ['10.1.1.1'] }), robot(13, '构建通知'))
  api.robots.mockResolvedValue(now)
  await w.findAll('.rb')[0]!.findAll('button').find((b) => b.text() === '设置')!.trigger('click')
  await flushPromises()
  answer(now)
  await flushPromises()
  expect(api.updateRobot).not.toHaveBeenCalled()
  expect([toast.mock.lastCall![0], w.find('form').exists()]).toEqual([expect.stringContaining('这次没有保存'), true])
})

it('添加没收到结果、列表也没取到：说明列表不是最新的，重试以前不能再添加', async () => {
  const w = await open({})
  await w.get('input[type=text]').setValue('机房环境监测')
  api.addRobot.mockRejectedValue(new ApiError(504, 'internal', '请求失败（504）'))
  api.robots.mockRejectedValue(new ApiError(502, 'internal', '请求失败（502）'))
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(w.get('.note').text()).toContain('列表也没有取到')
  expect(labels(w)).not.toContain('添加')
  await w.get('form').trigger('submit')
  expect(api.addRobot).toHaveBeenCalledTimes(1)
  api.robots.mockResolvedValue(list(robot(14, '机房环境监测')))
  await press(w, '重试')
  expect([w.findAll('.rb').length, labels(w).includes('添加'), w.text().includes('没有取到')]).toEqual([1, true, false])
})

it('只选中地址的一段按 Ctrl+C：复制到的是完整地址', async () => {
  const w = await open({ items: [robot(12, '告警机器人')] })
  await press(w, '设置')
  api.resetRobotKey.mockResolvedValue({ webhook_url: 'https://im.local/hooks/robot/new' })
  await press(w, '重置地址')
  await press(w, '重置')
  const input = w.get('.whk input').element as HTMLInputElement
  input.setSelectionRange(0, 10)
  const setData = vi.fn()
  const copy = Object.assign(new Event('copy', { bubbles: true, cancelable: true }), { clipboardData: { setData } })
  input.dispatchEvent(copy)
  await flushPromises()
  expect(setData).toHaveBeenCalledWith('text/plain', 'https://im.local/hooks/robot/new')
  expect([copy.defaultPrevented, w.get('.whk').text()]).toEqual([true, '已复制'])
})

it('没取到时能重试', async () => {
  api.robots.mockRejectedValue(new Error('断网'))
  const w = track(mount(RobotPanel, { props: { convId: 1101, manager: true, me: 9 } }))
  await flushPromises()
  api.robots.mockResolvedValue({ items: [robot(12, '告警机器人')], can_manage: false, max_robots: 10 })
  await press(w as W, '重试')
  expect(w.findAll('.rb')).toHaveLength(1)
})
