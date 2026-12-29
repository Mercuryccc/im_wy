/**
 * 聊天文件“存入文件库”（spaces.md「POST files」）：服务端新建一条属于空间的文件记录，不重复上传。
 * 能存到哪里：有写权限的空间，以及别人共享给我、可以编辑的文件夹。
 */
import { computed } from 'vue'
import { ApiError, plainName, primaryMembership, spaceCaps, spaceErrorText, spaceTitle } from '@im/core'
import type { SpaceAddFileRequest, SpaceEntry } from '@im/protocol'
import { im } from '../client'
import { toast } from '../im/notify'
import { book, meId } from '../im/session'
import { markStored } from '../im/transfers'
import type { Refusal } from './actions'
import { homeSpace, refresh, shared, spaces } from './state'

export interface SaveTarget {
  key: string
  name: string
  spaceId: number
  /** 从哪个文件夹开始选；共享的文件夹从它自己开始。 */
  dirId: number
  /** 空间的名称，显示在路径最前面；共享的文件夹没有。 */
  root: string
}

export const saveTargets = computed<SaveTarget[]>(() => [
  ...spaces.value
    .filter((s) => s.state === 'active' && spaceCaps(s.my_perm).write)
    .map((s) => {
      const name = spaceTitle(s, meId.value)
      return { key: `s${s.id}`, name, spaceId: s.id, dirId: 0, root: name }
    }),
  ...shared.value
    .filter((x) => x.perm === 'edit')
    .map((x) => ({
      key: `d${x.entry.id}`,
      name: `${plainName(x.entry.name)}（${x.owner.display_name} 共享）`,
      spaceId: x.space_id,
      dirId: x.entry.id,
      root: '',
    })),
])

/** 先选中哪一个：这个群自己的空间，没有就是进文件库时先看的空间。 */
export function defaultTarget(targets: SaveTarget[], convId: number, convDeptId?: number): SaveTarget | undefined {
  const writable = new Set(targets.map((t) => t.key))
  const usable = spaces.value.filter((s) => writable.has(`s${s.id}`))
  const own = usable.find((s) => s.conv_id === convId || (convDeptId !== undefined && s.dept?.id === convDeptId))
  const me = book.me
  const pick = own ?? homeSpace(usable, me && primaryMembership(me)?.dept_id)
  return targets.find((t) => t.key === `s${pick?.id}`) ?? targets[0]
}

/** 存进去：同名文件成为它的新版本；和文件夹重名时给出建议的名称。 */
export async function saveToSpace(target: SaveTarget, dirId: number, fileId: number, name?: string): Promise<Refusal | undefined> {
  const req: SpaceAddFileRequest = { parent_id: dirId, file_id: fileId }
  if (name) req.name = name
  let entry: SpaceEntry
  try {
    entry = await im.spaces.addFile(target.spaceId, req)
  } catch (e) {
    const suggested = e instanceof ApiError && e.code === 'space_name_exists' ? e.details.suggested_name : undefined
    if (typeof suggested === 'string') return { problem: `这里已经有同名的文件夹，可以存为“${plainName(suggested)}”`, suggested }
    // 目录刚才还能打开，取不到的多半是文件：消息撤回了，或过了保留期
    if (e instanceof ApiError && e.code === 'not_found') return { problem: '文件已撤回或过期，或者这个文件夹已经删除' }
    return { problem: spaceErrorText(e, '没有存进文件库，请重试') }
  }
  markStored(fileId, target.name)
  toast((entry.version ?? 1) > 1 ? `${plainName(entry.name)} 已更新为第 ${entry.version} 版` : `已存入${target.name}`, 'ok')
  refresh()
  return undefined
}
