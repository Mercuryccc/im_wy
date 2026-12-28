/** 有权限的空间和它们显示的名称；AI 出处、预览也要用，所以不放在文件库页的 state.ts 里。 */
import { ref, shallowRef } from 'vue'
import { spaceTitle } from '@im/core'
import type { Space } from '@im/protocol'
import { im } from '../client'
import { meId } from '../im/session'

export type LoadStatus = 'loading' | 'ready' | 'failed'

export const spaces = shallowRef<Space[]>([])
export const spacesStatus = ref<LoadStatus>('loading')

/** 取到了返回 true；没取到时原来的不动。 */
export async function loadSpaces(): Promise<boolean> {
  if (!spaces.value.length) spacesStatus.value = 'loading'
  try {
    spaces.value = (await im.spaces.list()).items
    spacesStatus.value = 'ready'
    return true
  } catch {
    if (!spaces.value.length) spacesStatus.value = 'failed'
    return false
  }
}

let pending: Promise<unknown> | undefined
/** 要显示空间名称的地方打开时调用：还没有列表才取，几处同时要时只取一次。 */
export function needSpaces(): void {
  if (!spaces.value.length) pending ??= loadSpaces().finally(() => (pending = undefined))
}

/** 本人的个人空间写“我的文件”；其余用给的名称，它比列表新（列表不看文件库时不更新）。 */
export function spaceName(id: number, name: string): string {
  const space = spaces.value.find((s) => s.id === id)
  return space?.kind === 'personal' && space.owner?.id === meId.value ? spaceTitle(space, meId.value) : name
}
