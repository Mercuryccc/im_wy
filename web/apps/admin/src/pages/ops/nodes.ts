/** 集群状态的说法，概览页的“服务器集群”和集群与备份页共用。是不是有冗余由服务端判断，这里只换成文字。 */
import type { MonitorCluster, MonitorClusterNode } from '@im/protocol'
import { shortTime } from '../../format'

export interface State {
  kind: 'ok' | 'info' | 'warn' | 'bad' | 'neutral'
  text: string
}

export const ROLES: Record<string, string> = { primary: '主机', standby: '备机' }

/** 两台服务器的数据同步。 */
export function syncState(c: MonitorCluster): State {
  const d = c.drbd
  if (!d) return { kind: 'neutral', text: '不知道数据有没有同步' }
  if (d.connection !== 'Connected') return { kind: 'warn', text: '数据同步没有连上' }
  if (d.sync_percent != null) return { kind: 'info', text: `数据同步中 ${Math.floor(d.sync_percent)}%` }
  if (d.local_disk !== 'UpToDate' || d.peer_disk !== 'UpToDate') return { kind: 'warn', text: '两边的数据还不一致' }
  return { kind: 'ok', text: 'DRBD 实时同步' }
}

/** 一台服务器的状态；上报过期了的不带颜色，那是以前的情况。 */
export function nodeState(c: MonitorCluster, n: MonitorClusterNode): State {
  const s = stateOf(c, n)
  return c.stale ? { ...s, kind: 'neutral' } : s
}

function stateOf(c: MonitorCluster, n: MonitorClusterNode): State {
  switch (n.status) {
    case 'running':
      if (n.role === 'primary') return { kind: 'ok', text: '运行中' }
      return syncState(c).kind === 'ok' ? { kind: 'ok', text: '同步正常' } : { ...syncState(c), text: '运行中' }
    case 'locked':
      return { kind: 'warn', text: '等待解锁' }
    case 'syncing':
      return { kind: 'info', text: '同步中' }
    case 'offline':
      return { kind: 'bad', text: '离线' }
    default:
      return { kind: 'neutral', text: '状态未知' }
  }
}

export const quorumState = (c: MonitorCluster): State =>
  !c.quorum ? { kind: 'neutral', text: '状态未知' } : { kind: c.stale ? 'neutral' : c.quorum.reachable ? 'ok' : 'bad', text: c.quorum.reachable ? '在线' : '连不上' }

/** 运行了多久：不到一天的写什么时候启动。 */
export function uptime(n: MonitorClusterNode, now = Date.now()): string {
  if (!n.booted_at) return ''
  const days = Math.floor((now - new Date(n.booted_at).getTime()) / 86_400_000)
  return days >= 1 ? `运行 ${days} 天` : `${shortTime(n.booted_at)} 启动`
}
