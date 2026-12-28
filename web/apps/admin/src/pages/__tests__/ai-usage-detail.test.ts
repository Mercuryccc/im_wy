/** 用量与知识库 · 用量明细：按人员、部门、能力、模型。 */
import { ApiError } from '@im/core'
import type { AIUsageRow } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import type { UsageGroup } from '../../api/ai'
import { clockOf } from '../../format'
import DetailCard from '../ai/DetailCard.vue'
import { detailOf } from '../ai/usage'
import { publicModel } from './ai-data'
import { click, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const PATH = 'GET /admin/ai/usage'
const row = (over: Partial<AIUsageRow>): AIUsageRow => ({ requests: 1200, tokens_in: 3000, tokens_out: 1000, tokens: 4000, users: 5, public_requests: 7, quota_hits: 2, ...over })
const ROWS: Record<string, AIUsageRow[]> = {
  user: [row({ user: { id: 9, display_name: '王强' }, dept: { id: 3, name: '信息技术部' }, users: undefined })],
  dept: [row({ dept: { id: 0, name: '未分配部门' } })],
  feature: [row({ feature: 'kb' })],
  model: [row({ model: publicModel }), row({ model: { ...publicModel, provider_id: 1, model_id: '1:deepseek-chat', provider_name: '单位大模型平台', provider_kind: 'intranet' } })],
}
const text = (selector: string): string[] => [...document.querySelectorAll(selector)].map((e) => e.textContent!.replace(/\s+/g, ' ').trim())
const page = defineComponent(() => {
  const group = ref<UsageGroup>('user')
  return () => h(DetailCard, { month: '2025-11', name: '11 月', deptName: (d: { name: string }) => d.name, modelValue: group.value, 'onUpdate:modelValue': (g: UsageGroup) => (group.value = g) })
})

describe('用量明细', () => {
  beforeEach(() => {
    reset()
    on(PATH, (q: { group_by: string }) => ({ items: ROWS[q.group_by] }))
  })

  it('四种分法各有哪几列：上限只有人员和部门有，人数只有人员没有；模型写明提供方是内网还是公网', async () => {
    await open(page)
    expect(sent(PATH)).toEqual([{ from: '2025-11-01', to: '2025-11-30', group_by: 'user', limit: 10, cursor: undefined }])
    expect([text('thead th'), text('tbody td')]).toEqual([['人员', '部门', '请求次数', '输入 token', '输出 token', '合计 token', '发往公网', '到上限人次'], ['王强', '信息技术部', '1,200', '3,000', '1,000', '4,000', '7', '2']])
    await click('button', '部门')
    expect([text('thead th'), text('tbody td')]).toEqual([['部门', '请求次数', '输入 token', '输出 token', '合计 token', '发往公网', '人数', '到上限人次'], ['未分配部门', '1,200', '3,000', '1,000', '4,000', '7', '5', '2']])
    expect(pageText()).toContain('部门按使用人现在的主部门算，不含下级部门；没有请求的不列。')
    await click('button', '能力')
    expect([pageText().includes('主部门'), pageText().includes('没有请求的不列。')]).toEqual([false, true])
    expect([text('thead th'), text('tbody td')[0]]).toEqual([['能力', '请求次数', '输入 token', '输出 token', '合计 token', '发往公网', '人数'], '知识库问答'])
    await click('button', '模型')
    expect([text('thead th')[1], text('tbody td:nth-child(2)')]).toEqual(['提供方', ['DeepSeek · 第三方公网', '单位大模型平台 · 内网平台']])
  })

  it('换分法从第一页看；还没取到时不把原来的放进新的列', async () => {
    let answer = (_: unknown): void => undefined
    on(PATH, (q: { group_by: string; cursor?: string }) => (q.group_by === 'dept' ? new Promise((ok) => (answer = ok)) : { items: ROWS.user, next_cursor: q.cursor ? undefined : 'c1' }))
    await open(page)
    await click('button', '下一页')
    expect([pageText().includes('第 2 页，没有更多了'), (sent(PATH).at(-1) as { cursor: string }).cursor]).toEqual([true, 'c1'])
    await click('button', '部门')
    expect(text('tbody tr')).toEqual([])
    answer({ items: ROWS.dept })
    await settle()
    expect([text('tbody td')[0], pageText().includes('第 1 页')]).toEqual(['未分配部门', true])
  })

  describe('一直开着', () => {
    const start = new Date('2025-12-15T02:30:00Z')
    beforeEach(() => void vi.useFakeTimers({ now: start, toFake: ['setInterval', 'clearInterval', 'Date'] }))
    afterEach(() => void vi.useRealTimers())
    async function later(): Promise<Date> {
      vi.advanceTimersByTime(5 * 60_000)
      await settle()
      return new Date()
    }

    it('第一页每 5 分钟换成新的，写明截至几点；翻到后面的不动，回到第一页再换', async () => {
      let n = 1
      on(PATH, (q: { cursor?: string }) => ({ items: [row({ user: { id: 9, display_name: '王强' }, requests: q.cursor ? 1000 + n : n })], next_cursor: q.cursor ? undefined : 'c1' }))
      const count = (): string => text('tbody td')[2]!
      await open(page)
      expect([count(), text('small')]).toEqual(['1', [`11 月 · token 多的在前 · 截至 ${clockOf(start)}`]])
      n = 2
      const second = await later()
      expect([count(), text('small')]).toEqual(['2', [`11 月 · token 多的在前 · 截至 ${clockOf(second)}`]])
      await click('button', '下一页')
      n = 3
      const third = await later()
      expect([count(), text('small')[0], pageText().includes('第 2 页')]).toEqual(['1,002', `11 月 · token 多的在前 · 截至 ${clockOf(second)}`, true])
      await click('button', '上一页')
      expect([count(), text('small')[0]]).toEqual(['3', `11 月 · token 多的在前 · 截至 ${clockOf(third)}`])
      on(PATH, () => {
        throw new ApiError(503, 'unavailable', '服务暂时不可用')
      })
      await later()
      expect([count(), text('small')[0]]).toEqual(['3', `11 月 · token 多的在前 · 截至 ${clockOf(third)} · 最新的没有取到`])
      // 换了分法没有取到：不拿原来的充数
      await click('button', '部门')
      expect([pageText().includes('用量明细没有取到。'), text('tbody tr'), text('small')]).toEqual([true, [], ['11 月 · token 多的在前']])
    })
  })

  it('同名的部门各是各的一行', () => {
    const ids = [51, 52].map((id) => detailOf(row({ dept: { id, name: '综合组' } }), 'dept', (d) => d.name).id)
    expect(new Set(ids).size).toBe(2)
  })

  it('没有取到可以重试；没有人用过的写明', async () => {
    on(PATH, () => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    })
    await open(page)
    await shows('用量明细没有取到。')
    on(PATH, () => ({ items: [] }))
    await click('button', '重试')
    expect(pageText()).toContain('11 月还没有人用过 AI')
  })
})
