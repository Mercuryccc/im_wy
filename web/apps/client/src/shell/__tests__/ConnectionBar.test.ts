import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ reconnect: vi.fn(), desktop: false }))
vi.mock('../../client', () => ({ im: { reconnect: h.reconnect } }))
vi.mock('../../desktop/bridge', () => ({ isDesktop: () => h.desktop }))
vi.mock('../../im/session', async () => ({ connection: (await import('vue')).ref('online') }))
vi.mock('../../im/upgrade', async () => ({ upgradeInfo: (await import('vue')).shallowRef() }))

const { connection } = await import('../../im/session')
const { upgradeInfo } = await import('../../im/upgrade')
const { default: ConnectionBar } = await import('../ConnectionBar.vue')

beforeEach(() => {
  h.desktop = false
  h.reconnect.mockClear()
  upgradeInfo.value = undefined
})

describe('连接提示条', () => {
  it('已连接和普通断线不显示：断线会自动重连', () => {
    for (const s of ['online', 'connecting', 'reconnecting', 'degraded'] as const) {
      connection.value = s
      expect(mount(ConnectionBar).find('[role=alert]').exists()).toBe(false)
    }
  })

  it('在别处打开：说明原因，点按钮才重新连接', async () => {
    connection.value = 'replaced'
    const w = mount(ConnectionBar)
    expect(w.text()).toContain('已在其他窗口或标签页打开，本页已断开')
    expect(h.reconnect).not.toHaveBeenCalled()
    await w.get('button').trigger('click')
    expect(h.reconnect).toHaveBeenCalledTimes(1)
  })

  it('版本过低：浏览器端提示刷新，桌面端给出安装包地址', () => {
    connection.value = 'upgrade-required'
    expect(mount(ConnectionBar).text()).toContain('请刷新页面或清除浏览器缓存')
    h.desktop = true
    upgradeInfo.value = { latest_version: '1.0.4', download_url: 'https://im.example/api/v1/client/files/a.msi' }
    const w = mount(ConnectionBar)
    expect(w.text()).toContain('最新版本 1.0.4')
    expect(w.get('a').attributes('href')).toBe('https://im.example/api/v1/client/files/a.msi')
  })
})
