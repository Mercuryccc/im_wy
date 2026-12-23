import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { ImClient } from '@im/core'
import LoginPage from '../LoginPage.vue'

describe('回到登录页的提示', () => {
  it('退出时连不上服务器：显示提示；补上后撤掉', async () => {
    const w = mount(LoginPage, { props: { client: { state: 'anonymous' } as ImClient, notice: '已在本机退出登录' } })
    expect(w.get('.im-alert').text()).toBe('已在本机退出登录')
    await w.setProps({ notice: undefined })
    expect(w.find('.im-alert').exists()).toBe(false)
  })
})
