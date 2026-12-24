/** 备份记录的说法，概览页和集群与备份页共用。 */
import type { MonitorBackup } from '@im/protocol'
import type { State } from './nodes'

export const BACKUP_KINDS: Record<string, string> = { scheduled: '自动', manual: '手动', pre_upgrade: '升级前', pre_restore: '恢复前' }

export function backupState(b: MonitorBackup): State {
  if (b.status === 'running') return { kind: 'info', text: '进行中' }
  if (b.status === 'failed') return { kind: 'bad', text: '失败' }
  return b.verified ? { kind: 'ok', text: '成功 · 已校验' } : { kind: 'warn', text: '成功 · 没有校验' }
}
