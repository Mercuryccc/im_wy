import type { Message } from '@im/protocol'
import { expect, it, vi } from 'vitest'
import { ConvApi } from './conv-api'
import type { RestClient } from './rest'

/** 每页最多给 page 条；gone 的不给。 */
function fake(page: number, gone: string[] = [], more?: boolean) {
  const get = vi.fn(async (_path: string, q: { msg_ids: string[] }) => {
    const found = q.msg_ids.filter((id) => !gone.includes(id))
    return { items: found.slice(0, page).map((id) => ({ id }) as Message), has_more: more ?? found.length > page }
  })
  return { get, api: new ConvApi({ get } as unknown as RestClient) }
}

it('按消息 ID 取：没给全时用剩下的接着取，取完为止', async () => {
  const { get, api } = fake(2, ['c'])
  expect((await api.messagesByIds(7, ['a', 'b', 'c', 'd', 'e', 'f'])).map((m) => m.id)).toEqual(['a', 'b', 'd', 'e', 'f'])
  expect(get.mock.calls.map(([path, q]) => [path, q.msg_ids.join()])).toEqual([['/convs/7/messages', 'a,b,c,d,e,f'], ['/convs/7/messages', 'c,d,e,f'], ['/convs/7/messages', 'c,f']])
})

it('按消息 ID 取：一次就给全的只取一次；说还有、却没有新的就停；没有 ID 不取', async () => {
  const all = fake(50)
  await all.api.messagesByIds(7, ['a', 'b'])
  expect(all.get).toHaveBeenCalledTimes(1)
  const stuck = fake(1, ['b', 'c'], true)
  expect((await stuck.api.messagesByIds(7, ['a', 'b', 'c'])).map((m) => m.id)).toEqual(['a'])
  expect(stuck.get).toHaveBeenCalledTimes(2)
  await all.api.messagesByIds(7, [])
  expect(all.get).toHaveBeenCalledTimes(1)
})
