import { mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import SettingsNav from '../SettingsNav.vue'

it('左下角：连着时写明是哪台服务器，没连上不写', async () => {
  const w = mount(SettingsNav, { props: { section: 'about', version: '1.0.4', connectionLabel: '已连接', server: 'im.local' } })
  expect(w.get('.clf .num').text()).toBe('版本 1.0.4 · 已连接 im.local')
  await w.setProps({ connectionLabel: '正在重新连接…', server: '' })
  expect(w.get('.clf .num').text()).toBe('版本 1.0.4 · 正在重新连接…')
  w.unmount()
})
