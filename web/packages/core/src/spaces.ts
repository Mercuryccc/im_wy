/**
 * 文件库的显示和判断规则（docs/api/http/spaces.md），浏览器端与桌面端共用，不依赖界面框架。
 */
import type { Space, SpaceEntry } from '@im/protocol'
import { ApiError } from './rest'

/** 我在一个目录里能做什么；perm 是空间权限（admin、readwrite、readonly）或共享权限（view、edit）。 */
export interface SpaceCaps {
  /** 上传、新建目录、重命名、移动、删除、恢复旧版本。 */
  write: boolean
  /** 看回收站、从回收站恢复（被共享的人看不到主人的回收站）。 */
  trash: boolean
  /** 彻底删除、清空回收站；部门空间、群空间里设置只读成员。 */
  manage: boolean
}

/** 不认识的权限按只读处理。 */
export function spaceCaps(perm: string | undefined): SpaceCaps {
  const own = perm === 'admin' || perm === 'readwrite'
  return { write: own || perm === 'edit', trash: own, manage: perm === 'admin' }
}

const GB = 1024 ** 3
const MB = 1024 ** 2

function amount(bytes: number, unit: number): string {
  const n = bytes / unit
  // 不满 10 的保留一位小数；有内容但不到 0.1 的显示 0.1，免得看起来是空的
  const text = n >= 10 || Number.isInteger(n) ? String(Math.round(n)) : Math.max(0.1, n).toFixed(1).replace(/\.0$/, '')
  return n === 0 ? '0' : text
}

/** 容量：“46 / 200 GB” 和已用百分比；用上限的单位。 */
export function quotaView(used: number, quota: number): { text: string; percent: number; tone: '' | 's-warn' | 's-bad' } {
  const unit = quota >= GB ? GB : MB
  const ratio = quota > 0 ? used / quota : used > 0 ? 1 : 0
  // 没满时不显示 100%，用了一点时不显示 0%
  const percent = ratio >= 1 ? 100 : ratio === 0 ? 0 : Math.min(99, Math.max(1, Math.round(ratio * 100)))
  return {
    text: `${amount(used, unit)} / ${amount(quota, unit)} ${unit === GB ? 'GB' : 'MB'}`,
    percent,
    tone: ratio >= 1 ? 's-bad' : ratio >= 0.9 ? 's-warn' : '',
  }
}

/** 空间名称：本人的个人空间显示为“我的文件”。 */
export function spaceTitle(space: Pick<Space, 'kind' | 'name' | 'owner'>, meId: number): string {
  return space.kind === 'personal' && space.owner?.id === meId ? '我的文件' : space.name
}

/** 左栏空间名下面的一行。 */
export function spaceHint(space: Space): string {
  if (space.state === 'group_dissolved') return '群已解散 · 只能浏览和下载'
  const people = `${space.member_count} 人`
  if (space.kind === 'group') return `${people} · ${quotaView(space.used_bytes, space.quota_bytes).text}`
  return `${people} · ${spaceCaps(space.my_perm).write ? '可上传和编辑' : '只能浏览和下载'}`
}

/** 页头空间名下面的说明。 */
export function spaceNote(space: Space): string {
  if (space.state === 'group_dissolved') return '群已解散，你可以浏览和下载，不能修改'
  if (space.kind === 'personal') return '只有你能看到；文件夹可以共享给指定的人'
  const who = space.kind === 'group' ? '群成员' : '部门成员'
  const others = space.kind === 'group' ? '群外的人不可见' : '其他部门不可见'
  return spaceCaps(space.my_perm).write ? `${who}可上传和编辑 · ${others}` : '你是只读成员，可以浏览和下载，不能修改'
}

/** AI 知识库状态；没开知识库或还没排进队列时没有状态。 */
export function kbView(status: string | undefined): { text: string; tone: string } | undefined {
  switch (status) {
    case 'pending':
      return { text: '解析中', tone: 's-info' }
    case 'done':
      return { text: '已入库', tone: 's-ok' }
    case 'failed':
      return { text: '入库失败', tone: 's-bad' }
    case 'skipped':
      return { text: '不入库', tone: 's-neu' }
    default:
      return undefined
  }
}

/** “3 个文件夹 · 8 个文件”；都没有时为“空文件夹”。 */
export function countText(dirs = 0, files = 0): string {
  const parts = [dirs ? `${dirs} 个文件夹` : '', files ? `${files} 个文件` : ''].filter(Boolean)
  return parts.join(' · ') || '空文件夹'
}

export const SPACE_NAME_MAX = 128

/** 名称规则（spaces.md「名称规则」）；没问题时返回 undefined。 */
export function spaceNameProblem(raw: string): string | undefined {
  const name = raw.trim()
  if (!name) return '请输入名称'
  if ([...name].length > SPACE_NAME_MAX) return `名称最多 ${SPACE_NAME_MAX} 个字`
  if (name === '.' || name === '..') return '不能用这个名称'
  // eslint-disable-next-line no-control-regex -- 名称里不能有控制字符，这里就是要匹配它们
  if (/[/\\:*?"<>|\u0000-\u001f\u007f]/.test(name)) return '名称不能包含 / \\ : * ? " < > |'
  return undefined
}

/** 改文件名时先选中扩展名之前的部分；文件夹和没有扩展名的选中全部。 */
export function stemLength(entry: Pick<SpaceEntry, 'kind' | 'name'>): number {
  const dot = entry.name.lastIndexOf('.')
  return entry.kind === 'file' && dot > 0 ? dot : entry.name.length
}

export type PreviewKind = 'image' | 'pdf' | 'office' | 'text' | 'none'

const PREVIEW_EXT: Array<[PreviewKind, string]> = [
  ['image', 'jpg jpeg png gif webp bmp'],
  ['pdf', 'pdf'],
  ['office', 'doc docx xls xlsx ppt pptx wps et dps'],
  ['text', 'txt log md csv json xml yaml yml ini conf sql sh bat ps1 py go java js ts c h cpp cs'],
]

/** 按扩展名判断能不能在线预览，只用来决定显示哪个入口；能不能真的打开以预览状态接口为准。 */
export function previewKind(name: string): PreviewKind {
  const ext = /\.([^.]+)$/.exec(name)?.[1]?.toLowerCase()
  return PREVIEW_EXT.find(([, list]) => !!ext && list.split(' ').includes(ext))?.[0] ?? 'none'
}

export type AppLink = { kind: 'space'; spaceId: number; entryId: number } | { kind: 'notice'; noticeId: number }

/** 识别本服务器的文件库链接（/spaces/{id}/entries/{id}）和公告链接（/notices/{id}）；别的地址返回 undefined。 */
export function parseAppLink(url: string, origin: string): AppLink | undefined {
  let parsed: URL
  try {
    parsed = new URL(url, origin)
    if (parsed.origin !== new URL(origin).origin) return undefined
  } catch {
    return undefined
  }
  const path = parsed.pathname.replace(/\/+$/, '')
  const entry = /^\/spaces\/([1-9]\d{0,15})\/entries\/([1-9]\d{0,15})$/.exec(path)
  if (entry) return { kind: 'space', spaceId: Number(entry[1]), entryId: Number(entry[2]) }
  const notice = /^\/notices\/([1-9]\d{0,15})$/.exec(path)
  return notice ? { kind: 'notice', noticeId: Number(notice[1]) } : undefined
}

/** 翻页用的 cursor 已经不能用了（服务端升级后换了排序，spaces.md「实现说明」）：从第一页重新取。 */
export function staleCursor(e: unknown): boolean {
  return e instanceof ApiError && e.code === 'invalid_request' && !!(e.details.fields as Record<string, unknown> | undefined)?.cursor
}

/** 文件库操作失败的说明；没有专门说法的用服务端给的 msg。 */
export function spaceErrorText(e: unknown, fallback = '操作失败，请重试'): string {
  if (!(e instanceof ApiError)) return e instanceof TypeError ? '网络连接失败，请稍后重试' : fallback
  switch (e.code) {
    case 'space_readonly':
      return '你在这里只有只读权限，不能修改'
    case 'space_quota_exceeded':
      return '空间容量不够，请先清理文件或联系管理员'
    case 'space_name_exists':
      return '这里已经有同名的文件或文件夹'
    case 'not_found':
      return '无权访问，或文件已删除'
    case 'invalid_request': {
      const { parent_id: reason, name } = (e.details.fields ?? {}) as Record<string, string | undefined>
      if (reason === 'inside_self') return '不能移动到它自己或它下面的文件夹里'
      if (reason === 'too_deep') return '文件夹最多 20 层'
      if (name === 'invalid_char') return '名称里有不能用的字符，请先改名'
      if (name === 'too_long') return '名称超过 128 字，请先改短'
      return e.message || fallback
    }
    default:
      return e.message || fallback
  }
}
