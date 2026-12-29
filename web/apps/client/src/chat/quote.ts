/** 正在引用的消息：只对当前会话有效，换会话就清掉（带着别的会话的消息 ID 发送，服务端会拒绝）。 */
import { shallowRef, watch, type Ref, type ShallowRef } from 'vue'
import type { StoredMessage } from '@im/core'

export function useQuote(convId: Ref<number>, messages: Ref<StoredMessage[]>): {
  quoted: ShallowRef<StoredMessage | undefined>
  /** 发送时取走：不是这个会话的不带。 */
  take: () => StoredMessage | undefined
} {
  const quoted = shallowRef<StoredMessage>()
  watch(convId, () => (quoted.value = undefined))
  // 引用的那条还没补传的直连消息换了编号（原来的被占用）：跟着换。服务端不给存档的引用不了，清掉。引用的是占了编号的那条时不动
  watch(messages, (list) => {
    const id = quoted.value?.p2p?.state === 'pending' && quoted.value.id
    const next = id && (list.find((m) => m.p2p?.was === id) ?? list.find((m) => m.id === id && m.p2p?.state === 'rejected'))
    if (next) quoted.value = next.p2p?.state === 'rejected' ? undefined : next
  })
  return {
    quoted,
    take() {
      const msg = quoted.value
      quoted.value = undefined
      return msg?.conv_id === convId.value ? msg : undefined
    },
  }
}
