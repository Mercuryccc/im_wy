import { ApiError } from '@im/core'
import type { AuditChainStatus, AuditChainVerify } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ChainCard from '../oplog/ChainCard.vue'
import { byText, click, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

/** 服务端给的是 null，生成的类型写成了可以没有。 */
const none = null as unknown as undefined
const at = (h: number, m = 0, s = 0): string => new Date(2025, 11, 15, h, m, s).toISOString()
const run = (id: number, over: Partial<AuditChainVerify> = {}): AuditChainVerify => ({
  id, trigger: 'schedule', operator: none, status: 'ok', started_at: at(4, 30), finished_at: at(4, 30, 2), from_id: 1, to_id: 1200, checked: 1200, broken_at_id: none, msg: '哈希链完整，共校验 1200 条', ...over,
})
let chain: AuditChainStatus
const off = (text: string): boolean => (byText('button', text) as HTMLButtonElement).disabled
const compact = (el: Element | null): string => el!.textContent!.replace(/\s+/g, '')

describe('哈希链校验', () => {
  beforeEach(() => {
    reset()
    chain = { state: 'ok', latest_id: 1234, latest_hash: 'ab'.repeat(32), pruned_before_id: 0, anchor_unreadable: false, latest_anchor: { at: at(4, 30), log_id: 1200, hash: 'cd'.repeat(32) }, running: none, history: [run(7)] }
    on('GET /audit/chain', () => structuredClone(chain))
  })

  it('显示结论、最近一次校验、锚点和最新一条；没有在校验时不反复取', async () => {
    await open(ChainCard, { pollMs: 5 })
    for (const part of ['完整', '2025-12-15 04:30 · 每日任务', '1200 条', '编号 1200cdcdcdcdcdcd…', '编号 1234abababababab…', '没有清理过']) expect(pageText()).toContain(part)
    await new Promise((r) => setTimeout(r, 40))
    expect(sent('GET /audit/chain')).toHaveLength(1)
  })

  it('立即校验：途中显示进度，按钮不能再点；结束后提示结果，不再取', async () => {
    on('POST /audit/chain/verify', () => {
      chain.running = run(8, { trigger: 'manual', operator: { id: 9, display_name: '王强' }, status: 'running', finished_at: none, to_id: 1000, checked: 450 })
      return chain.running
    })
    await open(ChainCard, { pollMs: 30 })
    await click('button', '立即校验')
    await shows('45% · 手动 · 王强')
    expect(pageText()).toContain('校验中')
    expect(pageText()).toContain('已校验450 条')
    expect(off('立即校验')).toBe(true)
    chain = { ...chain, running: none, history: [run(8, { trigger: 'manual', msg: '哈希链完整，共校验 1234 条' }), run(7)] }
    await shows('哈希链完整，共校验 1234 条')
    await settle()
    expect(off('立即校验')).toBe(false)
    const times = sent('GET /audit/chain').length
    await new Promise((r) => setTimeout(r, 90))
    expect(sent('GET /audit/chain')).toHaveLength(times)
  })

  it('别人刚发起了一次：说明以后接着显示那一次的进度；离开页面不再取', async () => {
    on('POST /audit/chain/verify', () => {
      chain.running = run(8, { trigger: 'imctl', status: 'running', finished_at: none, from_id: 0, to_id: 0, checked: 0 })
      throw new ApiError(409, 'verify_running', '已有一次哈希链校验在进行', { verify_id: 8 })
    })
    await open(ChainCard, { pollMs: 30 })
    await click('button', '立即校验')
    await shows('已有一次哈希链校验在进行')
    await shows('正在开始 · 服务器命令')
    reset()
    await new Promise((r) => setTimeout(r, 90))
    expect(sent('GET /audit/chain')).toHaveLength(0)
  })

  it('有断裂：写明第几条、什么原因；最近一次没有完成的，另外说明，结论用再往前一次的', async () => {
    const broken = run(8, { status: 'broken', checked: 88, broken_at_id: 88, broken_reason: 'hash_mismatch', msg: '第 88 条的内容与哈希不符，可能被修改' })
    chain = { ...chain, state: 'broken', pruned_before_id: 51, latest_anchor: none, history: [run(9, { status: 'failed', from_id: 0, to_id: 0, msg: '没能完成校验：连不上数据库', started_at: at(9), finished_at: at(9, 1, 5) }), broken, run(7)] }
    await open(ChainCard)
    expect(document.querySelector('[role=alert]')!.textContent).toContain('2025-12-15 04:30 校验发现断裂：第 88 条的内容与哈希不符，可能被修改。')
    expect(pageText()).toContain('2025-12-15 09:00 的一次没能完成校验：连不上数据库。下面是再往前一次的结果。')
    expect(pageText()).toContain('编号 51 以前的已清理')
    await click('button', '校验记录')
    const rows = [...document.querySelectorAll('.el-dialog .el-table__row')].map(compact)
    expect(rows).toEqual(['2025-12-1509:00每日任务没有完成—1分5秒没能完成校验：连不上数据库', '2025-12-1504:30每日任务有断裂1到12002秒第88条的内容与哈希不符，可能被修改', '2025-12-1504:30每日任务完整1到12002秒哈希链完整，共校验1200条'])
  })

  it('锚点读不到：写明，提醒联系运维；不说没有清理过', async () => {
    chain = { ...chain, latest_anchor: none, anchor_unreadable: true }
    await open(ChainCard)
    for (const part of ['最近一次锚定读不到', '按保留期清理锚点读不到，无法确定', '锚点文件）读不到、不见了']) expect(pageText().replace(/\s+/g, '')).toContain(part)
    expect(pageText()).not.toContain('没有清理过')
    // 锚点还在、前面的日志没了：不能只说是文件的问题
    chain = { ...chain, latest_anchor: { at: at(4, 30), log_id: 800, hash: 'cd'.repeat(32) } }
    await open(ChainCard)
    for (const part of ['编号800', '没有清理记录，但前面的日志不在了，无法确定', '也可能是日志被人删除']) expect(pageText().replace(/\s+/g, '')).toContain(part)
    expect(pageText()).not.toContain('读不到')
  })

  it('没有取到：说明，点“刷新”再取；从没校验过的写清楚', async () => {
    on('GET /audit/chain', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(ChainCard)
    expect(pageText()).toContain('校验结果没有取到，请点“刷新”重试')
    expect(() => byText('button', '立即校验')).toThrow()
    on('GET /audit/chain', () => ({ state: 'unknown', latest_id: 0, latest_hash: '0'.repeat(64), pruned_before_id: 0, latest_anchor: null, anchor_unreadable: false, running: null, history: [] }))
    await click('button', '刷新')
    expect(pageText()).toContain('还没有校验过')
    expect(() => byText('button', '校验记录')).toThrow()
  })
})
