/** 在线人数图的刻度和文字。 */
import type { MonitorOnlinePoint } from '@im/protocol'

export interface Bar {
  at: string
  n: number
  /** 昨天、今天；两天以外的写日期。 */
  day: string
  /** 几点，0–23。 */
  hour: number
  /** 占图高的百分比。 */
  height: number
}

/** 纵轴的刻度：0 到最高一格，分四格，每格是 1、2、5 乘 10 的几次方。 */
export function ticks(max: number): number[] {
  let step = 1
  for (let i = 0; step * 4 < max; i++) step = [2, 5, 10][i % 3]! * 10 ** Math.floor(i / 3)
  return [0, 1, 2, 3, 4].map((k) => k * step)
}

export function bars(points: MonitorOnlinePoint[], now = new Date()): Bar[] {
  const top = ticks(Math.max(0, ...points.map((p) => p.peak_users))).at(-1)!
  const midnight = (d: Date): number => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  return points.map((p) => {
    const d = new Date(p.at)
    const days = Math.round((midnight(now) - midnight(d)) / 86_400_000)
    return { at: p.at, n: p.peak_users, day: ['今天', '昨天'][days] ?? `${d.getMonth() + 1} 月 ${d.getDate()} 日`, hour: d.getHours(), height: (p.peak_users / top) * 100 }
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
