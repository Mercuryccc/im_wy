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
vi.mock('../../im/clipboard', () => ({ copyText }))
const { default: RobotPanel } = await import('../RobotPanel.vue')

const robot = (id: number, name: string, more: Partial<Robot> = {}) =>
  ({ id, conv_id: 1101, name, desc: '巡检脚本', format: 'wecom', sign_enabled: false, status: 'active', disabled_by_admin: false, created_by: { id: 9, display_name: '王强' }, created_at: '', ...more }) as Robot

async function open(res: object) {
  api.robots.mockResolvedValue({ items: [], can_manage: true, max_robots: 10, ...res })
  const w = track(mount(RobotPanel, { props: { convId: 1101, manager: true }, attachTo: document.body }))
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
  api.updateRobot.mockRejectedValueOnce(new ApiError(503, 'internal', '请求失败（503）'))
  api.robots.mockResolvedValue({ items: [robot(12, '乙起的名', { ip_allowlist: ['10.10.2.15'] })], can_manage: true, max_robots: 10 })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(w.get('.note').text()).toContain('名称改成了“乙起的名”')
  expect((w.get('textarea').element as HTMLTextAreaElement).value).toBe('10.10.2.15')
  api.updateRobot.mockResolvedValue({ robot: robot(12, '甲起的名') })
  await w.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateRobot).toHaveBeenLastCalledWith(1101, 12, { name: '甲起的名' })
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
  const w = track(mount(RobotPanel, { props: { convId: 1101, manager: true } }))
  await flushPromises()
  api.robots.mockResolvedValue({ items: [robot(12, '告警机器人')], can_manage: false, max_robots: 10 })
  await press(w as W, '重试')
  expect(w.findAll('.rb')).toHaveLength(1)
})
