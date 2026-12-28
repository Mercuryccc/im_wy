import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ presence: vi.fn() }))
vi.mock('../../client', () => ({
  im: new Proxy({ state: 'online', org: { presence: h.presence } } as Record<string, unknown>, {
    get: (o, key) => o[key as string] ?? (/^on[A-Z]/.test(String(key)) ? () => () => {} : undefined),
  }),
}))
vi.mock('../../im/session', async (importOriginal) => {
  const { ref } = await import('vue')
  return { ...(await importOriginal<typeof import('../../im/session')>()), connection: ref('online'), me: ref({ id: 9, display_name: '王强' }) }
})
vi.mock('../../im/direct', async (importOriginal) => ({ ...(await importOriginal<typeof import('../../im/direct')>()), directOn: (await import('vue')).ref(false) }))

const { connection } = (await import('../../im/session')) as unknown as { connection: { value: string } }
const { directOn } = (await import('../../im/direct')) as unknown as { directOn: { value: boolean } }
const { presence } = await import('../../im/presence')
const { default: NavRail } = await import('../NavRail.vue')

beforeEach(() => {
  presence.clear()
  connection.value = 'online'
  directOn.value = false
})

it('头像上的状态点：连着时是本人的状态，没连上是灰的，直连时是绿的', async () => {
  h.presence.mockResolvedValue([])
  const w = track(mount(NavRail))
  const tone = async (state: string, status?: string, manual = true) => {
    connection.value = state
    if (status) presence.set(9, { user_id: 9, status, manual } as never)
    await flushPromises()
    return w.get('.me').classes().find((c) => c.startsWith('dot-')) ?? '绿'
  }
  expect([await tone('online'), await tone('online', 'busy'), await tone('online', 'away'), await tone('online', 'online')]).toEqual(['绿', 'dot-bad', 'dot-warn', '绿'])
  // 切走页面以后服务端自动判断的离开：本人看自己仍是在线
  expect(await tone('online', 'away', false)).toBe('绿')
  expect([await tone('reconnecting'), await tone('degraded')]).toEqual(['dot-neu', 'dot-neu'])
  directOn.value = true
  expect(await tone('degraded')).toBe('绿')
  expect(h.presence).toHaveBeenCalledWith([9])
})
