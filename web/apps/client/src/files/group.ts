/**
 * 一个群的文件空间：普通群是群主开启的群空间，部门群就是部门空间（spaces.md「空间」）。
 * 群信息栏的“群文件”和群设置的“开启群空间”共用。
 */
import { ref, watch, type Ref } from 'vue'
import { ApiError, spaceErrorText } from '@im/core'
import type { Space } from '@im/protocol'
import { im } from '../client'
import { refresh, revision } from './state'

export interface GroupSpace {
  space: Ref<Space | undefined>
  status: Ref<'loading' | 'ready' | 'failed'>
  reload: () => Promise<void>
}

export function useGroupSpace(convId: () => number): GroupSpace {
  const space = ref<Space>()
  const status = ref<'loading' | 'ready' | 'failed'>('loading')
  let token = 0

  async function reload(): Promise<void> {
    const mine = ++token
    try {
      const res = await im.spaces.list({ conv_id: convId() })
      if (mine !== token) return
      space.value = res.items[0]
      status.value = 'ready'
    } catch {
      if (mine === token && !space.value) status.value = 'failed'
    }
  }

  watch(
    convId,
    () => {
      space.value = undefined
      status.value = 'loading'
      void reload()
    },
    { immediate: true },
  )
  watch(revision, () => void reload())
  return { space, status, reload }
}

/** 群主开启群空间；别的终端已经开过的，当作开好了。返回失败的原因。 */
export async function openGroupSpace(convId: number): Promise<string | undefined> {
  try {
    await im.spaces.open(convId)
  } catch (e) {
    if (!(e instanceof ApiError && e.code === 'conflict')) return spaceErrorText(e, '没有开启成功，请重试')
  }
  // 群信息栏的“群文件”、文件库的空间列表都跟着更新
  refresh()
  return undefined
}
