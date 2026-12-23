/** 多选消息：选了哪些、最多 100 条。会话里的消息变了（撤回、没了）时，不能再转发的自动去掉。 */
import { computed, ref } from 'vue'
import { ConvForwardMaxMsgs } from '@im/protocol'
import type { MessageVM, RowVM } from './rows'

export function useSelection(rows: () => RowVM[]) {
  const active = ref(false)
  const keys = ref<ReadonlySet<string>>(new Set())

  /** 选中的消息，按显示顺序。 */
  const picked = computed(() =>
    active.value ? rows().filter((r): r is MessageVM => r.kind === 'message' && r.forward !== 'none' && keys.value.has(r.key)) : [],
  )
  /** 其中只能合并转发的（应用、机器人发的）有几条。 */
  const mergedOnly = computed(() => picked.value.filter((r) => r.forward === 'merged').length)

  function start(key: string): void {
    active.value = true
    keys.value = new Set([key])
  }

  function stop(): void {
    active.value = false
    keys.value = new Set()
  }

  /** 选中或取消；已经选满 100 条、选不上时返回 false。 */
  function toggle(key: string): boolean {
    const next = new Set(picked.value.map((r) => r.key))
    if (!next.delete(key)) {
      if (next.size >= ConvForwardMaxMsgs) return false
      next.add(key)
    }
    keys.value = next
    return true
  }

  return { active, keys, picked, mergedOnly, start, stop, toggle }
}
