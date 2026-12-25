/** 在线人数图的文字。 */
import type { MonitorOnlinePoint } from '@im/protocol'

export interface Bar {
  at: string
  n: number
  /** 昨天、今天；两天以外的写日期。 */
  day: string
  /** 几点，0–23。 */
  hour: number
}

export function bars(points: MonitorOnlinePoint[], now = new Date()): Bar[] {
  const midnight = (d: Date): number => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  return points.map((p) => {
    const d = new Date(p.at)
    const days = Math.round((midnight(now) - midnight(d)) / 86_400_000)
    return { at: p.at, n: p.peak_users, day: ['今天', '昨天'][days] ?? `${d.getMonth() + 1} 月 ${d.getDate()} 日`, hour: d.getHours() }
  })
}

/** 人数最多的那一小时，一样多的取最近的；都是 0 时没有。 */
export function peakIndex(list: Bar[]): number {
  let at = -1
  list.forEach((b, i) => {
    if (b.n > 0 && b.n >= (list[at]?.n ?? 0)) at = i
  })
  return at
}
