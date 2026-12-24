/** 消息流的滚动、定位和已读（聊天区、AI 助手页共用）：可见区域里最大的序号上报已读，页面可见时才算看过。 */
import { computed, ref, watch, type Ref } from 'vue'
import type { StoredConversation } from '@im/core'
import { connected } from '../im/direct'
import { toast } from '../im/notify'
import { engine, hasOlder, loadOlder, locateTarget } from '../im/session'
import { useOlder } from './older'
import type { RowVM } from './rows'

export function useStream(conv: Ref<StoredConversation | undefined>, rows: Ref<RowVM[]>) {
  const list = ref<{ scrollToBottom: () => void; atTop: () => boolean }>()
  const highlightKey = ref<string | undefined>()
  const atBottom = ref(true)
  const unseen = ref(0)
  /** 屏幕上是第几行到第几行。 */
  const visible = ref<[number, number]>([0, -1])

  watch(locateTarget, (t) => (highlightKey.value = t?.key))

  watch(
    () => rows.value.at(-1)?.key,
    (key, old) => {
      if (key && key !== old && !atBottom.value) unseen.value++
    },
  )

  const onReachTop = useOlder({
    source: () => ({ convId: conv.value?.id ?? 0, online: connected.value }),
    hasOlder: () => hasOlder.value,
    load: loadOlder,
    atTop: () => list.value?.atTop() ?? false,
    failed: () => toast('更早的消息没有取到，过一会自动再试', 'bad'),
  })

  return {
    list,
    highlightKey,
    unseen,
    visible,
    targetKey: computed(() => locateTarget.value?.key),
    onReachTop,
    onReached(key: string): void {
      locateTarget.value = undefined
      setTimeout(() => {
        if (highlightKey.value === key) highlightKey.value = undefined
      }, 2200)
    },
    onBottom(value: boolean): void {
      atBottom.value = value
      if (value) unseen.value = 0
    },
    onRange(first: number, last: number): void {
      visible.value = [first, last]
      if (document.visibilityState !== 'visible') return
      const current = conv.value
      if (!current) return
      let max = 0
      for (let i = first; i <= last; i++) {
        const row = rows.value[i]
        if (row?.kind === 'message' && row.seq !== undefined && row.seq > max) max = row.seq
      }
      if (max > (current.read_seq ?? 0)) engine.markRead(current.id, max)
    },
    scrollBottom(): void {
      list.value?.scrollToBottom()
    },
  }
}
