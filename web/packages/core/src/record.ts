/**
 * 聊天记录消息（messages.md「chat_record」）的显示数据：标题、气泡里的前几条、点开后的全部条目。
 * 条目是转发时的快照：姓名用 sender_name，不按通讯录重新取；嵌套的聊天记录只有标题，不能再点开。
 */
import type { AISource, ChatRecordContent, ChatRecordItem } from '@im/protocol'
import { appView, type AppView } from './app-content'
import { messageFile, type MessageFile } from './media'
import { UNKNOWN_USER_NAME, messageSummary, splitText, type TextSegment } from './present'

/** 气泡里先显示几条“姓名：摘要”。 */
export const RECORD_PREVIEW_LINES = 4

export interface RecordEntry {
  senderKind: string
  senderName: string
  /** 原消息的发送时间（毫秒）；取不到时为 0。 */
  sentAt: number
  /** 文字的正文，按链接切好；其他类型为空。 */
  segments: TextSegment[]
  /** Markdown（含 AI 回答）、链接、卡片。 */
  app?: AppView
  /** 不能直接显示内容的（嵌套的聊天记录、不认识的类型）显示摘要。 */
  summary: string
  /** 图片、文件、表情。 */
  file?: MessageFile
  /** AI 的回答：要带“由 AI 生成，仅供参考”。 */
  ai: boolean
  /** 问文件库的回答：出处。 */
  sources?: AISource[]
}

export interface RecordView {
  title: string
  /** 前几条的“姓名：摘要”。 */
  lines: string[]
  total: number
}

function itemsOf(content: unknown): ChatRecordItem[] {
  const items = (content as ChatRecordContent | undefined)?.items
  return Array.isArray(items) ? items : []
}

function nameOf(item: ChatRecordItem): string {
  return item.sender_name || UNKNOWN_USER_NAME
}

/** 气泡里的样子；不是聊天记录时为 undefined。 */
export function recordView(kind: string, content: unknown): RecordView | undefined {
  if (kind !== 'chat_record') return undefined
  const items = itemsOf(content)
  return {
    title: (content as ChatRecordContent | undefined)?.title || '聊天记录',
    lines: items.slice(0, RECORD_PREVIEW_LINES).map((it) => `${nameOf(it)}：${messageSummary(it)}`),
    total: items.length,
  }
}

/** 点开后的全部条目，顺序照服务端给的。 */
export function recordEntries(content: unknown): RecordEntry[] {
  return itemsOf(content).map((it) => {
    const text = it.kind === 'text' ? String((it.content as { text?: unknown } | undefined)?.text ?? '') : ''
    const file = messageFile(it.kind, it.content)
    const app = appView(it.kind, it.content)
    return {
      senderKind: it.sender_kind,
      senderName: nameOf(it),
      sentAt: Date.parse(it.sent_at) || 0,
      segments: text ? splitText(text) : [],
      summary: text || file || app ? '' : messageSummary(it),
      ...(file ? { file } : {}),
      ...(app ? { app } : {}),
      ai: it.ai !== undefined,
      ...(it.ai?.sources?.length ? { sources: it.ai.sources } : {}),
    }
  })
}
