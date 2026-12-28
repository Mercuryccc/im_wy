/**
 * 转发：能选哪些目标、发出请求、每个目标的结果。
 * 目标是会话；选了还没有会话的联系人时，发之前先取或建单聊。
 */
import { computed } from 'vue'
import { ApiError, conversationCaps, conversationTitle, forwardError, forwardTargetError, readonlyText, uuid7 } from '@im/core'
import type { ConvForwardRequest, OrgContact } from '@im/protocol'
import { im } from '../client'
import { book, bookTick, convEntries, meId } from '../im/session'

export interface ForwardTarget {
  key: string
  name: string
  shape: 'person' | 'square' | 'file'
  convId?: number
  userId?: number
  /** 部门或岗位（联系人）。 */
  sub?: string
  /** 现在不能发到这里的原因。 */
  blocked?: string
}

/** 能当目标的会话，按最近的消息在前：不含应用会话（含 AI 对话）和已退出、已解散的群；全员禁言等不能发言的列出来但不能选。 */
export const convTargets = computed<ForwardTarget[]>(() =>
  convEntries.value.flatMap(({ kind, conv }) => {
    if (kind !== 'conv' || conv.type === 'app') return []
    const caps = conversationCaps(conv, meId.value)
    if (!caps.active) return []
    return [
      {
        key: `c${conv.id}`,
        name: conversationTitle(conv),
        shape: conv.type === 'self' ? 'file' : conv.type === 'group' ? 'square' : 'person',
        convId: conv.id,
        userId: conv.peer_user?.id,
        blocked: caps.canSend ? undefined : (readonlyText(caps.readonlyReason) ?? '这个会话不能发消息'),
      } satisfies ForwardTarget,
    ]
  }),
)

/** 联系人所在的部门：重名时靠它分清是谁。 */
const deptsOf = (u: OrgContact | undefined): string | undefined => u?.depts?.map((d) => book.dept(d.dept_id)?.name).filter(Boolean).join('、')

/** 搜索：会话按名称（单聊也认拼音、工号），再加上还没有会话的联系人。 */
export function searchTargets(keyword: string): ForwardTarget[] {
  void bookTick.value
  const k = keyword.trim().toLowerCase()
  if (!k) return convTargets.value
  const people = book.search(k, 50).filter((u) => !u.limited && !u.disabled && u.id !== meId.value)
  const hit = new Set(people.map((u) => u.id))
  const convs = convTargets.value.filter((t) => t.name.toLowerCase().includes(k) || (t.userId !== undefined && hit.has(t.userId)))
  const known = new Set(convTargets.value.map((t) => t.userId))
  return [
    ...convs.map((t) => (t.userId === undefined ? t : { ...t, sub: deptsOf(book.user(t.userId)) })),
    ...people
      .filter((u) => !known.has(u.id))
      .map((u) => ({
        key: `u${u.id}`,
        name: u.display_name,
        shape: 'person' as const,
        userId: u.id,
        sub: deptsOf(u),
      })),
  ]
}

export interface ForwardOutcome {
  /** 每个目标的结果，顺序同所选的；problem 为空就是发出去了。整个请求没成功时没有。 */
  results?: Array<{ target: ForwardTarget; problem?: string }>
  problem?: string
  /** 不能转发的消息。 */
  badIds?: string[]
}

/** 目标是联系人的先取或建单聊；建过的记着。 */
function createResolver() {
  const directs = new Map<number, number>()
  return async function resolve(t: ForwardTarget): Promise<{ target: ForwardTarget; convId?: number; problem?: string }> {
    const known = t.convId ?? directs.get(t.userId!)
    if (known) return { target: t, convId: known }
    try {
      const conv = await im.convs.direct({ user_id: t.userId! })
      directs.set(t.userId!, conv.id)
      return { target: t, convId: conv.id }
    } catch (e) {
      return { target: t, problem: e instanceof ApiError ? e.msg || '无法发起单聊' : '网络连接失败，没有发出去' }
    }
  }
}

/** 转发一份会话总结（ai.md「POST /api/v1/ai/forward」）：要么全部写入，要么一个都没写。没得到结果时重试，每个会话仍用同一个消息 ID。 */
export function createSummaryForward(taskId: string) {
  const resolve = createResolver()
  const msgIds = new Map<number, string>()
  return async function send(_msgIds: string[], targets: ForwardTarget[]): Promise<ForwardOutcome> {
    const list = await Promise.all(targets.map(resolve))
    const ids = list.flatMap((t) => (t.convId ? [t.convId] : []))
    if (!ids.length) return { results: list }
    for (const id of ids) if (!msgIds.has(id)) msgIds.set(id, uuid7())
    try {
      await im.ai.forward({ task_id: taskId, targets: ids.map((id) => ({ conv_id: id, msg_id: msgIds.get(id)! })) })
      return { results: list.map(({ target, problem }) => ({ target, problem })) }
    } catch (e) {
      return { problem: forwardError(e).problem }
    }
  }
}

/**
 * 一次转发。没有得到结果（断网、服务端出错）时再点一次用同一个请求 ID，服务端不会重复写；
 * 得到结果后重试没发出去的目标，或者改了内容，是一次新的请求，换新的 ID。
 */
export function createForward(convId: number, mode: ConvForwardRequest['mode']) {
  let last: { id: string; key: string } | undefined
  const resolve = createResolver()

  return async function send(msgIds: string[], targets: ForwardTarget[]): Promise<ForwardOutcome> {
    const list = await Promise.all(targets.map(resolve))
    const ids = list.flatMap((t) => (t.convId ? [t.convId] : []))
    if (!ids.length) return { results: list }
    const key = JSON.stringify([msgIds, ids])
    if (last?.key !== key) last = { id: uuid7(), key }
    try {
      const res = await im.convs.forward(convId, { id: last.id, msg_ids: msgIds, mode, target_conv_ids: ids })
      last = undefined
      const errs = new Map(res.items.map((it) => [it.conv_id, it.err]))
      return {
        results: list.map(({ target, convId: id, problem }) => {
          const err = id ? errs.get(id) : undefined
          return { target, problem: err ? forwardTargetError(err) : problem }
        }),
      }
    } catch (e) {
      const { problem, msgIds: badIds } = forwardError(e)
      return { problem, badIds }
    }
  }
}
