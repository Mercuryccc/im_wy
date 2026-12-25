/** 用量与知识库 · 模型服务的指标和知识库索引。 */
import { ApiError } from '@im/core'
import type { AIKBJob, AIKBJobQuery, AIKBStats, AIMetrics, AIProviderMetrics } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { shortTime } from '../../format'
import KnowledgeCard from '../ai/KnowledgeCard.vue'
import LoadCard from '../ai/LoadCard.vue'
import { nil } from './ai-data'
import { byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const T = '2026-12-20T02:00:00Z'
const text = (selector: string): string[] => [...document.querySelectorAll(selector)].map((e) => e.textContent!.replace(/\s+/g, ' ').trim())
const down = (): never => {
  throw new ApiError(503, 'unavailable', '没有启用搜索服务')
}
/** 定时那一次：页面切回来时马上取。 */
async function again(): Promise<void> {
  document.dispatchEvent(new Event('visibilitychange'))
  await settle()
}
beforeEach(reset)

describe('模型服务', () => {
  const one = (over: Partial<AIProviderMetrics> = {}): AIProviderMetrics => ({ id: 1, name: '单位大模型平台', kind: 'intranet', status: 'ok', in_flight: 8, max_concurrency: 32, queue_len: 0, ttft_p95_ms: 1420, fail_rate: 0.012, requests: 1260, ...over })
  const metrics = (providers: AIProviderMetrics[], over: Partial<AIMetrics> = {}): AIMetrics => ({ at: T, window_s: 900, queue_len: 3, in_flight: 8, ttft_p95_ms: 1420, fail_rate: 0.012, kb_backlog: 0, public_enabled: false, public_requests_today: 0, providers, ...over })

  it('每个提供方用了几个并发、最近快不快；停用的只写状态；合计在下面', async () => {
    on('GET /admin/ai/metrics', () => metrics([one({ queue_len: 3 }), one({ id: 2, name: '备用', status: 'down', in_flight: 0, requests: 3, fail_rate: 1, ttft_p95_ms: 0 }), one({ id: 3, name: 'DeepSeek', kind: 'public', status: 'public_off' })]))
    await open(LoadCard)
    expect(text('.load li')).toEqual(['单位大模型平台内网平台并发 8 / 32排队 3 个 · 最近 15 分钟 1,260 次 · 失败 1% · 首字 1.4 秒', '备用内网平台不可用最近 15 分钟 3 次 · 失败 100%', 'DeepSeek第三方公网公网已关闭'])
    expect([...document.querySelectorAll<HTMLElement>('.meter i')].map((e) => e.style.width)).toEqual(['25%', '0%'])
    expect([text('.card-head .status-tag'), text('dl > div')]).toEqual([['1 个不可用'], ['排队请求3', '首字延迟 P951.4秒', '失败率1%']])
  })

  it('没有请求、没有启用、没有配置的分开写，不写成 0', async () => {
    const idle = { requests: 0, ttft_p95_ms: 0, fail_rate: 0 }
    on('GET /admin/ai/metrics', () => metrics([one({ ...idle, ttft_p95_ms: 20 })], { ...idle, queue_len: 0 }))
    await open(LoadCard)
    expect([text('.card-head .status-tag'), text('.load li small'), text('dd')]).toEqual([['正常'], ['最近 15 分钟没有请求'], ['0', '—', '—']])
    on('GET /admin/ai/metrics', () => metrics([one({ ttft_p95_ms: 20 })], { ttft_p95_ms: 20 }))
    await again()
    expect([text('.load li small')[0], text('dd')[1]]).toEqual([expect.stringContaining('首字 0.1 秒'), '0.1秒'])
    on('GET /admin/ai/metrics', () => metrics([one({ status: 'disabled' })]))
    await again()
    expect(text('.card-head .status-tag')).toEqual(['没有启用的'])
    on('GET /admin/ai/metrics', () => metrics([], idle))
    await again()
    expect([text('.card-head .status-tag'), document.querySelector('.none a')!.getAttribute('href')]).toEqual([['没有配置'], '/ai/models'])
  })

  it('概览页上多两项：索引积压、今天发往公网几次；公网关着时写明，关以前发过的照写', async () => {
    const home = defineComponent(() => () => h(LoadCard, { home: true }))
    on('GET /admin/ai/metrics', () => metrics([one()], { kb_backlog: 1204 }))
    await open(home)
    expect([text('dl > div').slice(3), document.querySelector('.card-head a')!.getAttribute('href')]).toEqual([['知识库索引积压1,204个文件', '今天发往公网已关闭'], '/ai/usage'])
    on('GET /admin/ai/metrics', () => metrics([one()], { public_requests_today: 6 }))
    await again()
    expect(text('dl > div').at(-1)).toBe('今天发往公网6次')
    on('GET /admin/ai/metrics', () => metrics([one()], { public_enabled: true }))
    await again()
    expect(text('dl > div').at(-1)).toBe('今天发往公网0次')
  })

  it('没有取到时可以重试；后来没有取到的写明，留着原来的', async () => {
    on('GET /admin/ai/metrics', down)
    await open(LoadCard)
    expect(pageText()).toContain('模型服务的指标没有取到。')
    on('GET /admin/ai/metrics', () => metrics([one()]))
    await click('button', '重试')
    expect(text('.load li')).toHaveLength(1)
    on('GET /admin/ai/metrics', down)
    await again()
    expect([pageText().includes('最新的没有取到'), text('.load li').length]).toEqual([true, 1])
  })
})

describe('知识库索引', () => {
  const RETRY = 'POST /admin/ai/kb/jobs/retry'
  const REBUILD = 'POST /admin/ai/kb/rebuild'
  const job = (file_id: number, over: Partial<AIKBJob> = {}): AIKBJob => ({ file_id, file_name: `文件 ${file_id}.docx`, space: { id: 1, name: '信息技术部空间' }, status: 'done', chunks: 3, updated_at: T, ...over })
  let stats: AIKBStats
  let jobs: AIKBJob[]
  beforeEach(() => {
    stats = { done: 2318, pending: 3, failed: 2, skipped: 40, chunks: 9000, oldest_pending_at: T, rebuilding: false, rebuild_started_at: nil }
    jobs = [job(1), job(2, { file_name: '', space: { id: 9, name: '王强的个人空间' }, status: 'pending' }), job(3, { status: 'failed', error: '表格格式无法识别' }), job(4, { status: 'skipped', skip_reason: 'encrypted' }), job(5, { status: 'skipped', skip_reason: 'no_text' }), job(6, { status: 'skipped', skip_reason: 'unsupported' })]
    on('GET /admin/ai/kb/stats', () => stats)
    on('GET /admin/ai/kb/jobs', (q: AIKBJobQuery) => (q.cursor ? { items: [job(99)] } : { items: jobs.filter((j) => !q.status || j.status === q.status), next_cursor: 'c1' }))
  })
  const names = (): string[] => text('tbody tr td:nth-child(2)')
  async function pick(label: string): Promise<void> {
    document.querySelector<HTMLElement>('.status .el-select__wrapper')!.click()
    await settle()
    await click('.el-select-dropdown__item', label)
  }

  it('进了多少、每个文件的结果和原因；个人和群空间的文件不显示名称', async () => {
    await open(KnowledgeCard)
    expect(text('dl > div')).toEqual(['已入库2,318 个文件', '解析中3 个', '失败2 个', '跳过40 个'])
    expect(names()).toEqual(['文件 1.docx', '不显示文件名', '文件 3.docx', '文件 4.docx', '文件 5.docx', '文件 6.docx'])
    expect(text('tbody tr td:nth-child(4)')).toEqual(['已入库', '解析中', '失败表格格式无法识别', '跳过文件有密码', '跳过抽取不到文字', '跳过不支持这种文件'])
    expect(text('tbody tr')[1]).toContain('王强的个人空间')
  })

  it('按结果筛选从第一页看；翻到后面时定时刷新不动，回到第一页换成新的', async () => {
    await open(KnowledgeCard)
    await click('button', '下一页')
    expect([names(), sent('GET /admin/ai/kb/jobs').at(-1)]).toEqual([['文件 99.docx'], { status: undefined, limit: 10, cursor: 'c1' }])
    jobs = [job(7), ...jobs]
    await again()
    expect(names()).toEqual(['文件 99.docx'])
    await click('button', '上一页')
    expect(names()[0]).toBe('文件 7.docx')
    await click('button', '下一页')
    await pick('失败')
    expect([names(), pageText().includes('第 1 页'), sent('GET /admin/ai/kb/jobs').at(-1)]).toEqual([['文件 3.docx'], true, { status: 'failed', limit: 10 }])
    await click('button', '下一页')
    expect(sent('GET /admin/ai/kb/jobs').at(-1)).toEqual({ status: 'failed', limit: 10, cursor: 'c1' })
    await click('button', '上一页')
    jobs = []
    await again()
    expect(pageText()).toContain('没有这样的文件')
    await pick('全部结果')
    expect(pageText()).toContain('文件库里还没有文件')
  })

  it('换了条件没有取到：不拿原来的列表充数，可以重试；条件没变的留着原来的，写明没有取到', async () => {
    await open(KnowledgeCard)
    on('GET /admin/ai/kb/stats', down)
    await pick('失败')
    await shows('知识库索引没有取到。')
    expect([names(), [...document.querySelectorAll('button')].filter(visible).some((b) => b.textContent!.includes('下一页'))]).toEqual([[], false])
    on('GET /admin/ai/kb/stats', () => stats)
    await click('button', '重试')
    expect(names()).toEqual(['文件 3.docx'])
    on('GET /admin/ai/kb/stats', down)
    await again()
    expect([pageText().includes('最新的没有取到'), names()]).toEqual([true, ['文件 3.docx']])
  })

  it('重试失败的文件：说明有几个，马上换成新的；没有失败的就没有这个按钮', async () => {
    on(RETRY, () => {
      stats = { ...stats, failed: 0, pending: 5 }
      jobs = jobs.map((j) => (j.status === 'failed' ? job(j.file_id, { status: 'pending' }) : j))
      return { queued: 2 }
    })
    await open(KnowledgeCard)
    const button = byText('button', '重试失败的文件')
    button.click()
    button.click()
    await shows('2 个文件重新排队了')
    expect([sent(RETRY).length, text('dl > div')[2], text('tbody tr td:nth-child(4)')[2], pageText().includes('重试失败的文件')]).toEqual([1, '失败0 个', '解析中', false])
    stats = { ...stats, failed: 1 }
    await again()
    on(RETRY, () => ({ queued: 0 }))
    await click('button', '重试失败的文件')
    await shows('现在没有失败的文件')
  })

  it('全量重建要确认；正在重建时写明、没有这个按钮；没有做成的写原因，也重新取', async () => {
    await open(KnowledgeCard)
    await click('button', '全量重建…')
    await shows('重建期间知识库问答照常使用原来的索引')
    await click('.el-message-box button', '取消')
    expect(sent(REBUILD)).toHaveLength(0)
    on(REBUILD, () => {
      stats = { ...stats, rebuilding: true, rebuild_started_at: T }
      throw new ApiError(409, 'conflict', '正在全量重建，请等它完成')
    })
    await vi.waitFor(() => expect([...document.querySelectorAll('.el-message-box')].filter(visible)).toHaveLength(0))
    await click('button', '全量重建…')
    await click('.el-message-box button', '开始重建')
    await shows('正在全量重建，请等它完成')
    await shows(`正在全量重建，${shortTime(T)} 开始`)
    expect(pageText()).not.toContain('全量重建…')
    stats = { ...stats, rebuilding: false }
    await again()
    expect(pageText()).toContain(`上次全量重建 ${shortTime(T)}`)
    on(REBUILD, () => ({ queued: 2363 }))
    await click('button', '全量重建…')
    await click('.el-message-box button', '开始重建')
    await shows('开始全量重建，一共 2,363 个文件')
  })
})
