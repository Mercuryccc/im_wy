/**
 * 文件库页在地址栏里的位置（`#/files/` 后面的部分，存在 session 的 filesPath 里）：
 * 空是首页；recent 最近使用；shared 共享给我；3 空间根目录；3/880 目录；3/trash 回收站；3/entry/901 从链接打开的目录项。
 */
export type FilesRoute =
  | { at: 'home' | 'recent' | 'shared' }
  | { at: 'dir'; spaceId: number; dirId: number }
  | { at: 'trash'; spaceId: number }
  | { at: 'entry'; spaceId: number; entryId: number }

function id(text: string | undefined): number {
  return text !== undefined && /^[1-9]\d{0,15}$/.test(text) ? Number(text) : 0
}

/** 认不出的地址按首页处理。 */
export function parseFilesPath(path: string): FilesRoute {
  const [first, second, third] = path.split('/').filter(Boolean)
  if (first === 'recent' || first === 'shared') return { at: first }
  const spaceId = id(first)
  if (!spaceId) return { at: 'home' }
  if (second === 'trash') return { at: 'trash', spaceId }
  if (second === 'entry' && id(third)) return { at: 'entry', spaceId, entryId: id(third) }
  return { at: 'dir', spaceId, dirId: id(second) }
}

export function filesPathOf(route: FilesRoute): string {
  switch (route.at) {
    case 'dir':
      return route.dirId ? `${route.spaceId}/${route.dirId}` : String(route.spaceId)
    case 'trash':
      return `${route.spaceId}/trash`
    case 'entry':
      return `${route.spaceId}/entry/${route.entryId}`
    case 'home':
      return ''
    default:
      return route.at
  }
}
