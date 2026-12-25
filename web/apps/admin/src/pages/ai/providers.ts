/** 模型提供方：状态怎么写、编辑的内容、启停前的确认。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIProviderUpdateRequest } from '@im/protocol'
import { fieldErrors } from '../../api/http'
import { confirmDanger } from '../../components/common'
import { shortTime } from '../../format'

/** 四项能力的名称。 */
export const FEATURES: Record<string, string> = { chat: '对话助手', summary: '会话总结', writing: '写作辅助', kb: '知识库问答' }
export const KINDS = [{ key: 'intranet', label: '内网平台' }, { key: 'public', label: '第三方公网' }]

const STATES: Record<string, { kind: 'ok' | 'bad' | 'neutral'; text: string }> = {
  ok: { kind: 'ok', text: '正常' },
  down: { kind: 'bad', text: '不可用' },
  disabled: { kind: 'neutral', text: '已停用' },
  not_configured: { kind: 'neutral', text: '未配置' },
  public_off: { kind: 'neutral', text: '公网已关闭' },
}
export const stateOf = (p: Pick<AIProvider, 'status'>): (typeof STATES)[string] => STATES[p.status] ?? { kind: 'neutral', text: p.status }

/** 接口地址下面的小字：经代理的注明；失败过的写原因和时间。后来连通了接口也还带着上次的原因，所以不是“不可用”时写成“最近一次失败”。 */
export const noteOf = (p: AIProvider): string =>
  [p.use_proxy && '经单位出网代理', p.last_error && `${p.status === 'down' ? '' : '最近一次失败：'}${p.last_error} · ${shortTime(p.last_error_at)}`].filter(Boolean).join(' · ')

export const GONE = '这个提供方已经被别人删除'

/** 编辑的内容：和接口同名，模型一行一个。密钥只写不读，另外放。 */
export interface Draft {
  name: string
  kind: string
  base_url: string
  models: string
  max_concurrency: number
  timeout_s: number
  use_proxy: boolean
  enabled: boolean
}
export const FIELD_NAMES: Record<keyof Draft, string> = {
  name: '名称', kind: '类型', base_url: '接口地址', models: '可用模型', max_concurrency: '并发上限', timeout_s: '首字超时', use_proxy: '经单位出网代理', enabled: '启用',
}

export const draftOf = (p?: AIProvider): Draft => ({
  name: p?.name ?? '', kind: p?.kind ?? 'intranet', base_url: p?.base_url ?? '', models: (p?.models ?? []).join('\n'),
  max_concurrency: p?.max_concurrency ?? 8, timeout_s: p?.timeout_s ?? 30, use_proxy: p?.use_proxy ?? false, enabled: p?.enabled ?? true,
})
/** 一行一个的输入框：去掉空行和重复的。 */
export const lines = (text: string): string[] => [...new Set(text.split('\n').map((s) => s.trim()).filter(Boolean))]
/** 整理成要比较、要提交的样子；只有公网的能经代理。 */
export const tidy = (d: Draft): Draft => ({ ...d, name: d.name.trim(), base_url: d.base_url.trim(), models: lines(d.models).join('\n'), use_proxy: d.kind === 'public' && d.use_proxy })
/** 换成接口的写法，只有传进来的几项。 */
export const bodyOf = ({ models, ...rest }: Partial<Draft>): AIProviderUpdateRequest => ({ ...rest, ...(models !== undefined && { models: lines(models) }) })

export type Problems = Partial<Record<keyof Draft | 'api_key', string>>
/** 没有填的先指出来，不用等确认完再报错；其余的由服务端查。 */
export const missing = (d: Draft): Problems =>
  Object.fromEntries((['name', 'base_url', 'models'] as const).filter((k) => !d[k]).map((k) => [k, `请填写${FIELD_NAMES[k]}`]))

/** 还有能力在用它（或去掉的模型）时，是哪几项；别的错误返回空字符串。 */
export const usedBy = (e: unknown): string =>
  e instanceof ApiError && e.code === 'ai_provider_in_use' ? `“${((e.details.features as string[] | undefined) ?? []).map((f) => FEATURES[f] ?? f).join('”“')}”` : ''

/** 没有保存成功的原因写在哪一项下面；对不上的返回空对象。 */
export function saveErrors(e: unknown): Problems {
  if (e instanceof ApiError && e.code === 'conflict') return { name: e.msg }
  if (usedBy(e)) return { models: `去掉的模型还在给${usedBy(e)}用，先在“能力路由”里换掉` }
  return fieldErrors(e, {
    'base_url.invalid': '要以 http:// 或 https:// 开头，不能带用户名、口令和参数',
    'base_url.https_required': '公网的地址要以 https:// 开头',
    'base_url.public_address': '不是内网地址；公网的服务要按“第三方公网”添加',
    'api_key.required': '地址变了，要重新填写密钥；新地址不用密钥的，勾选“清除密钥”',
    'api_key.invalid': '只能是英文字母、数字和符号，中间不能有空格',
    'use_proxy.proxy_not_set': '还没有填写出网代理，先在“公网大模型”里填',
  })
}

/** 启用公网的、停用任何一个，都要先确认；启用内网的不用。 */
export async function confirmSwitch({ name, kind, base_url }: Pick<Draft, 'name' | 'kind' | 'base_url'>, on: boolean): Promise<boolean> {
  if (!on) return confirmDanger(`停用“${name}”？`, { title: '停用提供方', detail: '用到它的能力马上改用其他模型；没有其他模型的能力变为不可用。', confirmText: '停用' })
  return kind !== 'public' || confirmDanger(`启用公网提供方“${name}”？`, {
    title: '启用公网提供方',
    detail: ['公网大模型开启、能力路由又对部门开放公网以后，这些部门的提问内容会在脱敏后发往它。', `接口地址：${base_url}`],
    confirmText: '启用',
  })
}
