/** 文件库表格的一行：目录内容、最近使用、共享给我、搜索结果都先换成它再画。 */
import {
  countText,
  dayLabel,
  fileBadge,
  formatClock,
  formatFileSize,
  kbView,
  plainName,
  splitHighlight,
  type HighlightPart,
} from '@im/core'
import type { SearchFileHit, SpaceEntry, SpaceRecentItem, SpaceSharedItem } from '@im/protocol'

export interface FileRow {
  key: string
  spaceId: number
  entryId: number
  dir: boolean
  name: string
  /** 搜索命中的文件名和正文片段。 */
  parts?: HighlightPart[]
  snippet?: HighlightPart[]
  badge: { cls: string; label: string }
  /** 已共享给几个人（只有自己个人空间的文件夹有）。 */
  shares: number
  byId: number
  by: string
  at: string
  size: string
  /** 最后一列：知识库状态带颜色，其余是文字。 */
  last: { text: string; tone?: string }
  entry?: SpaceEntry
}

const NONE = '—'

/** 今天 10:05 / 昨天 18:30 / 12 月 12 日。 */
export function fileTime(iso: string | undefined): string {
  const ms = iso ? Date.parse(iso) : NaN
  if (Number.isNaN(ms)) return NONE
  const day = dayLabel(ms)
  return day === '今天' || day === '昨天' ? `${day} ${formatClock(ms)}` : day
}

/** 回收站里离彻底删除还有多久：不足一天的按“不到 1 天”。 */
export function daysLeft(iso: string, now = Date.now()): string {
  const days = Math.floor((Date.parse(iso) - now) / 86_400_000)
  return days >= 1 ? `${days} 天后` : '不到 1 天'
}

function badgeOf(name: string, mime?: string): FileRow['badge'] {
  const { cls, label } = fileBadge(name, mime)
  return { cls: cls || 'oth', label }
}

export function entryRow(e: SpaceEntry): FileRow {
  const dir = e.kind === 'dir'
  const kb = kbView(e.kb_status)
  return {
    key: `e${e.id}`,
    spaceId: e.space_id,
    entryId: e.id,
    dir,
    name: plainName(e.name),
    badge: badgeOf(e.name, e.file?.mime),
    shares: e.share_count ?? 0,
    byId: e.updated_by.id,
    by: e.updated_by.display_name,
    at: fileTime(e.updated_at),
    size: dir ? NONE : formatFileSize(e.file?.size ?? 0) || '0 B',
    last: dir ? { text: countText(e.dir_count, e.file_count) } : (kb ?? { text: NONE }),
    entry: e,
  }
}

export function recentRow(item: SpaceRecentItem): FileRow {
  return { ...entryRow(item.entry), last: { text: item.space_name } }
}

export function sharedRow(item: SpaceSharedItem): FileRow {
  return {
    ...entryRow(item.entry),
    byId: item.owner.id,
    by: item.owner.display_name,
    at: fileTime(item.shared_at),
    size: item.perm === 'edit' ? '可编辑' : '只能查看',
  }
}

/** 搜索结果：修改人只有 ID，姓名从通讯录取；位置写“空间 / 目录”。 */
export function hitRow(hit: SearchFileHit, nameOf: (id: number) => string | undefined, spaceName: (id: number) => string | undefined): FileRow {
  const name = plainName(hit.file.name ?? '文件')
  const content = hit.content_highlights?.[0]
  return {
    key: `h${hit.space_id}-${hit.entry_id}`,
    spaceId: hit.space_id ?? 0,
    entryId: hit.entry_id ?? 0,
    dir: false,
    name,
    parts: splitHighlight(plainName(hit.name_highlight || name)),
    snippet: content ? splitHighlight(content) : undefined,
    badge: badgeOf(name, hit.file.mime),
    shares: 0,
    byId: hit.modified_by ?? 0,
    by: nameOf(hit.modified_by ?? 0) ?? '某同事',
    at: fileTime(hit.modified_at),
    size: formatFileSize(hit.file.size ?? 0) || '0 B',
    last: { text: [spaceName(hit.space_id ?? 0) ?? '共享给我', ...(hit.path ?? '').split('/').map((p) => p.trim())].filter(Boolean).join(' / ') },
  }
}

/** 面包屑：层级太多时中间的收成一个“…”，只留最后两级。 */
export function crumbs<T>(path: T[]): { hidden: T[]; shown: T[] } {
  return path.length > 3 ? { hidden: path.slice(0, -2), shown: path.slice(-2) } : { hidden: [], shown: path }
}
