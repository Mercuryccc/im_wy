// @vitest-environment node
import { effectScope, nextTick, ref } from 'vue'
import { expect, it } from 'vitest'
import type { StoredMessage } from '@im/core'
import { useQuote } from '../quote'

it('换会话就清掉引用；发送时只带本会话的，带过一次就没了', async () => {
  const convId = ref(1)
  const scope = effectScope()
  const { quoted, take } = scope.run(() => useQuote(convId))!
  const card = { id: 'm1', conv_id: 1 } as StoredMessage
  quoted.value = card
  expect([take(), take(), quoted.value]).toEqual([card, undefined, undefined])
  quoted.value = card
  convId.value = 2
  expect(take()).toBeUndefined()
  quoted.value = card
  convId.value = 3
  await nextTick()
  expect(quoted.value).toBeUndefined()
  scope.stop()
})
