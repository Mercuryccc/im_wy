import type { MonitorEvent } from '@im/protocol'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import AlertCard from '../overview/AlertCard.vue'
import ClusterCard from '../overview/ClusterCard.vue'
import EventsCard from '../overview/EventsCard.vue'
import { click, open, pageText, reset } from './fake'
import { on, sent } from './fake-client'
import { ago, cluster, locked, now } from './monitor-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const rows = (): string[] => [...document.querySelectorAll('li')].map((e) => e.textContent!.trim())
const kinds = (): string[] => [...document.querySelectorAll('.status-tag')].map((e) => e.className.replace('status-tag is-', ''))

describe('概览页的卡片', () => {
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
  })
  afterEach(() => void vi.useRealTimers())

  it('集群：两台服务器、仲裁机和虚拟 IP 的状态', async () => {
    await open(ClusterCard, { cluster: cluster() })
    expect(pageText()).toContain('双机热备 · 仲裁在线')
    expect(rows()).toEqual(['server-a主机192.0.2.11 · 运行 46 天运行中', 'server-b备机192.0.2.12 · DRBD 实时同步同步正常', '仲裁机192.0.2.13 · qdevice在线', '虚拟 IP192.0.2.10 → server-a已绑定'])
    expect(kinds()).toEqual(['ok', 'ok', 'ok', 'ok'])
  })

  it('集群：失去冗余、上报过期、从没有上报过', async () => {
    const c = locked()
    c.quorum!.reachable = false
    await open(ClusterCard, { cluster: c })
    expect(pageText()).toContain('没有冗余')
    expect(rows().slice(1, 3)).toEqual(['server-b备机192.0.2.12 · 数据同步没有连上等待解锁', '仲裁机192.0.2.13 · qdevice连不上'])
    expect(kinds()).toEqual(['ok', 'warn', 'bad', 'ok'])
    await open(ClusterCard, { cluster: { ...c, stale: true } })
    expect(pageText()).toContain('超过 3 分钟没有更新')
    expect(kinds()).toEqual(['neutral', 'neutral', 'neutral', 'neutral'])
    const syncing = cluster({ redundant: false })
    syncing.drbd!.sync_percent = 32.7
    await open(ClusterCard, { cluster: syncing })
    expect(rows()[1]).toBe('server-b备机192.0.2.12 · 数据同步中 32%运行中')
    await open(ClusterCard, { cluster: cluster({ reported: false, nodes: [], drbd: undefined, quorum: undefined }) })
    expect(pageText()).toContain('还没有收到集群状态')
  })

  it('正在告警：写明多严重、什么事、什么时候开始', async () => {
    const alert = { id: 1, kind: 'backup_failed', tone: 'bad', title: '每日自动备份失败', detail: '备份目标空间不足', status: 'firing', fired_at: ago(8), last_seen_at: ago(0) }
    await open(AlertCard, { alerts: [alert, { ...alert, id: 2, tone: 'warn', title: 'CPU 高' }] })
    expect(document.querySelector('[role=alert]')!.textContent).toContain('2 项')
    expect(rows()).toEqual(['异常每日自动备份失败备份目标空间不足今天 02:42 开始', '注意CPU 高备份目标空间不足今天 02:42 开始'])
  })

  it('最近事件；告警规则打开时才取', async () => {
    const events: MonitorEvent[] = [{ at: ago(1), source: 'backup', tone: 'ok', title: '每日自动备份完成', detail: '新增 3.4 GB，已校验' }, { at: ago(20), source: 'ops', tone: 'info', title: 'server-b 已解锁' }]
    on('GET /admin/monitor/events', () => ({ items: events }))
    on('GET /admin/alert-rules', () => ({ items: [{ kind: 'disk_usage', label: '磁盘空间', condition: '任一挂载点使用超过 80%', tone: 'warn', bad_condition: '超过 90%' }], recipients: [{ id: 9, display_name: '王强' }] }))
    await open(EventsCard)
    expect(pageText()).toContain('近 7 天 · 2 条')
    expect(rows()).toEqual(['正常每日自动备份完成新增 3.4 GB，已校验今天 09:42', '提示server-b 已解锁昨天 14:42'])
    expect(sent('GET /admin/alert-rules')).toHaveLength(0)
    await click('button', '告警规则')
    expect(pageText()).toContain('各发一条消息给系统管理员：王强。')
    expect(pageText()).toContain('任一挂载点使用超过 80%；超过 90%时改为“异常”')
  })

  it('最近事件没有取到、没有事件时都写明', async () => {
    await open(EventsCard)
    expect(pageText()).toContain('最近事件没有取到')
    on('GET /admin/monitor/events', () => ({ items: [] }))
    await open(EventsCard)
    expect(pageText()).toContain('近 7 天没有事件')
  })
})
