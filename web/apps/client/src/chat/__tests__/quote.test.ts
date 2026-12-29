// @vitest-environment node
import { effectScope, nextTick, ref, shallowRef } from 'vue'
import { expect, it } from 'vitest'
import type { StoredMessage } from '@im/core'
import { useQuote } from '../quote'

it('换会话就清掉引用；发送时只带本会话的，带过一次就没了', async () => {
  const convId = ref(1)
  const scope = effectScope()
  const { quoted, take } = scope.run(() => useQuote(convId, ref([])))!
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

it('引用的那条换了编号：跟着换，不带原来的编号', async () => {
  const list = shallowRef([{ id: 'm1', conv_id: 1, p2p: { state: 'pending' } }] as StoredMessage[])
  const scope = effectScope()
  const { quoted, take } = scope.run(() => useQuote(ref(1), list))!
  quoted.value = list.value[0]
  list.value = [{ id: 'm1', conv_id: 1 }, { id: 'm2', conv_id: 1, p2p: { state: 'pending', was: 'm1' } }] as StoredMessage[]
  await nextTick()
  expect(take()?.id).toBe('m2')
  scope.stop()
})

it.each([
  ['换到的那条', [{ id: 'm1', conv_id: 1 }, { id: 'm2', conv_id: 1, p2p: { state: 'rejected', was: 'm1' } }]],
  ['引用的那条', [{ id: 'm1', conv_id: 1, p2p: { state: 'rejected' } }]],
])('%s服务端不给存档：清掉引用，带着发不出去', async (_, next) => {
  const list = shallowRef([{ id: 'm1', conv_id: 1, p2p: { state: 'pending' } }] as StoredMessage[])
  const scope = effectScope()
  const { quoted, take } = scope.run(() => useQuote(ref(1), list))!
  quoted.value = list.value[0]
  list.value = next as StoredMessage[]
  await nextTick()
  expect(take()).toBeUndefined()
  scope.stop()
})

it.each([['archived', undefined], ['rejected', undefined], ['archived', { state: 'archived' }]])('引用的是占了编号的那条：不换成原来的那条，也不清掉（原来的那条 %s，占编号的 %o）', async (state, p2p) => {
  const list = shallowRef([{ id: 'm1', conv_id: 1, seq: 1, p2p }, { id: 'm2', conv_id: 1, p2p: { state, was: 'm1' } }] as StoredMessage[])
  const scope = effectScope()
  const { quoted, take } = scope.run(() => useQuote(ref(1), list))!
  quoted.value = list.value[0]
  list.value = [...list.value, { id: 'm3', conv_id: 1 } as StoredMessage]
  await nextTick()
  expect(take()?.id).toBe('m1')
  scope.stop()
})
