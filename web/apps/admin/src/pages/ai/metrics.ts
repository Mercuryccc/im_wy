/** 模型服务指标怎么写：用量页和概览页共用。 */
import type { AIMetrics, AIProviderMetrics } from '@im/protocol'
import type { State } from '../ops/nodes'
import { num } from '../overview/kpis'
import { stateOf } from './providers'
import { percent } from './usage'

/** 首字延迟，毫秒换成秒；最近 15 分钟没有请求的是 0。 */
export const seconds = (ms: number): string => (ms ? String(Math.max(0.1, Number((ms / 1000).toFixed(1)))) : '—')
export const failRate = (rate: number): string => percent(rate, 1)

/** 连续失败以后暂停一分钟，状态就变回 ok；试成功以前不能算正常，告警也还没有恢复。 */
export const stuck = (p: AIProviderMetrics): boolean => p.status === 'ok' && p.failing
/** 几个提供方合起来的状态：有一个不可用就算异常；停用的、公网没开的不算。 */
export function overall({ providers }: AIMetrics): State {
  const down = providers.filter((p) => p.status === 'down').length
  if (down) return { kind: 'bad', text: `${down} 个不可用` }
  const trying = providers.filter(stuck).length
  if (trying) return { kind: 'warn', text: `${trying} 个还没有恢复` }
  if (providers.some((p) => p.status === 'ok')) return { kind: 'ok', text: '正常' }
  return { kind: 'neutral', text: providers.length ? '没有启用的' : '没有配置' }
}

/** 一个提供方下面的小字：不能用的只写状态。 */
export function noteOf(p: AIProviderMetrics): string {
  const recent = p.requests ? `最近 15 分钟 ${num(p.requests)} 次 · 失败 ${failRate(p.fail_rate)}${p.ttft_p95_ms ? ` · 首字 ${seconds(p.ttft_p95_ms)} 秒` : ''}` : '最近 15 分钟没有请求'
  return `${p.queue_len ? `排队 ${num(p.queue_len)} 个 · ` : ''}${recent}`
}
/** 卡片下面的合计；概览页多两项：索引积压、今天发往公网几次。 */
export function totals(m: AIMetrics, home?: boolean): { label: string; value: string; unit?: string }[] {
  const off = !m.public_enabled && !m.public_requests_today
  return [
    { label: '排队请求', value: num(m.queue_len) },
    { label: '首字延迟 P95', value: seconds(m.ttft_p95_ms), unit: m.ttft_p95_ms ? '秒' : '' },
    { label: '失败率', value: m.providers.some((p) => p.requests) ? failRate(m.fail_rate) : '—' },
    ...(home ? [{ label: '知识库索引积压', value: num(m.kb_backlog), unit: '个文件' }, { label: '今天发往公网', value: off ? '已关闭' : num(m.public_requests_today), unit: off ? '' : '次' }] : []),
  ]
}
export const usable = (p: AIProviderMetrics): boolean => p.status === 'ok' || p.status === 'down'
export { stateOf }
