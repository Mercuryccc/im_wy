/**
 * 应用、机器人消息（messages.md「markdown」「link」「card」）的显示数据。
 * 内容来自外部系统：字段缺了、类型不对时不报错；网址不是 http、https 的不给出，界面上就没有这个链接。
 */
import type { CardContent, LinkContent, MarkdownContent } from '@im/protocol'
import { webHref } from './markdown'

export type CardTone = 'ok' | 'warn' | 'bad' | 'info' | 'neu'

export type AppView =
  | { kind: 'markdown'; text: string }
  | { kind: 'link'; title: string; desc: string; href?: string; imageId?: number }
  | {
      kind: 'card'
      title: string
      status?: { text: string; tone: CardTone }
      fields: Array<{ label: string; value: string }>
      buttons: Array<{ text: string; href: string }>
    }

/** 卡片最多几个按钮。 */
const MAX_BUTTONS = 3
const TONES: CardTone[] = ['ok', 'warn', 'bad', 'info']

const str = (v: unknown): string => (typeof v === 'string' ? v : '')
const list = <T>(v: T[] | undefined): T[] => (Array.isArray(v) ? v.filter((x) => x && typeof x === 'object') : [])

/** 不是这三种消息时为 undefined。 */
export function appView(kind: string, content: unknown): AppView | undefined {
  if (!content || typeof content !== 'object') return undefined
  if (kind === 'markdown') return { kind, text: str((content as MarkdownContent).text) }
  if (kind === 'link') {
    const c = content as LinkContent
    const href = webHref(str(c.url))
    return { kind, title: str(c.title) || (href ?? '链接'), desc: str(c.desc), href, imageId: c.image?.id || undefined }
  }
  if (kind !== 'card') return undefined
  const c = content as CardContent
  const status = str(c.status?.text)
  return {
    kind,
    title: str(c.title) || '卡片',
    status: status ? { text: status, tone: TONES.find((t) => t === c.status?.tone) ?? 'neu' } : undefined,
    fields: list(c.fields).map((f) => ({ label: str(f.label), value: str(f.value) })),
    buttons: list(c.buttons).flatMap((b) => {
      const href = webHref(str(b.url))
      return href ? [{ text: str(b.text) || '查看详情', href }] : []
    }).slice(0, MAX_BUTTONS),
  }
}

/** “复制”得到的文字：Markdown 是原文，链接是标题加网址，卡片一行一个字段。 */
export function appCopyText(view: AppView): string {
  if (view.kind === 'markdown') return view.text
  if (view.kind === 'link') return [view.title, view.href].filter(Boolean).join('\n')
  const title = view.status ? `【${view.status.text}】${view.title}` : view.title
  return [title, ...view.fields.map((f) => `${f.label}：${f.value}`)].join('\n')
}
