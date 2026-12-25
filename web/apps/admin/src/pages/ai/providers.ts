/** 模型提供方：状态怎么写、启停前的确认。 */
import { ApiError } from '@im/core'
import type { AIProvider } from '@im/protocol'
import { confirmDanger } from '../../components/common'
import { shortTime } from '../../format'

/** 四项能力的名称。 */
export const FEATURES: Record<string, string> = { chat: '对话助手', summary: '会话总结', writing: '写作辅助', kb: '知识库问答' }

const STATES: Record<string, { kind: 'ok' | 'bad' | 'neutral'; text: string }> = {
  ok: { kind: 'ok', text: '正常' },
  down: { kind: 'bad', text: '不可用' },
  disabled: { kind: 'neutral', text: '已停用' },
  not_configured: { kind: 'neutral', text: '未配置' },
  public_off: { kind: 'neutral', text: '公网已关闭' },
}
export const stateOf = (p: AIProvider): (typeof STATES)[string] => STATES[p.status] ?? { kind: 'neutral', text: p.status }

/** 接口地址下面的小字：连不上时写原因，经代理的注明。 */
export const noteOf = (p: AIProvider): string =>
  [p.use_proxy && '经单位出网代理', p.status === 'down' && p.last_error && `${p.last_error} · ${shortTime(p.last_error_at)}`].filter(Boolean).join(' · ')

/** 还有能力在用它时，是哪几项；别的错误返回空字符串。 */
export const usedBy = (e: unknown): string =>
  e instanceof ApiError && e.code === 'ai_provider_in_use' ? `“${((e.details.features as string[] | undefined) ?? []).map((f) => FEATURES[f] ?? f).join('”“')}”` : ''

/** 启用公网的、停用任何一个，都要先确认；启用内网的不用。 */
export async function confirmSwitch({ name, kind, base_url }: Pick<AIProvider, 'name' | 'kind' | 'base_url'>, on: boolean): Promise<boolean> {
  if (!on) return confirmDanger(`停用“${name}”？`, { title: '停用提供方', detail: '用到它的能力马上改用其他模型；没有其他模型的能力变为不可用。', confirmText: '停用' })
  return kind !== 'public' || confirmDanger(`启用公网提供方“${name}”？`, {
    title: '启用公网提供方',
    detail: ['公网大模型开启、能力路由又对部门开放公网以后，这些部门的提问内容会在脱敏后发往它。', `接口地址：${base_url}`],
    confirmText: '启用',
  })
}
