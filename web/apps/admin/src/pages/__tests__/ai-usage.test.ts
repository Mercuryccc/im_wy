/** 用量与知识库 · 用量：四个数字、部门、能力、近 7 天和导出。 */
import { ApiError } from '@im/core'
import type { AIUsageOverview, AIUsageRow } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clockOf } from '../../format'
import UsagePage from '../ai/UsagePage.vue'
import { click, menuItem, open, pageText, reset, settle, shows } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

/** 北京时间 12 月 15 日 10:30；页面上的钟点按本机时区写。 */
const now = new Date('2025-12-15T02:30:00Z')
const row = (over: Partial<AIUsageRow>): AIUsageRow => ({ requests: 0, tokens_in: 0, tokens_out: 0, tokens: 0, users: 1, public_requests: 0, quota_hits: 0, ...over })
const dept = (id: number, name: string, tokens: number, over: Partial<AIUsageRow> = {}): AIUsageRow => row({ dept: { id, name }, tokens, requests: id * 10, ...over })
const DEPTS = [dept(3, '信息技术部', 4_120_000, { quota_hits: 2, users: 18 }), dept(4, '综合办公室', 2_360_000), dept(5, '财务部', 1_580_000, { quota_hits: 1 }), dept(6, '人事部', 970_000), dept(7, '保卫处', 410_000), dept(8, '采购部', 14_000), dept(0, '未分配部门', 400)]
const FEATURE_ROWS = [row({ feature: 'chat', requests: 8234, tokens: 9_000_000 }), row({ feature: 'kb', requests: 4833 }), row({ feature: 'writing', requests: 3043 })]
const overview = (over: Partial<AIUsageOverview> = {}): AIUsageOverview => ({
  from: '2025-12-01', to: '2025-12-15', tokens: 10_864_000, requests: 16_110, users_used: 84, users_total: 186, public_enabled: false, public_requests: 0, quota_hits: 3, daily_token_limit: 200_000, today_requests: 860, as_of: now.toISOString(), ...over,
})
const DAYS = [1240, 1380, 1310, 160, 100, 1520, 860].map((requests, i) => ({ date: `2025-12-${String(9 + i).padStart(2, '0')}`, requests, tokens: 0 }))
const text = (selector: string): string[] => [...document.querySelectorAll(selector)].map((e) => e.textContent!.replace(/\s+/g, ' ').trim())
/** 部门、能力两张图取的，不算明细表。 */
const charts = (): unknown[] => queries('').filter((q) => (q as { limit: number }).limit === 200)
const queries = (path: string): unknown[] => calls.filter((c) => c.path === `/admin/ai/usage${path}`).map((c) => c.data)

describe('用量', () => {
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
    on('GET /admin/ai/usage/overview', () => overview())
    on('GET /admin/ai/usage', (q: { group_by: string }) => ({ items: q.group_by === 'dept' ? DEPTS : FEATURE_ROWS }))
    on('GET /admin/ai/usage/daily', () => ({ items: DAYS }))
  })
  afterEach(() => void vi.useRealTimers())

  it('四个数字、各部门、各能力、近 7 天；取的是本月到今天，近 7 天含今天', async () => {
    await open(UsagePage)
    expect(text('.kpi')).toEqual(['本月用量1,086万 token每人每天上限 20 万去修改', `今日请求860次截至 ${clockOf(now)}`, '本月用过的人84人共 186 人 · 占 45%', '公网模型已关闭本月 0 次管控设置'])
    expect([...document.querySelectorAll('.kpi a')].map((a) => a.getAttribute('href'))).toEqual(['/ai/models', '/ai/models'])
    const range = { from: '2025-12-01', to: '2025-12-15' }
    expect([queries('/overview'), charts(), queries('/daily')]).toEqual([[range], [{ ...range, group_by: 'dept', limit: 200 }, { ...range, group_by: 'feature', limit: 200 }], [{ from: '2025-12-09', to: '2025-12-15' }]])
    expect(text('.cards li')).toEqual(['信息技术部412', '综合办公室236', '财务部158', '人事部97', '保卫处41', '其他 2 个部门1.4', '对话助手51%8,234 次', '知识库问答30%4,833 次', '写作辅助19%3,043 次', '会话总结0%0 次'])
    expect(text('.bars em')).toEqual(['1,520', '860'])
    expect([...document.querySelectorAll<HTMLElement>('.track i')].map((e) => Math.round(Number(e.style.getPropertyValue('--share')) * 100))).toEqual([100, 57, 38, 24, 10, 0, 100, 59, 37])
    expect([...document.querySelectorAll<HTMLElement>('.bars i')].map((e) => e.style.height).slice(-2)).toEqual(['76%', '43%'])
    expect(text('.axis-x span')).toEqual(['9 日', '10 日', '11 日', '12 日', '13 日', '14 日', '今天'])
    for (const part of ['本月请求次数，共 16,110 次', `今天截至 ${clockOf(now)}`, '本月有 3 人次用到每日上限，用完后当天不能再用 AI', '7 天一共 6,570 次', '12 月 14 日请求 1,520 次', '今天到现在请求 860 次']) expect(pageText()).toContain(part)
  })

  it('部门的表格列出全部，一页放不下的接着取', async () => {
    on('GET /admin/ai/usage', (q: { group_by: string; cursor?: string }) => (q.group_by !== 'dept' ? { items: [] } : q.cursor ? { items: DEPTS.slice(4) } : { items: DEPTS.slice(0, 4), next_cursor: 'c1' }))
    await open(UsagePage)
    expect(text('.cards li')).toHaveLength(10)
    await click('button', '表格')
    const cells = text('.cards tbody td')
    expect([cells.length, cells.slice(0, 5), cells.slice(-5)]).toEqual([35, ['信息技术部', '412', '30', '18', '2'], ['未分配部门', '不到 0.1', '0', '1', '0']])
  })

  it('换成别的月：重新取整个月，旧的数字不留着；晚到的不要', async () => {
    await open(UsagePage)
    let late = (_: unknown): void => undefined
    on('GET /admin/ai/usage/overview', (q: { from: string }) => (q.from === '2025-11-01' ? new Promise((ok) => (late = ok)) : overview({ tokens: 3000, users_total: 0, public_enabled: true, public_requests: 12 })))
    document.querySelector<HTMLElement>('.month .el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '11 月')
    expect(text('.kpi')[0]).toBe('11 月用量—正在读取…')
    expect(charts().slice(-2)).toEqual(['dept', 'feature'].map((group_by) => ({ from: '2025-11-01', to: '2025-11-30', group_by, limit: 200 })))
    expect(queries('/daily')).toHaveLength(1)
    document.querySelector<HTMLElement>('.month .el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '10 月')
    late(overview({ tokens: 99_990_000 }))
    await settle()
    expect(text('.kpi')).toEqual(['10 月用量3,000token每人每天上限 20 万去修改', `今日请求860次截至 ${clockOf(now)}`, '10 月用过的人84人共 0 人', '公网模型已开启10 月 12 次管控设置'])
  })

  it('没有取到的那一块可以重试，别的照常；后来没有取到的写明', async () => {
    const down = (): never => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    }
    on('GET /admin/ai/usage/overview', down)
    on('GET /admin/ai/usage/daily', down)
    await open(UsagePage)
    expect(text('.kpi')[0]).toBe('本月用量—没有取到')
    expect([pageText().includes('用量没有取到。'), pageText().includes('近 7 天请求没有取到。'), text('.cards li').length]).toEqual([true, true, 10])
    on('GET /admin/ai/usage/daily', () => ({ items: DAYS }))
    await click('.cards button', '重试')
    expect(document.querySelectorAll('.bars button')).toHaveLength(7)
    on('GET /admin/ai/usage/overview', () => overview({ users_used: 190 }))
    await click('.note-bar button', '重试')
    expect(text('.kpi')[2]).toBe('本月用过的人190人共 186 人 · 占 100%')
    for (const path of ['', '/overview', '/daily']) on(`GET /admin/ai/usage${path}`, down)
    document.dispatchEvent(new Event('visibilitychange'))
    for (const part of [`最新的数字没有取到，下面是 ${clockOf(now)} 的。`, '本月 · 单位：万 token · 最新的没有取到', '共 16,110 次 · 最新的没有取到', `今天截至 ${clockOf(now)} · 最新的没有取到`]) await shows(part)
    expect(text('.cards li')).toHaveLength(10)

    await open(UsagePage)
    on('GET /admin/ai/usage', (q: { group_by: string }) => ({ items: q.group_by === 'dept' ? DEPTS : FEATURE_ROWS }))
    for (const what of ['各部门用量', '各能力占比']) {
      const card = [...document.querySelectorAll('.cards > *')].find((e) => e.textContent!.includes(`${what}没有取到。`))!
      card.querySelector<HTMLElement>('p button')!.click()
      await settle()
      expect(card.querySelectorAll('li').length).toBeGreaterThan(0)
    }
  })

  it('这个月还没有人用过：部门写明没有，不画空的条', async () => {
    on('GET /admin/ai/usage', () => ({ items: [] }))
    on('GET /admin/ai/usage/daily', () => ({ items: DAYS.map((d) => ({ ...d, requests: 0 })) }))
    await open(UsagePage)
    expect(pageText()).toContain('本月还没有人用过 AI')
    expect([pageText().includes('本月没有人用到每日上限'), text('.cards li').at(-1), document.querySelectorAll('.cards li i').length, text('.bars em')]).toEqual([true, '知识库问答0%0 次', 0, ['0']])
  })

  it('过了月底，选着“本月”的换到新的一个月', async () => {
    vi.useRealTimers()
    vi.useFakeTimers({ now: new Date('2025-12-31T15:59:50Z'), toFake: ['setInterval', 'clearInterval', 'Date'] })
    await open(UsagePage)
    expect(queries('/overview')).toEqual([{ from: '2025-12-01', to: '2025-12-31' }])
    vi.advanceTimersByTime(30_000)
    await settle()
    expect(queries('/overview').at(-1)).toEqual({ from: '2026-01-01', to: '2026-01-01' })
  })

  it('导出：选按什么分，范围和页面上的一样，双击只导一次；没有导出的写明原因', async () => {
    const path = 'GET /admin/ai/usage/export?from=2025-11-01&to=2025-11-30&group_by=user'
    on(path, () => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    })
    await open(UsagePage)
    document.querySelector<HTMLElement>('.month .el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', '11 月')
    const item = await menuItem('导出', '按人员')
    item.click()
    item.click()
    await shows('服务暂时不可用')
    expect(sent(path)).toHaveLength(1)
    // 没有导出的可以再来一次
    ;(await menuItem('导出', '按人员')).click()
    await vi.waitFor(() => expect(sent(path)).toHaveLength(2))
  })
})
