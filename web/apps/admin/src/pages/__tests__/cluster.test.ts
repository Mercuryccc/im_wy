import { describe, expect, it } from 'vitest'
import type { MonitorCluster, MonitorClusterNode } from '@im/protocol'
import { clusterBadge } from '../../cluster'

const node = (name: string, role: string, status: string) => ({ name, role, status }) as MonitorClusterNode
const cluster = (standby: string, over: Partial<MonitorCluster> = {}): MonitorCluster => ({
  reported: true,
  nodes: [node('server-b', 'standby', standby), node('server-a', 'primary', 'running')],
  redundant: false,
  issues: [],
  switchover_ready: false,
  stale: false,
  commands: [],
  ...over,
})

describe('顶栏的主备状态', () => {
  it('有冗余才写备机同步正常', () => {
    expect(clusterBadge(cluster('running', { redundant: true }))).toEqual({ kind: 'ok', text: '主机 server-a 运行中 · 备机同步正常' })
    expect(clusterBadge(cluster('running')).text).toBe('主机 server-a 运行中 · 备机暂时不能接管')
    expect(clusterBadge(cluster('locked')).text).toBe('主机 server-a 运行中 · 备机待解锁')
    expect(clusterBadge(cluster('syncing')).kind).toBe('info')
    expect(clusterBadge(cluster('offline')).text).toBe('主机 server-a 运行中 · 备机离线')
  })

  it('取不到、没上报、太久没更新、没有主机：都不写正常', () => {
    const cases = [undefined, cluster('running', { reported: false, nodes: [] }), cluster('running', { stale: true, redundant: true }), cluster('running', { nodes: [], redundant: true })]
    for (const c of cases) {
      expect(clusterBadge(c).kind).not.toBe('ok')
      expect(clusterBadge(c).text).not.toContain('正常')
    }
  })
})
