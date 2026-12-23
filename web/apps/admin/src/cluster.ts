// 顶栏的主备状态：把 GET /api/v1/admin/cluster 的结果变成一句话（文字照原型 AdminBackup 的页头）。
// 没有把握的时候不写“正常”：取不到、没有上报、超过 3 分钟没更新、没有冗余都如实写。
import type { MonitorCluster } from '@im/protocol'

export interface ClusterBadge {
  kind: 'ok' | 'info' | 'warn' | 'bad' | 'neu'
  text: string
}

const NODE_STATUS: Record<string, string> = { running: '运行中', locked: '等待解锁', syncing: '同步中', offline: '离线' }

export function clusterBadge(c: MonitorCluster | undefined): ClusterBadge {
  if (!c) return { kind: 'neu', text: '主备状态没有取到' }
  if (!c.reported) return { kind: 'neu', text: '还没有收到主备状态' }
  if (c.stale) return { kind: 'warn', text: '主备状态超过 3 分钟没有更新' }
  const primary = c.nodes.find((n) => n.role === 'primary')
  if (!primary) return { kind: 'bad', text: '没有主机在运行' }
  const host = `主机 ${primary.name} ${NODE_STATUS[primary.status] ?? '状态未知'}`
  if (primary.status !== 'running') return { kind: 'bad', text: host }
  if (c.redundant) return { kind: 'ok', text: `${host} · 备机同步正常` }
  const standby = c.nodes.find((n) => n !== primary)
  switch (standby?.status) {
    case 'locked':
      return { kind: 'warn', text: `${host} · 备机待解锁` }
    case 'syncing':
      return { kind: 'info', text: `${host} · 备机同步中` }
    case 'running':
      return { kind: 'warn', text: `${host} · 备机暂时不能接管` }
    default:
      return { kind: 'warn', text: `${host} · 备机离线` }
  }
}
