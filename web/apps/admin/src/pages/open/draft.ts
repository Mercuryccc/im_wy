/** 应用的编辑内容：和接口的字段同名，多行的地址用一段文字，人和群带着名称。 */
import type { DeptRef, OpenApp, OpenAppCreateRequest, OpenGroupRef, UserRef } from '@im/protocol'
import { ApiError } from '@im/core'
import { fieldErrors } from '../../api/http'
import { failResult } from '../../components/common'
import { isIpRange, splitIps } from '../org/loginPolicy'
import type { DeptStore } from '../org/useDepts'
import { SCOPES } from './apps'

export interface Draft {
  name: string
  contact: string
  desc: string
  scopes: string[]
  group_ids: OpenGroupRef[]
  visible_scope: { all: boolean; dept_ids: number[]; users: UserRef[] }
  ip_allowlist: string
  sso_protocol: string
  oidc_public_client: boolean
  redirect_uris: string
  logout_url: string
  home_url: string
}

/** 每一项在页面上的名称。 */
export const FIELD_NAMES: Record<keyof Draft, string> = {
  name: '名称', contact: '对接方', desc: '说明', scopes: '允许它做什么', group_ids: '可发消息的群', visible_scope: '对谁可见', ip_allowlist: 'IP 白名单',
  sso_protocol: '登录协议', oidc_public_client: '没有后端', redirect_uris: '登录回跳地址', logout_url: '退出通知地址', home_url: '工作台首页',
}

/** 已经删除的部门和人接口还给名称，照样留着：不影响改别的设置。 */
export const draftOf = (a?: OpenApp): Draft => ({
  name: a?.name ?? '', contact: a?.contact ?? '', desc: a?.desc ?? '',
  scopes: ordered(a?.scopes ?? []),
  group_ids: (a?.groups ?? []).map(({ id, name }) => ({ id, name })),
  visible_scope: { all: a?.visible_scope.all ?? false, dept_ids: (a?.visible_scope.depts ?? []).map((d) => d.id), users: [...(a?.visible_scope.users ?? [])] },
  ip_allowlist: (a?.ip_allowlist ?? []).join('\n'),
  sso_protocol: a?.sso_protocol ?? '', oidc_public_client: a?.oidc_public_client ?? false,
  redirect_uris: (a?.redirect_uris ?? []).join('\n'), logout_url: a?.logout_url ?? '', home_url: a?.home_url ?? '',
})
/** 部门名称：部门树没有取到时也能显示。 */
export const knownDepts = (a?: OpenApp): DeptRef[] => a?.visible_scope.depts ?? []

/** 勾选的先后不算修改。 */
const ordered = (scopes: string[]): string[] => SCOPES.map((s) => s.key as string).filter((k) => scopes.includes(k))
/** 一行一个；地址里可以有逗号、分号，只按空白分开。 */
const lines = (text: string): string[] => [...new Set(text.split(/\s+/).filter(Boolean))]

export const hasSSO = (d: Draft): boolean => d.scopes.includes('sso:login')
/** 除了单点登录，其他几项都由对方的服务端来调，要限定来源 IP。 */
export const hasServer = (d: Draft): boolean => d.scopes.some((s) => s !== 'sso:login')

/**
 * 整理成要比较、要提交的样子：去掉空行，没有勾选的能力不带它的设置。不要写回表单：藏起来的协议、群、部门和人，重新勾选时要接着用。
 * 回跳、退出、首页地址没有勾选也提交，服务端允许留着。
 */
export function tidy(d: Draft): Draft {
  const { all, dept_ids, users } = d.visible_scope
  const protocol = hasSSO(d) ? d.sso_protocol : ''
  return {
    ...d, name: d.name.trim(), contact: d.contact.trim(), desc: d.desc.trim(), scopes: ordered(d.scopes),
    group_ids: d.scopes.includes('msg:send') ? d.group_ids : [],
    visible_scope: all ? { all, dept_ids: [], users: [] } : { all, dept_ids, users },
    ip_allowlist: splitIps(d.ip_allowlist).join('\n'),
    sso_protocol: protocol, oidc_public_client: protocol === 'oidc' && d.oidc_public_client,
    redirect_uris: lines(d.redirect_uris).join('\n'), logout_url: d.logout_url.trim(), home_url: d.home_url.trim(),
  }
}

/** 换成接口的写法，只有传进来的几项。 */
export function bodyOf(patch: Partial<Draft>): Partial<OpenAppCreateRequest> {
  const { group_ids, visible_scope, ip_allowlist, redirect_uris, ...rest } = patch
  return {
    ...rest,
    ...(group_ids && { group_ids: group_ids.map((g) => g.id) }),
    ...(visible_scope && { visible_scope: { all: visible_scope.all, dept_ids: visible_scope.dept_ids, user_ids: visible_scope.users.map((u) => u.id) } }),
    ...(ip_allowlist !== undefined && { ip_allowlist: lines(ip_allowlist) }),
    ...(redirect_uris !== undefined && { redirect_uris: lines(redirect_uris) }),
  }
}

export type Problems = Partial<Record<keyof Draft, string>>
const HTTPS = '要以 https:// 开头，不能带 #'
const REDIRECT = '每行一个以 https:// 开头的地址，不能带 #；CAS 的也不能带 ? 和后面的参数'
const IPS_MAX = 50

/** 提交前先查没有填的和明显写错的；没有问题返回空对象。 */
export function problems(d: Draft): Problems {
  const { all, dept_ids, users } = d.visible_scope
  const ips = splitIps(d.ip_allowlist)
  const wrong = ips.filter((v) => !isIpRange(v))
  const urls = lines(d.redirect_uris)
  const bad = (u: string): boolean => !/^https:\/\/[^#]+$/.test(u) || (d.sso_protocol === 'cas' && u.includes('?'))
  const one = (u: string): string | undefined => (u.trim() && !/^https:\/\/[^#\s]+$/.test(u.trim()) ? HTTPS : undefined)
  const found: Problems = {
    name: d.name.trim() ? undefined : '请填写名称',
    scopes: d.scopes.length ? undefined : '至少选一项',
    visible_scope: all || dept_ids.length || users.length || !d.scopes.some((s) => s !== 'file:upload') ? undefined : '请选择部门或人员',
    ip_allowlist: wrong.length ? `“${wrong[0]}”不是 IP 地址或 IP 段` : ips.length > IPS_MAX ? `最多 ${IPS_MAX} 条，现在有 ${ips.length} 条` : !ips.length && hasServer(d) ? '调用开放接口的应用必须限定来源 IP' : undefined,
    redirect_uris: !urls.length && hasSSO(d) ? '单点登录的应用必须填' : urls.some(bad) ? REDIRECT : undefined,
    logout_url: one(d.logout_url), home_url: one(d.home_url),
  }
  return Object.fromEntries(Object.entries(found).filter(([, v]) => v))
}

const DEPT_GONE = '有部门已经不存在了，请重新选'

/** 接口返回的错误对应到哪一项；对不上的返回空对象。 */
function saveErrors(e: unknown): Problems {
  if (e instanceof ApiError && e.code === 'conflict') return { name: e.msg }
  const {
    'visible_scope.dept_ids': depts, 'visible_scope.user_ids': users, ...rest
  } = fieldErrors(e, {
    'visible_scope.dept_ids.not_found': DEPT_GONE, 'visible_scope.user_ids.not_found': '有的人已经不存在了，请重新选', 'group_ids.not_found': '有的群已经解散，请去掉',
    'redirect_uris.invalid': REDIRECT, 'redirect_uris.too_many': '最多 10 个', 'logout_url.invalid': HTTPS, 'home_url.invalid': HTTPS,
  })
  const visible = depts ?? users
  return { ...rest, ...(visible && { visible_scope: visible }) }
}

/** 单点登录的几项显不显示：去掉了单点登录、但地址写得不对时也显示，不然没法改。 */
export const showsSSO = (d: Draft, errors: Problems): boolean => hasSSO(d) || !!(errors.redirect_uris || errors.logout_url || errors.home_url)

/**
 * 选的部门刚被别人删了：重新取部门树，从 range 里去掉它，返回写明是哪一个的说明；原来就选着的（kept）服务端允许留。
 * 没有取到、或都还在时不动，返回空字符串。
 */
export async function dropGone(range: { dept_ids: number[] }, kept: number[], store: DeptStore): Promise<string> {
  const names = new Map(range.dept_ids.map((id) => [id, store.path(id)]))
  await store.load()
  const gone = [...names.keys()].filter((id) => !kept.includes(id) && !store.byId.value.has(id))
  if (store.error.value || !gone.length) return ''
  range.dept_ids = range.dept_ids.filter((id) => !gone.includes(id))
  return `“${gone.map((id) => names.get(id)).join('”“')}”已被删除，请重新选`
}

/** 没有保存成功：返回写在各项下面的说明；对不上哪一项、或那一项现在没有显示的，用提示条说。kept 是原来就选着的部门。 */
export async function explain(e: unknown, d: Draft, store: DeptStore, kept: number[] = []): Promise<Problems> {
  const errors = saveErrors(e)
  if (errors.visible_scope === DEPT_GONE) errors.visible_scope = (await dropGone(d.visible_scope, kept, store)) || DEPT_GONE
  const hidden: Partial<Record<keyof Draft, boolean>> = { group_ids: !d.scopes.includes('msg:send'), sso_protocol: !showsSSO(d, errors), oidc_public_client: !showsSSO(d, errors) }
  const unseen = (Object.keys(errors) as Array<keyof Draft>).filter((k) => hidden[k] || !(k in FIELD_NAMES))
  if (unseen.length) failResult(`没有保存：${unseen.map((k) => `${FIELD_NAMES[k] ?? k}${errors[k]}`).join('；')}`)
  else if (!Object.keys(errors).length) failResult(e)
  return errors
}
