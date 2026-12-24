/** 概览页、集群与备份页测试用的示例数据。时间按 2025-12-15 10:42 算。 */
import type { MonitorCluster, MonitorOverview } from '@im/protocol'

export const now = new Date(2025, 11, 15, 10, 42)
/** 比 now 早 h 小时的时间。 */
export const ago = (h: number): string => new Date(now.getTime() - h * 3_600_000).toISOString()

export const cluster = (over: Partial<MonitorCluster> = {}): MonitorCluster => ({
  reported: true,
  vip: '192.0.2.10',
  nodes: [
    { name: 'server-a', addr: '192.0.2.11', role: 'primary', status: 'running', containers_up: 7, containers_total: 7, fencing_ready: true, booted_at: ago(46 * 24 + 1), version: '1.0.3' },
    { name: 'server-b', addr: '192.0.2.12', role: 'standby', status: 'running', containers_up: 0, containers_total: 7, fencing_ready: true, booted_at: ago(4), version: '1.0.3' },
  ],
  drbd: { connection: 'Connected', local_disk: 'UpToDate', peer_disk: 'UpToDate', out_of_sync_bytes: 0 },
  quorum: { name: 'qdevice', addr: '192.0.2.13', reachable: true },
  redundant: true,
  issues: [],
  switchover_ready: true,
  collected_at: now.toISOString(),
  stale: false,
  commands: [{ label: '查看集群状态', command: 'imctl status' }, { label: '解锁重启后的服务器', command: 'imctl unlock' }],
  ...over,
})

/** 备机重启后等待解锁。 */
export const locked = (): MonitorCluster => {
  const c = cluster({ redundant: false, switchover_ready: false, issues: ['备机 server-b 等待解锁', '两台服务器的数据同步没有连上（DRBD Connecting）'] })
  c.nodes[1]!.status = 'locked'
  c.drbd!.connection = 'Connecting'
  return c
}

export const overview = (over: Partial<MonitorOverview> = {}): MonitorOverview => ({
  generated_at: now.toISOString(),
  version: '1.0.3',
  accounts: { total: 1186, by_source: [{ key: 'manual', count: 9 }, { key: 'import', count: 1172 }, { key: 'register', count: 5 }], not_activated: 0, disabled: 0 },
  online: { users: 142, devices: 156, by_platform: [], peak_users_today: 151 },
  messages: { today: 3846, per_minute: 12.34 },
  host: { name: 'server-a', cpu_percent: 23.4, cpu_cores: 8, mem_used_bytes: 18.4 * 1024 ** 3, mem_total_bytes: 32 * 1024 ** 3, disks: [{ mount: '/', used_bytes: 85 * 1024 ** 3, total_bytes: 100 * 1024 ** 3, used_percent: 85 }, { mount: '/data', used_bytes: 2.1 * 1024 ** 4, total_bytes: 8 * 1024 ** 4, used_percent: 26.2 }] },
  mysql: { status: 'ok', used_bytes: 6 * 1024 ** 3 },
  redis: { status: 'down', used_bytes: 0 },
  search: { health: 'yellow', index_bytes: 1024 ** 3, doc_count: 2817, lag_seconds: 75 },
  outbox: { pending: 3, oldest_seconds: 4 },
  queues: [
    { name: 'im.search.index', label: '搜索索引', ready: 1200, unacked: 1, retrying: 2, consumers: 2, oldest_seconds: 3720, dead: 2 },
    { name: 'im.file.preview', label: '文件预览转换', ready: 0, unacked: 0, retrying: 0, consumers: 1, oldest_seconds: 0, dead: 0 },
  ],
  certs: [{ name: 'https', label: '服务器 HTTPS 证书', subject: '', not_after: ago(-24 * 20), days_left: 20 }, { name: 'root_ca', label: '内网根证书', subject: '', not_after: ago(24), days_left: -1 }],
  cluster: cluster(),
  alerts: [],
  todos: { pending_registrations: 0, locked_users: 0, outdated_devices: 0, dead_tasks: 0 },
  ...over,
})
