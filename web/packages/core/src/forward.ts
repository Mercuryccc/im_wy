/** 转发（convs.md「POST /convs/{conv_id}/forward」）：哪些消息能转发、怎么转发，以及没转发成功时的说法。 */
import { ApiError } from './rest'
import { messageFile } from './media'
import { readonlyText } from './present'
import type { StoredMessage } from './store-adapter'

/** any：逐条、合并都行；merged：只能合并（应用、机器人发的，换成转发人发出会丢掉来源）；none：不能转发。 */
export type ForwardWay = 'any' | 'merged' | 'none'

export function forwardWay(msg: Pick<StoredMessage, 'kind' | 'content' | 'sender_kind' | 'recalled' | 'local' | 'seq' | 'ai'>): ForwardWay {
  if (msg.sender_kind === 'system' || msg.recalled || msg.local || msg.seq === undefined) return 'none'
  switch (msg.kind) {
    case 'text':
    case 'chat_record':
      return 'any'
    case 'image':
    case 'file':
    case 'sticker':
      // 降级期间发的文件还没补传
      return messageFile(msg.kind, msg.content)?.id ? 'any' : 'none'
    case 'markdown':
      return msg.ai === undefined ? 'merged' : 'any'
    case 'link':
    case 'card':
      return 'merged'
    default:
      return 'none'
  }
}

/** 某个目标没转发成功的原因（错误码同 msg.send）。 */
export function forwardTargetError(err: { code: string; msg?: string }): string {
  switch (err.code) {
    case 'not_member':
    case 'not_found':
      return '你已不在这个会话里'
    case 'conv_muted':
    case 'peer_disabled':
      return readonlyText(err.code)!
    case 'forbidden':
      return '不能转发到这个会话'
    default:
      return err.msg || '没有发出去'
  }
}

/** 整个请求没成功：给用户看的原因；有不能转发的消息时带上它们的 ID（这时一条都没有发出）。 */
export function forwardError(e: unknown): { problem: string; msgIds: string[] } {
  if (!(e instanceof ApiError)) return { problem: '网络连接失败，请重试；已经发出去的不会重复发', msgIds: [] }
  const ids = e.details.msg_ids
  if ((e.code === 'invalid_request' || e.code === 'not_found') && Array.isArray(ids) && ids.length) {
    return { problem: `有 ${ids.length} 条消息不能转发，一条都没有发出`, msgIds: ids.map(String) }
  }
  if ((e.details.fields as Record<string, string> | undefined)?.msg_ids === 'too_large') return { problem: '内容太多，请分几次转发', msgIds: [] }
  if (e.code === 'rate_limited') {
    const wait = Number(e.details.retry_after)
    return { problem: wait > 0 ? `转发太频繁，请 ${Math.ceil(wait)} 秒后再试` : '转发太频繁，请稍后再试', msgIds: [] }
  }
  if (e.status >= 500) return { problem: '没有转发成功，请重试；已经发出去的不会重复发', msgIds: [] }
  return { problem: e.msg || '没有转发成功，请重试', msgIds: [] }
}
