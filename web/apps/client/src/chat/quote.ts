/** 正在引用的消息：只对当前会话有效，换会话就清掉（带着别的会话的消息 ID 发送，服务端会拒绝）。 */
import { shallowRef, watch, type Ref, type ShallowRef } from 'vue'
import type { StoredMessage } from '@im/core'

export function useQuote(convId: Ref<number>): {
  quoted: ShallowRef<StoredMessage | undefined>
  /** 发送时取走：不是这个会话的不带。 */
  take: () => StoredMessage | undefined
} {
  const quoted = shallowRef<StoredMessage>()
  watch(convId, () => (quoted.value = undefined))
  return {
    quoted,
    take() {
      const msg = quoted.value
      quoted.value = undefined
      return msg?.conv_id === convId.value ? msg : undefined
    },
  }
}
