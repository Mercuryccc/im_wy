import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const robots = vi.fn()
vi.mock('../../client', () => ({ im: { convs: { robots } } }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
const { default: GroupRobots } = await import('../GroupRobots.vue')

const robot = (id: number, name: string, more = {}) => ({ id, conv_id: 1024, name, desc: '巡检脚本', format: 'wecom', status: 'active', created_by: { id: 9, display_name: '王强' }, ...more })
const open = async (props = {}) => {
  const w = track(mount(GroupRobots, { props: { convId: 1024, online: true, ...props } }))
  await flushPromises()
  return w
}

beforeEach(() => void robots.mockReset())

it('列出机器人：说明、格式、谁添加的；停用的标出来；能管理时有入口', async () => {
  robots.mockResolvedValue({ items: [robot(12, '告警机器人'), robot(13, '构建通知', { desc: '', format: 'native', status: 'disabled' })], can_manage: true, max_robots: 10 })
  const w = await open()
  expect(w.findAll('.bot small').map((s) => s.text())).toEqual(['巡检脚本 · 企业微信格式 · 王强添加', '本系统格式 · 王强添加'])
  expect(w.findAll('.bot').map((b) => b.find('.tg').exists())).toEqual([false, true])
  await w.get('button').trigger('click')
  expect(w.emitted('manage')).toHaveLength(1)
})

it('没有机器人、被关闭、取不到时写明；换群后不留上一个群的', async () => {
  robots.mockResolvedValue({ items: [], can_manage: false, max_robots: 10 })
  const w = await open()
  expect(w.text()).toContain('还没有机器人')
  expect(w.find('button').exists()).toBe(false)
  robots.mockResolvedValue({ items: [robot(12, '告警机器人')], can_manage: true, blocked_reason: 'feature_disabled', max_robots: 10 })
  await w.setProps({ convId: 2048 })
  await flushPromises()
  expect(w.text()).toContain('系统管理员已关闭群机器人')
  expect(w.find('button').exists()).toBe(false)
  // 断线后重新连上没取到：已经显示的留着
  robots.mockRejectedValue(new Error('断网'))
  await w.setProps({ online: false })
  await w.setProps({ online: true })
  await flushPromises()
  expect(w.findAll('.bot')).toHaveLength(1)
  await w.setProps({ convId: 1101 })
  await flushPromises()
  expect(w.findAll('.bot')).toHaveLength(0)
  expect(w.text()).toContain('群机器人没有取到')
})
