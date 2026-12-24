/** 应用与机器人 · 调用记录：打开页签才查、筛选、详情、立即重发。 */
import { ApiError } from '@im/core'
import type { OpenCallRecord } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AppsPage from '../open/AppsPage.vue'
import { PERIODS, rangeOf } from '../open/results'
import { DEPTS, byText, click, open, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'
import { app, call, robots } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const CALLS = 'GET /admin/apps/calls'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const cells = (): string[] => [...document.querySelectorAll('.calls tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => squash(c.textContent)).join('|'))
const queries = (): Array<Record<string, unknown>> => sent(CALLS) as Array<Record<string, unknown>>
async function pick(label: string, option: string): Promise<void> {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}

let items: OpenCallRecord[]
async function show(): Promise<void> {
  await open(AppsPage)
  await click('[role="tab"]', '调用记录')
}

beforeEach(() => {
  reset()
  on('GET /admin/apps', () => ({ items: [app({ id: 7 }), app({ id: 9, name: '单点登录测试系统' })] }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  robots()
  items = [
    call(),
    call({ id: 302, app: { id: 9, name: '单点登录测试系统' }, event: 'slo_notify', summary: '单点退出通知 · 张伟', result: 'failed', attempts: 5, can_retry: true, error_code: 'notify_failed', ip: '', request_id: undefined, http_status: 502, latency_ms: 3010 }),
    call({ id: 303, event: 'send', summary: '发消息 · 应用已停用', result: 'rejected', error_code: 'app_disabled', http_status: 403 }),
  ]
  on(CALLS, () => ({ items, total: 3, failed: 2 }))
})

describe('调用记录', () => {
  it('打开页签才查，换页签回来不重新查；列出结果、条数', async () => {
    await open(AppsPage)
    expect(sent(CALLS)).toHaveLength(0)
    await click('[role="tab"]', '调用记录')
    expect(squash(document.querySelector('.calls h2')!.textContent)).toBe('调用记录今天 · 3 条，2 条未成功')
    expect(cells().map((c) => c.replace(/^[^|]*\|/, ''))).toEqual([
      '巡巡检脚本|发消息给群 · 监控告警群|成功|1|详情',
      '单单点登录测试系统|单点退出通知 · 张伟|失败|5|立即重发 详情',
      '巡巡检脚本|发消息 · 应用已停用|已拒绝|1|详情',
    ])
    expect(cells()[0]).toMatch(/^\d\d:58:40\|/)
    await click('[role="tab"]', '应用2')
    await click('[role="tab"]', '调用记录')
    expect(sent(CALLS)).toHaveLength(1)
  })

  it('按应用、结果、日期查，翻页带上同样的条件', async () => {
    await show()
    const { from } = rangeOf(PERIODS[0]!)
    expect(queries()[0]).toEqual({ from, limit: 20 })
    await pick('应用', '单点登录测试系统')
    await pick('结果', '未成功')
    on(CALLS, () => ({ items, total: 30, failed: 30, next_cursor: 'n2' }))
    await pick('日期', '昨天')
    const { from: start, to } = rangeOf(PERIODS[1]!)
    expect(to).toBe(from)
    expect(queries().at(-1)).toEqual({ app_id: 9, result: 'failed', from: start, to, limit: 20 })
    await click('.calls button', '下一页')
    expect(queries().at(-1)).toEqual({ app_id: 9, result: 'failed', from: start, to, limit: 20, cursor: 'n2' })
    on(CALLS, () => ({ items: [], total: 0, failed: 0 }))
    await pick('日期', '最近 7 天')
    await shows('最近 7 天没有符合条件的调用记录')
    expect(squash(document.querySelector('.calls h2')!.textContent)).toBe('调用记录最近 7 天 · 0 条')
  })

  it('先查的后返回：条数和表格一样，只认最后一次', async () => {
    await show()
    let finish = (_: unknown): void => undefined
    on(CALLS, () => new Promise((resolve) => (finish = resolve)))
    await pick('日期', '最近 90 天')
    on(CALLS, () => ({ items: items.slice(0, 1), total: 1, failed: 0 }))
    await pick('日期', '今天')
    finish({ items, total: 8000, failed: 312 })
    await settle()
    expect(squash(document.querySelector('.calls h2')!.textContent)).toBe('调用记录今天 · 1 条')
    expect(cells()).toHaveLength(1)
  })

  it('单点登录没有记耗时，不写 0 毫秒', async () => {
    items = [call({ event: 'sso_login', summary: '单点登录 · 张伟', latency_ms: 0, http_status: undefined })]
    await show()
    await click('.calls button', '详情')
    expect(squash(document.querySelector('.el-drawer dl')!.textContent)).toContain('耗时—')
  })

  it('详情写明原因和来源', async () => {
    await show()
    const row = [...document.querySelectorAll('.calls tbody tr')][2]!
    row.querySelector('button')!.click()
    await settle()
    const text = squash(document.querySelector('.el-drawer dl')!.textContent)
    for (const part of ['结果已拒绝', '原因应用已停用app_disabled', 'HTTP 状态403', '来源 IP10.10.2.7', '耗时18 毫秒', '请求编号req-7f']) expect(text).toContain(part)
  })

  it('立即重发：换成重试中，不重新查；已经不能重发时重新查', async () => {
    on('POST /admin/apps/calls/302/retry', () => ({ ...items[1], result: 'retrying', can_retry: false }))
    await show()
    await click('.calls button', '立即重发')
    expect(cells()[1]).toContain('失败，重试中|5|详情')
    expect(sent(CALLS)).toHaveLength(1)
    await click('.calls button', '刷新')
    on('POST /admin/apps/calls/302/retry', () => {
      throw new ApiError(409, 'conflict', '这条通知已经在重试')
    })
    await click('.calls button', '立即重发')
    await shows('这条通知已经在重试')
    expect(sent(CALLS)).toHaveLength(3)
  })
})
