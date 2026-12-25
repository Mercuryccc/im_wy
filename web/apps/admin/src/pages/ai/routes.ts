/** 能力路由：模型怎么写、有哪些可以选、整份保存的内容。模型都写成“提供方 ID:模型名”，同接口的 model_id。 */
import type { AIModelRef, AIProvider, AIRoute, AIRouteUpdateRequest } from '@im/protocol'
import { KINDS } from './providers'

/** 备选选了它就是没有备选。 */
export const NONE = '—'

export const idOf = (m: AIModelRef): string => `${m.provider_id}:${m.model}`
const refOf = (id: string): AIModelRef => ({ provider_id: Number(id.split(':')[0]), model: id.slice(id.indexOf(':') + 1) })

/** 一项能力的设置。 */
export interface RouteDraft {
  primary: string
  fallback: string
  selectable: string[]
  allow_public: boolean
  public_scope: string
  public_dept_ids: number[]
}
export const draftOf = (r: AIRoute): RouteDraft => ({
  primary: r.primary ? idOf(r.primary) : '', fallback: r.fallback ? idOf(r.fallback) : NONE, selectable: r.selectable_models.map(idOf),
  allow_public: r.allow_public, public_scope: r.public_scope, public_dept_ids: r.public_depts.map((d) => d.id),
})
/** 接口整份替换，每一项都要带。 */
export const bodyOf = ({ primary, fallback, selectable, ...rest }: RouteDraft): AIRouteUpdateRequest => ({
  ...rest, primary: refOf(primary), fallback: fallback === NONE ? undefined : refOf(fallback), selectable_models: selectable.map(refOf),
})

export interface ModelGroup {
  label: string
  options: Array<{ value: string; label: string }>
}
const KIND: Record<string, string> = Object.fromEntries(KINDS.map((k) => [k.key, k.label]))

/** 按提供方分组的全部模型；used 是现在用着的，列表里没有它们时（提供方没有取到）补在最后，不然只能显示成 ID。 */
export function groupsOf(providers: AIProvider[], used: AIModelRef[]): ModelGroup[] {
  const groups = providers.map((p) => ({
    label: `${p.name}（${KIND[p.kind]}${p.enabled ? '' : '，已停用'}）`,
    options: p.models.map((model) => ({ value: idOf({ provider_id: p.id, model }), label: model })),
  }))
  const rest = new Map(used.map((m) => [idOf(m), { value: idOf(m), label: m.model }]))
  for (const o of groups.flatMap((g) => g.options)) rest.delete(o.value)
  return rest.size ? [...groups, { label: '其他', options: [...rest.values()] }] : groups
}

/** 模型下面的小字：是哪个提供方的；选了也用不上的写原因，warn 为 true。 */
export function sourceOf(m: AIModelRef, route: AIRoute, providers: AIProvider[]): { text: string; warn: boolean } {
  const p = providers.find((x) => x.id === m.provider_id)
  let why = ''
  if (p && !p.enabled) why = '已停用，用不上'
  else if (p?.kind === 'public' && !route.allow_public) why = '没有允许公网，用不上'
  else if (p?.status === 'public_off') why = '公网大模型没开，用不上'
  return { text: `${p?.name ?? m.provider_name} · ${why || KIND[p?.kind ?? m.provider_kind ?? '']}`, warn: !!why }
}
