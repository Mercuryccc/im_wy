/** 能力路由：模型怎么写、有哪些可以选、整份保存的内容。模型都写成“提供方 ID:模型名”，同接口的 model_id。 */
import type { AIModelRef, AIProvider, AIRoute, AIRouteUpdateRequest, DeptRef } from '@im/protocol'
import type { DeptStore } from '../org/useDepts'
import { KINDS } from './providers'

/** 备选选了它就是没有备选。 */
export const NONE = '—'

/** 带上提供方的写法：几个提供方有同名的模型时，单看名称分不出来。 */
export const fullOf = (m: AIModelRef): string => `${m.model}（${m.provider_name}）`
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

/** 提问的人能选模型的能力。客户端的总结和写作现在没有选模型的地方，勾了不起作用。 */
export const canPick = (feature?: string): boolean => feature === 'chat' || feature === 'kb'
export const NO_PICK = '现在只有对话助手和知识库问答能由提问的人选模型'

export const DRAFT_NAMES: Record<keyof RouteDraft, string> = {
  primary: '首选模型', fallback: '备选模型', selectable: '用户可选的模型', allow_public: '允许公网模型', public_scope: '开放范围', public_dept_ids: '开放的部门',
}
/** 整理成要比较、要提交的样子：看不见的几项照原来的，下次打开还在；部门只是先后不同的不算修改。 */
export function tidy(d: RouteDraft, old: RouteDraft): RouteDraft {
  const [a, b] = [d.public_dept_ids, old.public_dept_ids]
  const kept = !d.allow_public || d.public_scope === 'all' || (a.length === b.length && a.every((id) => b.includes(id)))
  return { ...d, public_scope: d.allow_public ? d.public_scope : old.public_scope, public_dept_ids: kept ? b : a }
}
/** 接口说这次会新开放什么（ai_public_confirm_required 的 details）。 */
export interface Opening {
  allow_public: boolean
  scope_all: boolean
  added_dept_ids: number[]
}

export interface ModelGroup {
  label: string
  /** full 带提供方，见 fullOf。 */
  options: Array<{ value: string; label: string; full: string }>
}
const KIND: Record<string, string> = Object.fromEntries(KINDS.map((k) => [k.key, k.label]))

/** 按提供方分组的全部模型；used 是现在用着的，列表里没有它们时（没有取到，或者别人刚加的）补上，不然只能显示成 ID。 */
export function groupsOf(providers: AIProvider[], used: Array<AIModelRef | null | undefined>): ModelGroup[] {
  const option = (m: AIModelRef): ModelGroup['options'][number] => ({ value: idOf(m), label: m.model, full: fullOf(m) })
  const groups = new Map(providers.map((p) => [p.id, {
    label: `${p.name}（${KIND[p.kind]}${p.enabled ? '' : '，已停用'}）`,
    options: p.models.map((model) => option({ provider_id: p.id, provider_name: p.name, model })),
  }]))
  for (const m of used) {
    if (!m) continue
    const group = groups.get(m.provider_id) ?? { label: `${m.provider_name}（${KIND[m.provider_kind ?? '']}）`, options: [] }
    if (!group.options.some((o) => o.value === idOf(m))) group.options.push(option(m))
    groups.set(m.provider_id, group)
  }
  return [...groups.values()]
}
export const modelsOf = (r: AIRoute): Array<AIModelRef | null | undefined> => [r.primary, r.fallback, ...r.selectable_models]

/** 部门写上级，不同上级下可以有同名的；部门树里没有的（没有取到、刚被删除）写 known 里的名称。 */
export const deptOf = (store: DeptStore, known: DeptRef[], id: number): string =>
  store.byId.value.has(id) ? store.path(id) : known.find((d) => d.id === id)?.name ?? `部门 ${id}`
/** 部门自己或者哪一级上级在 ids 里：开放给上级时，下级已经包含在内。部门树没有取到时只看自己。 */
export function within(store: DeptStore, id: number | undefined, ids: number[]): boolean {
  for (; id; id = store.byId.value.get(id)?.parent_id) if (ids.includes(id)) return true
  return false
}
/** 允许公网时对谁开放；没有选部门的是空字符串，谁也用不了。 */
export const openTo = (store: DeptStore, r: AIRoute): string =>
  r.public_scope === 'all' ? '全员' : r.public_depts.map((d) => deptOf(store, r.public_depts, d.id)).join('、')

/** 模型下面的小字：是哪个提供方的；选了也用不上的、现在不可用的（过一会儿会再试）写原因，warn 为 true。 */
export function sourceOf(m: AIModelRef, route: AIRoute, providers: AIProvider[]): { text: string; warn: boolean } {
  const p = providers.find((x) => x.id === m.provider_id)
  let why = ''
  if (p && !p.enabled) why = '已停用，用不上'
  else if (p?.kind === 'public' && !route.allow_public) why = '没有允许公网，用不上'
  else if (p?.status === 'public_off') why = '公网大模型没开，用不上'
  else if (p?.kind === 'public' && route.public_scope !== 'all' && !route.public_depts.length) why = '没有对部门开放，用不上'
  else if (p?.status === 'down') why = '现在不可用'
  return { text: `${p?.name ?? m.provider_name} · ${why || KIND[p?.kind ?? m.provider_kind ?? '']}`, warn: !!why }
}
