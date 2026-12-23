import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { track } from '../../test/support'

vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
const { default: AppInfoPanel } = await import('../AppInfoPanel.vue')

const app = { id: 7, name: '巡检脚本', desc: '机房巡检结果和告警通知', builtin: false, can_do: ['给你发通知和卡片消息'], cannot_do: ['看不到你和别人的聊天', '收不到你的回复'], status: 'active' }

it('应用信息：说明、能做什么、不能做什么、免打扰开关', async () => {
  const w = track(mount(AppInfoPanel, { props: { name: app.name, app, muted: false } }))
  expect(w.get('small').text()).toBe('机房巡检结果和告警通知')
  expect(w.findAll('.cap').map((c) => [c.get('.lb').text(), c.findAll('p').map((p) => p.text())])).toEqual([['能做什么', app.can_do], ['不能做什么', app.cannot_do]])
  await w.get('[role="switch"]').trigger('click')
  expect(w.emitted('update:muted')).toEqual([[true]])
  await w.setProps({ app: { ...app, builtin: true, can_do: [], cannot_do: [], status: 'disabled' } })
  expect(w.get('small').text()).toBe('本系统自带 · 机房巡检结果和告警通知')
  expect(w.get('.apid .tg').text()).toBe('已停用')
  expect(w.find('.cap').exists()).toBe(false)
})

it('还没查到时只有名称；图标加载不出来时显示首字', async () => {
  const w = track(mount(AppInfoPanel, { props: { name: '巡检脚本', icon: '/icon.png', muted: true } }))
  expect(w.get('small').text()).toBe('应用通知')
  await w.get('.apid img').trigger('error')
  expect(w.find('.apid img').exists()).toBe(false)
  expect(w.get('.im-face').text()).toBe('巡')
})
