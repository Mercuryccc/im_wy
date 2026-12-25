/** 用量页的日期范围和数字怎么写。 */
import type { AIUsageRow } from '@im/protocol'
import { describe, expect, it } from 'vitest'
import { beijingDay, daysBefore, deptBars, featureBars, limitOf, monthName, monthOf, rangeOf, wan } from '../ai/usage'

const row = (over: Partial<AIUsageRow>): AIUsageRow => ({ requests: 0, tokens_in: 0, tokens_out: 0, tokens: 0, users: 1, public_requests: 0, quota_hits: 0, ...over })
const DEPTS = [1, 2, 3, 4, 5, 6, 7].map((id) => row({ dept: { id, name: `部门 ${id}` }, tokens: 80_000 - id * 10_000 }))

describe('日期和数字', () => {
  it('按北京时间算今天；月份跨年；整个月到月底，没过完的到今天', () => {
    expect([beijingDay(Date.parse('2025-12-31T15:59:59Z')), beijingDay(Date.parse('2025-12-31T16:00:00Z'))]).toEqual(['2025-12-31', '2026-01-01'])
    expect([monthOf('2026-01-31', 0), monthOf('2026-01-31', 1), monthOf('2026-03-31', 1), monthOf('2026-01-01', 11)]).toEqual(['2026-01', '2025-12', '2026-02', '2025-02'])
    expect([rangeOf('2024-02', '2025-01-01').to, rangeOf('2025-12', '2025-12-31').to, rangeOf('2025-12', '2025-12-01')]).toEqual(['2024-02-29', '2025-12-31', { from: '2025-12-01', to: '2025-12-01' }])
    expect([monthName('2025-12', '2025-12-15'), monthName('2025-11', '2025-12-15'), monthName('2024-12', '2025-12-15')]).toEqual(['本月', '11 月', '2024 年 12 月'])
    expect(daysBefore('2026-01-03', 6)).toBe('2025-12-28')
  })

  it('token 以万为单位；上限不是整千的写全；6 个部门都列出来，占比很小的写明', () => {
    expect([0, 400, 1000, 24_000, 994_000, 1_000_000, 1_234_560_000].map(wan)).toEqual(['0', '不到 0.1', '0.1', '2.4', '99.4', '100', '123,456'])
    expect([200_000, 5000, 15_000, 123_456].map(limitOf)).toEqual(['20 万', '5,000', '1.5 万', '123,456'])
    expect([6, 7].map((n) => deptBars(DEPTS.slice(0, n)).map((b) => b.name).at(-1))).toEqual(['部门 6', '其他 2 个部门'])
    expect(deptBars(DEPTS).at(-1)!.n).toBe(30_000)
    expect(featureBars([row({ feature: 'chat', requests: 999 }), row({ feature: 'kb', requests: 1 })]).map((b) => b.value)).toEqual(['100%', '不到 1%', '0%', '0%'])
  })
})
