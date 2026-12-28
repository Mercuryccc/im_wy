/** 清理缓存后本机可能只留下最后一两条（服务端还缺文件的）：不满一屏滚不动，自己往前取到满一屏。 */
import { computed, defineComponent, h as el, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import type { StoredConversation } from '@im/core'
import { track, useFakeLayout } from '../../test/support'

const h = vi.hoisted(() => ({ load: vi.fn(), toast: vi.fn() }))
vi.mock('../../im/direct', async () => ({ connected: (await import('vue')).ref(true) }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { engine: { markRead: () => undefined }, hasOlder: ref(true), pageReady: ref(false), locateTarget: ref(), loadOlder: h.load }
})

const session = (await import('../../im/session')) as unknown as { hasOlder: { value: boolean }; pageReady: { value: boolean } }
const { connected } = (await import('../../im/direct')) as unknown as { connected: { value: boolean } }
const { useStream } = await import('../stream')
const { default: VirtualList } = await import('../VirtualList.vue')

useFakeLayout(600)

/** 一行 64 像素，不到 10 行就不满一屏；每次往前取 4 行，第 1 行以前没有了。 */
const seqs = ref<number[]>([])
beforeEach(() => {
  h.load.mockReset()
  h.toast.mockReset()
  h.load.mockImplementation(async () => {
    const first = seqs.value[0] ?? 501
    const from = Math.max(1, first - 4)
    seqs.value = [...Array.from({ length: first - from }, (_, i) => from + i), ...seqs.value]
    session.hasOlder.value = from > 1
    return true
  })
  session.hasOlder.value = true
  session.pageReady.value = false
  connected.value = true
})

async function open(local: number[]) {
  seqs.value = local
  const Host = defineComponent(() => {
    const conv = ref({ id: 1, type: 'direct', read_seq: 500 } as StoredConversation)
    const rows = computed(() => seqs.value.map((seq) => ({ kind: 'message' as const, key: `k${seq}`, seq })))
    const s = useStream(conv, rows as never)
    return () => el(VirtualList as never, { ref: s.list, items: rows.value, itemKey: (r: { key: string }) => r.key, onReachTop: s.onReachTop, onShort: s.onShort }, { default: () => 'x' })
  })
  track(mount(Host, { attachTo: document.body }))
  await flushPromises()
}
const ready = async () => {
  session.pageReady.value = true
  await nextTick()
  await flushPromises()
}

it('只剩一条：最近一页拉完后自动往前取，满一屏就停', async () => {
  await open([500])
  expect(h.load).not.toHaveBeenCalled() // 最近一页还在拉，不抢着取
  await ready()
  expect([h.load.mock.calls.length, seqs.value[0]]).toEqual([3, 488])
})

it('一条都没有的也取；没有更早的了就停；本来就满一屏的不取', async () => {
  await open([])
  await ready()
  expect(seqs.value.length).toBe(12)
  session.pageReady.value = false
  session.hasOlder.value = true
  h.load.mockClear()
  await open([3, 4])
  await ready()
  expect([h.load.mock.calls.length, seqs.value]).toEqual([1, [1, 2, 3, 4]])
  session.pageReady.value = false
  session.hasOlder.value = true
  h.load.mockClear()
  await open(Array.from({ length: 20 }, (_, i) => 481 + i))
  await ready()
  expect(h.load).not.toHaveBeenCalled()
})

it('断线时不取也不提示，连上后接着取', async () => {
  connected.value = false
  await open([500])
  await ready()
  expect([h.load.mock.calls.length, h.toast.mock.calls.length]).toEqual([0, 0])
  connected.value = true
  await nextTick()
  await flushPromises()
  expect(seqs.value.length).toBe(13)
})
