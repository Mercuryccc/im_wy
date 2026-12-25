/** 模型服务指标怎么写：用量页和概览页共用。 */
import type { AIMetrics, AIProviderMetrics } from '@im/protocol'
import type { State } from '../ops/nodes'
import { num } from '../overview/kpis'
import { stateOf } from './providers'
import { percent } from './usage'

/** 首字延迟，毫秒换成秒；最近 15 分钟没有请求的是 0。 */
export const seconds = (ms: number): string => (ms ? String(Math.max(0.1, Number((ms / 1000).toFixed(1)))) : '—')
export const failRate = (rate: number): string => percent(rate, 1)

/** 几个提供方合起来的状态：有一个不可用就算异常；停用的、公网没开的不算。 */
export function overall({ providers }: AIMetrics): State {
  const down = providers.filter((p) => p.status === 'down').length
  if (down) return { kind: 'bad', text: `${down} 个不可用` }
  if (providers.some((p) => p.status === 'ok')) return { kind: 'ok', text: '正常' }
  return { kind: 'neutral', text: providers.length ? '没有启用的' : '没有配置' }
}

/** 一个提供方下面的小字：不能用的只写状态。 */
export function noteOf(p: AIProviderMetrics): string {
  const recent = p.requests ? `最近 15 分钟 ${num(p.requests)} 次 · 失败 ${failRate(p.fail_rate)}${p.ttft_p95_ms ? ` · 首字 ${seconds(p.ttft_p95_ms)} 秒` : ''}` : '最近 15 分钟没有请求'
  return `${p.queue_len ? `排队 ${num(p.queue_len)} 个 · ` : ''}${recent}`
}
export const usable = (p: AIProviderMetrics): boolean => p.status === 'ok' || p.status === 'down'
export { stateOf }
