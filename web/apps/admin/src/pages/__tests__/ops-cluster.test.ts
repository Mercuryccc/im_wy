import type { MonitorCluster } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BackupPage from '../ops/BackupPage.vue'
import ClusterCard from '../ops/ClusterCard.vue'
import { byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { ago, cluster, locked, now } from './monitor-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const nodes = (): string[] => [...document.querySelectorAll('.node')].map((e) => e.textContent!.trim())
const cls = (selector: string): string => document.querySelector(selector)!.className
/** 卡片标题。 */
const cards = (): string[] => [...document.querySelectorAll('h2')].map((e) => e.textContent!)

describe('集群与备份 · 集群', () => {
  let c: MonitorCluster
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
    c = cluster()
    on('GET /admin/cluster', () => c)
  })
  afterEach(() => void vi.useRealTimers())

  it('两台服务器、数据同步、仲裁机和能不能切换', async () => {
    await open(BackupPage)
    expect(nodes()).toEqual(['server-a主机192.0.2.11运行中7 个服务容器正常 · IPMI 就绪 · 运行 46 天 · 版本 1.0.3', 'server-b备机192.0.2.12同步正常IPMI 就绪 · 今天 06:42 启动 · 版本 1.0.3'])
    for (const part of ['虚拟 IP 192.0.2.10 · 当前在 server-a', 'DRBD 实时同步', '仲裁机192.0.2.13在线', '可以切换']) expect(pageText()).toContain(part)
    expect(pageText()).not.toContain('没有冗余')
    expect(cls('.link')).toBe('link ok')
  })

  it('备机离线：写明没有冗余和原因，不能切换', async () => {
    c.nodes[1]!.status = 'offline'
    Object.assign(c, { redundant: false, switchover_ready: false, issues: ['备机 server-b 离线'] })
    c.drbd!.connection = 'Connecting'
    c.nodes[0]!.containers_up = 6
    c.nodes[1]!.fencing_ready = false
    await open(BackupPage)
    expect(document.querySelector('[role=alert]')!.textContent!.trim()).toBe('现在没有冗余：备机 server-b 离线。这时主机再出故障，服务会中断。')
    expect([cls('.node:last-child'), cls('.link')]).toEqual(['node bad', 'link warn'])
    expect(nodes()[0]).toContain('7 个服务容器里只有 6 个正常')
    expect(nodes()[1]).toContain('离线IPMI 不可用')
    expect(pageText()).toContain('备机没有就绪，不能切换')
  })

  it('等待解锁：说明去服务器上解锁，网页上没有口令输入框；同步中显示进度', async () => {
    c = locked()
    await open(BackupPage)
    expect(cards()).toContain('server-b 等待解锁')
    expect(pageText()).toContain('今天 06:42 重启过。数据盘是加密的，要在 server-b 上输入解锁口令，它才会重新加入集群。在这之前 server-a 照常服务，但没有备机。')
    expect(document.querySelectorAll('input')).toHaveLength(0)
    c = cluster({ redundant: false, issues: ['数据还在同步'] })
    c.nodes[1]!.status = 'syncing'
    c.drbd!.sync_percent = 32.7
    document.dispatchEvent(new Event('visibilitychange'))
    await shows('正在同步重启期间的差异数据，已完成 32%，完成后自动恢复为热备。')
    expect(cards()).toContain('server-b 正在同步')
  })

  it('上报过期：都不带颜色，说明是什么时候的，不再说谁在等待解锁', async () => {
    c = { ...locked(), stale: true, collected_at: ago(1) }
    await open(BackupPage)
    expect(pageText()).toContain('超过 3 分钟没有收到集群状态，下面是今天 09:42 的。')
    expect(pageText()).not.toContain('现在没有冗余')
    expect(cards()).not.toContain('server-b 等待解锁')
    expect([...document.querySelectorAll('.node, .link, .status-tag')].map((e) => e.className.split(' ')[1])).toEqual(['neutral', 'is-neutral', 'neutral', 'neutral', 'is-neutral', 'is-neutral', 'is-neutral'])
    expect(pageText()).toContain('不知道现在能不能切换')
  })

  it('切换以后主机在右边，箭头反过来；从没有上报过时写明', async () => {
    const [a, b] = c.nodes
    await open(ClusterCard, { cluster: { ...c, nodes: [{ ...a!, role: 'standby' }, { ...b!, role: 'primary' }] } })
    expect(cls('.link')).toBe('link ok back')
    expect(pageText()).toContain('当前在 server-b')
    await open(ClusterCard, { cluster: { ...c, reported: false, vip: undefined, nodes: [] } })
    expect(pageText()).toContain('还没有收到集群状态')
  })

  it('没有任何运维操作按钮：命令只能复制', async () => {
    const copied: string[] = []
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: async (s: string) => void copied.push(s) } })
    await open(BackupPage)
    expect([...document.querySelectorAll('.admin-card button')].filter(visible).map((e) => e.getAttribute('aria-label'))).toEqual(['复制 imctl status', '复制 imctl unlock'])
    await click('button', '复制 imctl unlock')
    expect(copied).toEqual(['imctl unlock'])
    vi.unstubAllGlobals()
    vi.stubGlobal('navigator', { ...navigator, clipboard: undefined })
    byText('button', '复制 imctl status').click()
    await settle()
    await shows('剪贴板用不了，请选中命令手动复制')
    vi.unstubAllGlobals()
    expect(sent('GET /admin/cluster').length).toBeGreaterThan(0)
  })
})
