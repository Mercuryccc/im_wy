/** 概览页最上面的六个数字。没有采集到的写“—”，不当成 0。 */
import type { MonitorDisk, MonitorOverview } from '@im/protocol'
import { clockOf } from '../../format'

export interface Kpi {
  icon: 'user' | 'pulse' | 'chat' | 'disk' | 'cpu' | 'ram' | 'bars' | 'users' | 'globe'
  label: string
  value: string
  unit: string
  note: string
  /** 接在说明后面，去修改的地方。 */
  link?: { text: string; to: string }
  /** 用了百分之几，没有就不画进度条。 */
  percent?: number
  kind?: 'warn' | 'bad'
}

const SOURCES: [string, string][] = [['import', '导入'], ['manual', '新建'], ['register', '自助注册'], ['builtin', '内置']]
export const num = (n: number): string => n.toLocaleString('en-US')

/** “2.1 / 8 TB”：两个数用同一个单位，按总量取。 */
export function usage(used: number, total: number): { value: string; unit: string } {
  const i = Math.min(4, Math.max(0, Math.floor(Math.log2(Math.max(total, 1)) / 10)))
  const by = (n: number): string => String(Number((n / 1024 ** i).toFixed(1)))
  return { value: by(used), unit: `/ ${by(total)} ${['B', 'KB', 'MB', 'GB', 'TB'][i]}` }
}

/** 数据盘是挂在 /data 的，没有时取第一个。 */
export const dataDisk = (list: MonitorDisk[]): MonitorDisk | undefined => list.find((d) => d.mount === '/data') ?? list[0]

/** 颜色和告警规则的界限一致。 */
export const diskKind = (percent: number): Kpi['kind'] => (percent > 90 ? 'bad' : percent > 80 ? 'warn' : undefined)

export function kpis(v: MonitorOverview): Kpi[] {
  const { accounts, online, messages, host } = v
  const count = Object.fromEntries(accounts.by_source.map((s) => [s.key, s.count]))
  const disk = dataDisk(host.disks)
  const mem = host.mem_total_bytes ? Math.round((host.mem_used_bytes / host.mem_total_bytes) * 100) : undefined
  const none = { value: '—', unit: '', note: '没有采集到' }
  return [
    { icon: 'user', label: '账号', value: num(accounts.total), unit: `个 · 待激活 ${num(accounts.not_activated)}`, note: SOURCES.filter(([k]) => count[k]).map(([k, name]) => `${name} ${num(count[k]!)}`).join(' · ') || '还没有账号' },
    { icon: 'pulse', label: '当前在线', value: num(online.users), unit: '人', note: `在线终端 ${num(online.devices)} 个 · 今天最多 ${num(online.peak_users_today)} 人` },
    { icon: 'chat', label: '今日消息', value: num(messages.today), unit: '条', note: `截至 ${clockOf(new Date(v.generated_at))} · 每分钟 ${Number(messages.per_minute.toFixed(1))} 条` },
    { icon: 'disk', label: '数据盘', ...(disk ? { ...usage(disk.used_bytes, disk.total_bytes), note: `已用 ${Math.round(disk.used_percent)}%`, percent: disk.used_percent, kind: diskKind(disk.used_percent) } : none) },
    { icon: 'cpu', label: 'CPU', ...(host.cpu_cores ? { value: String(Math.round(host.cpu_percent)), unit: '%', note: [`${host.cpu_cores} 核`, host.name].filter(Boolean).join(' · '), percent: host.cpu_percent, kind: host.cpu_percent > 85 ? ('warn' as const) : undefined } : none) },
    { icon: 'ram', label: '内存', ...(mem === undefined ? none : { ...usage(host.mem_used_bytes, host.mem_total_bytes), note: `已用 ${mem}%`, percent: mem }) },
  ]
}
