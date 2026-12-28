/**
 * 收到 system 消息后，会话资料跟着怎么变（docs/api/http/convs.md「系统事件」）。
 * 直接用事件里的字段算，不为此重取会话：改一次群名、开关一次禁言，全群的终端会同时收到。
 */
import type { SystemContent } from '@im/protocol'
import { UNKNOWN_USER_NAME } from './present'
import type { StoredConversation, StoredMessage } from './store-adapter'

/** 事件会改到的资料。会话对象比已经用过的事件还旧时，这些以本机的为准。 */
export const PROFILE_FIELDS = ['name', 'owner_id', 'member_count', 'notice', 'mute_all', 'role', 'status', 'joined_seq', 'left_seq', 'readonly_reason'] as const

/** 群里有谁、各是什么角色变了：本机存的成员名单要重新取。 */
export const MEMBER_EVENTS: ReadonlySet<string | undefined> = new Set(['members_added', 'member_removed', 'member_left', 'owner_transferred', 'admins_added', 'admins_removed'])

/** 返回有变化的字段；和会话资料无关的事件（撤回、建群等）返回 undefined。 */
export function systemEventPatch(conv: StoredConversation, msg: StoredMessage, myId: number, nameOf?: (id: number) => string | undefined): Partial<StoredConversation> | undefined {
  const c = msg.content as SystemContent | undefined
  const users = c?.user_ids ?? []
  const me = users.includes(myId)
  const patch: Partial<StoredConversation> = {}
  const count = (by: number) => conv.member_count !== undefined && (patch.member_count = Math.max(0, conv.member_count + by))
  const leave = (status: string) => Object.assign(patch, { status, left_seq: msg.seq })
  switch (c?.event) {
    case 'group_renamed':
      patch.name = c.name
      break
    case 'group_notice':
      patch.notice = c.text ? { text: c.text, updated_by: { id: c.actor_id ?? 0, display_name: nameOf?.(c.actor_id ?? 0) ?? UNKNOWN_USER_NAME }, updated_at: msg.created_at } : undefined
      break
    case 'group_mute_all':
      patch.mute_all = c.mute_all || undefined
      break
    case 'members_added':
      count(users.length)
      // 加入之前的看不到，从这条事件起（convs.md「可见范围」）。重取会话可能取不到，不能等它：清理缓存时按这个留下以前的
      if (me) patch.joined_seq = Math.max(conv.joined_seq ?? 0, msg.seq! - 1)
      if (me && conv.status && conv.status !== 'active') Object.assign(patch, { status: 'active', role: 'member', left_seq: undefined })
      break
    case 'member_removed':
      count(-users.length)
      if (me) Object.assign(leave('removed'), { role: 'member' })
      break
    case 'member_left':
      count(-1)
      if (c.actor_id === myId) Object.assign(leave('left'), { role: 'member' })
      break
    case 'owner_transferred':
      patch.owner_id = users[0]
      if (me) patch.role = 'owner'
      else if (conv.role === 'owner') patch.role = 'member'
      break
    case 'admins_added':
      if (me) patch.role = 'admin'
      break
    case 'admins_removed':
      if (me) patch.role = 'member'
      break
    case 'group_dissolved':
      leave('dissolved')
      break
    default:
      return undefined
  }
  // 不能发言的原因跟着状态、全员禁言和角色变
  const now = { ...conv, ...patch }
  const manager = now.role === 'owner' || now.role === 'admin'
  patch.readonly_reason = now.status && now.status !== 'active' ? now.status : now.mute_all && !manager ? 'conv_muted' : undefined
  return patch
}
