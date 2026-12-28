/** 消息流的滚动、定位和已读（聊天区、AI 助手页共用）：可见区域里最大的序号上报已读，页面可见时才算看过。 */
import { computed, nextTick, ref, watch, type Ref } from 'vue'
import type { StoredConversation } from '@im/core'
import { connected } from '../im/direct'
import { toast } from '../im/notify'
import { engine, hasOlder, loadOlder, locateTarget, pageReady } from '../im/session'
import { useOlder } from './older'
import type { MessageVM, RowVM } from './rows'

export function useStream(conv: Ref<StoredConversation | undefined>, rows: Ref<RowVM[]>) {
  const list = ref<{ scrollToBottom: () => void; atTop: () => boolean; short: () => boolean }>()
  /** 刚跳到的那一行，亮一会。 */
  const highlightKey = ref<string | undefined>()
  let dimmer: ReturnType<typeof setTimeout> | undefined
  const atBottom = ref(true)
  const unseen = ref(0)
  /** 屏幕上是第几行到第几行。 */
  const visible = ref<[number, number]>([0, -1])

  /** 离开底部时最后一条正式消息。没写成消息的 AI 回答、上传卡片一直排在末尾，不算。 */
  let mark: string | undefined
  const counts = (row: RowVM): row is MessageVM => row.kind === 'message' && !row.ai?.live
  const seenAll = () => {
    let i = rows.value.length - 1
    while (i >= 0 && !counts(rows.value[i]!)) i--
    mark = rows.value[i]?.key
    unseen.value = 0
  }
  watch(rows, (all) => {
    let count = 0
    for (let i = all.length - 1; i >= 0 && !atBottom.value; i--) {
      const row = all[i]!
      // 先认这一条：撤回后它不再是消息行，key 不变
      if (row.key === mark) {
        unseen.value = count
        return
      }
      if (counts(row) && !row.mine) count++
    }
    // 在底部，或记着的那条已经没了：从现在的最后一条重新数
    seenAll()
  })

  const onReachTop = useOlder({
    source: () => ({ convId: conv.value?.id ?? 0, online: connected.value }),
    hasOlder: () => hasOlder.value,
    load: loadOlder,
    atTop: () => list.value?.atTop() ?? false,
    short: () => list.value?.short() ?? false,
    failed: () => toast('更早的消息没有取到，过一会自动再试', 'bad'),
  })
  /** 清理缓存后可能只留下最后一两条，不满一屏时滚不动：自己往前取。 */
  const onShort = () => pageReady.value && onReachTop()
  watch(pageReady, async () => {
    await nextTick() // 最近一页刚拉到，等列表按它排好
    if (list.value?.short()) onShort()
  })

  return {
    list,
    highlightKey,
    unseen,
    visible,
    targetKey: computed(() => locateTarget.value?.key),
    onReachTop,
    onShort,
    onReached(key: string): void {
      locateTarget.value = undefined
      highlightKey.value = key
      clearTimeout(dimmer)
      dimmer = setTimeout(() => (highlightKey.value = undefined), 2200)
    },
    onBottom(value: boolean): void {
      atBottom.value = value
      if (value) seenAll()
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
