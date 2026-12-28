import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { usePolling } from '../../usePolling'
import OverviewPage from '../overview/OverviewPage.vue'
import { kpis, usage } from '../overview/kpis'
import { ticks } from '../../components/columns'
import { bars, peakIndex } from '../overview/online'
import { byText, click, open, pageText, reset, settle, shows } from './fake'
import { calls, on, sent } from './fake-client'
import { ago, now, overview } from './monitor-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

/** 昨天 11 时到今天 10 时。 */
const USERS = [155, 120, 132, 156, 160, 152, 141, 64, 31, 22, 15, 10, 8, 6, 5, 5, 5, 5, 6, 7, 18, 96, 151, 142]
const history = USERS.map((n, i) => ({ at: new Date(2025, 11, 14, 11 + i).toISOString(), peak_users: n, peak_devices: n + 9, messages: 0 }))

describe('概览与运行监控', () => {
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
    on('GET /admin/monitor/overview', () => overview())
    on('GET /admin/monitor/online-history', () => ({ items: history }))
    on('GET /admin/monitor/events', () => ({ items: [] }))
    on('GET /admin/ai/metrics', () => ({ queue_len: 0, in_flight: 1, ttft_p95_ms: 900, fail_rate: 0, kb_backlog: 3, public_enabled: false, public_requests_today: 0, providers: [{ id: 1, name: '单位大模型平台', kind: 'intranet', status: 'ok', in_flight: 1, max_concurrency: 16, queue_len: 0, ttft_p95_ms: 900, fail_rate: 0, requests: 20 }] }))
  })
  afterEach(() => void vi.useRealTimers())

  it('六个关键指标；没有采集到主机的写“—”，不当成 0', async () => {
    await open(OverviewPage)
    const text = pageText()
    for (const part of ['数据每 30 秒刷新 · 10:42 更新', '账号1,186个 · 待激活 0', '导入 1,172 · 新建 9 · 自助注册 5', '当前在线142人', '在线终端 156 个 · 今天最多 151 人', '今日消息3,846条', '截至 10:42 · 每分钟 12.3 条', '数据盘2.1/ 8 TB', '已用 26%', 'CPU23%', '8 核 · server-a', '内存18.4/ 32 GB', '已用 57%']) expect(text).toContain(part)
    const none = kpis(overview({ host: { name: '', cpu_percent: 0, cpu_cores: 0, mem_used_bytes: 0, mem_total_bytes: 0, disks: [] } }))
    expect(none.slice(3).map((k) => `${k.value}${k.note}${k.percent ?? ''}`)).toEqual(['—没有采集到', '—没有采集到', '—没有采集到'])
    expect(kpis(overview({ accounts: { ...overview().accounts, not_activated: 1003 } }))[0]!.unit).toBe('个 · 待激活 1,003')
    const high = overview()
    high.host.disks[1]!.used_percent = 90.1
    high.host.cpu_percent = 85.1
    expect(kpis(high).map((k) => k.kind)).toEqual([undefined, undefined, undefined, 'bad', 'warn', undefined])
    expect(usage(300, 1000)).toEqual({ value: '300', unit: '/ 1000 B' })
  })

  it('模型服务的指标另外取；没有取到时只影响这一张卡片', async () => {
    await open(OverviewPage)
    for (const part of ['单位大模型平台', '并发 1 / 16', '首字延迟 P950.9秒', '知识库索引积压3个文件', '今天发往公网已关闭']) expect(pageText().replace(/\s+/g, ' ')).toContain(part)
    on('GET /admin/ai/metrics', () => { throw new Error('断网') })
    await open(OverviewPage)
    expect(pageText()).toContain('模型服务的指标没有取到。')
    expect(pageText()).toContain('1,186')
  })

  it('在线人数图：标出峰值和现在，分清昨天和今天；方向键换一根，也能看成表格', async () => {
    await open(OverviewPage)
    expect(pageText()).toContain('最近 24 小时 · 按小时统计 · 峰值出现在昨天 15 时')
    expect([...document.querySelectorAll('.bars em')].map((e) => e.textContent)).toEqual(['160', '142'])
    expect([...document.querySelectorAll('.day')].map((e) => e.textContent)).toEqual(['昨天', '今天'])
    const last = byText('button', '今天 10 时到现在最多 142 人在线')
    expect([...document.querySelectorAll<HTMLElement>('.bars button')].filter((b) => b.tabIndex === 0)).toEqual([last])
    last.focus()
    last.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    await settle()
    expect(document.activeElement?.getAttribute('aria-label')).toBe('今天 9 时最多 151 人在线')
    await click('button', '数据表')
    expect(pageText()).toContain('昨天 11:00155昨天 17:00141昨天 23:008今天 5:006')
  })

  it('图的刻度：每格是 1、2、5 的倍数，正好盖住最高的；全是 0 时没有峰值；全在一天里的不分界', () => {
    expect([0, 4, 5, 160, 200, 201, 1900].map((n) => ticks(n).at(-1))).toEqual([4, 4, 8, 200, 200, 400, 2000])
    expect(peakIndex(bars(history.map((p) => ({ ...p, peak_users: 0 })), now))).toBe(-1)
    expect(peakIndex(bars([3, 7, 7, 1].map((n, i) => ({ ...history[i]!, peak_users: n })), now))).toBe(2)
    expect(bars([{ ...history[0]!, at: ago(72) }], now)[0]!.day).toBe('12 月 12 日')
  })

  it('还没有结果时写“正在读取”；在线人数后来没有取到，在标题旁写明', async () => {
    on('GET /admin/monitor/overview', () => new Promise(() => undefined))
    await open(OverviewPage)
    expect(pageText()).toContain('正在读取…')
    on('GET /admin/monitor/overview', () => overview())
    await open(OverviewPage)
    expect(pageText()).not.toContain('正在读取…')
    on('GET /admin/monitor/online-history', () => { throw new Error('断网') })
    document.dispatchEvent(new Event('visibilitychange'))
    await shows('峰值出现在昨天 15 时 · 最新的没有取到')
    expect(document.querySelectorAll('.bars button')).toHaveLength(24)
  })

  it('没有取到：说明后面会再取，可以马上重试；以前取到过的继续显示', async () => {
    let bad = true
    on('GET /admin/monitor/overview', () => {
      if (bad) throw new Error('断网')
      return overview()
    })
    await open(OverviewPage)
    expect(pageText()).toContain('数据没有取到。过一会儿会自动再取。')
    bad = false
    await click('button', '重试')
    expect(pageText()).not.toContain('没有取到')
    bad = true
    document.dispatchEvent(new Event('visibilitychange'))
    await shows('最新的数据没有取到，下面是 10:42 的。')
    expect(pageText()).toContain('1,186')
  })
})

describe('定时刷新', () => {
  it('隔一会儿取一次；切到后台时不取，回来马上取；离开页面就停', async () => {
    reset()
    on('GET /x', () => 1)
    const { fakeClient } = await import('./fake-client')
    await open(defineComponent(() => {
      const { data } = usePolling(() => fakeClient.rest.get('/x'), 40)
      return () => h('p', String(data.value))
    }))
    await vi.waitFor(() => expect(sent('GET /x').length).toBeGreaterThan(2))
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    const before = calls.length
    await new Promise((r) => setTimeout(r, 120))
    expect(calls).toHaveLength(before)
    hidden.mockRestore()
    document.dispatchEvent(new Event('visibilitychange'))
    expect(calls).toHaveLength(before + 1)
    reset()
    await new Promise((r) => setTimeout(r, 120))
    expect(calls).toHaveLength(0)
  })

  /** 每 20 毫秒取一次，最多等 400 毫秒。 */
  const slow = async (fetch: (signal: AbortSignal) => Promise<unknown>): Promise<void> => {
    reset()
    await open(defineComponent(() => {
      const { data, failed, at, load } = usePolling(fetch, 20, 400)
      return () => [h('p', `${data.value} ${failed.value ? '没有取到' : '正常'} ${at.value ? '有时间' : ''}`), h('button', { onClick: load }, '重试')]
    }))
  }

  it('比间隔慢的结果也用得上，还没回来时不再发新的', async () => {
    let [asked, now, most] = [0, 0, 0]
    await slow(async () => {
      const n = ++asked
      most = Math.max(most, ++now)
      await new Promise((r) => setTimeout(r, 35))
      now--
      return n
    })
    await vi.waitFor(() => expect(Number(pageText().split(' ')[0])).toBeGreaterThan(1))
    expect(pageText()).toContain('正常 有时间')
    expect(most).toBe(1)
  })

  it('一直没有回应的算没有取到，下次接着取；手动重试不等它', async () => {
    const signals: AbortSignal[] = []
    await slow((signal) => {
      signals.push(signal)
      return new Promise(() => undefined)
    })
    await shows('没有取到')
    expect(signals[0]!.aborted).toBe(true)
    await vi.waitFor(() => expect(signals.length).toBeGreaterThan(1))
    const n = signals.length
    byText('button', '重试').click()
    expect(signals).toHaveLength(n + 1)
    expect(signals[n - 1]!.aborted).toBe(true)
  })
})
