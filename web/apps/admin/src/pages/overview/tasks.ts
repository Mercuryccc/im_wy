/** 后台任务队列的一行。 */
import type { MonitorOverview } from '@im/protocol'

export interface QueueRow {
  id: string
  label: string
  /** 没有统计到时是空的。 */
  ready?: number
  /** 还没投递的任务没有“正在做”和“等待重试”。 */
  unacked?: number
  retrying?: number
  oldest: number
  dead: number
}

export function duration(seconds: number): string {
  if (seconds < 60) return `${seconds} 秒`
  const m = Math.floor(seconds / 60)
  return m < 60 ? `${m} 分钟` : `${Math.floor(m / 60)} 小时 ${m % 60} 分钟`
}

/** 连不上 RabbitMQ 或者统计超时：接口照样列出各队列，数都是 0。im-worker 停了、RabbitMQ 正常时，积压的数是真的。 */
export const uncounted = (v: MonitorOverview): boolean => v.queues.every((q) => q.consumers + q.ready + q.unacked + q.retrying === 0)

export const queueRows = (v: MonitorOverview): QueueRow[] => [
  { id: 'outbox', label: '等待投递', ready: v.outbox.pending, oldest: v.outbox.oldest_seconds, dead: 0 },
  ...v.queues.map((q) => ({ id: q.name, label: q.label, ...(uncounted(v) ? {} : { ready: q.ready, unacked: q.unacked, retrying: q.retrying }), oldest: q.oldest_seconds, dead: q.dead })),
]
