/** 有权限的空间和它们显示的名称；AI 出处、预览也要用，所以不放在文件库页的 state.ts 里。 */
import { shallowRef } from 'vue'
import { spaceTitle } from '@im/core'
import type { Space } from '@im/protocol'
import { meId } from '../im/session'

export const spaces = shallowRef<Space[]>([])

/** 本人的个人空间是“我的文件”；列表里没有的（还没取到、没有权限了）用给的名称。 */
export function spaceName(id: number, name: string): string {
  const space = spaces.value.find((s) => s.id === id)
  return space ? spaceTitle(space, meId.value) : name
}
