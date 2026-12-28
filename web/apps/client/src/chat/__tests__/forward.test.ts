import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({ forward: vi.fn(), direct: vi.fn(), search: vi.fn(), ai: vi.fn() }))

vi.mock('../../client', () => ({ im: { convs: { forward: h.forward, direct: h.direct }, ai: { forward: h.ai } } }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { book: { search: h.search, user: (id: number) => ({ id, depts: [{ dept_id: 5 }] }), dept: (id: number) => ({ name: `部门${id}` }) }, bookTick: ref(0), convEntries: ref([]), meId: ref(9) }
})

const session = (await import('../../im/session')) as unknown as { convEntries: { value: unknown[] } }
const { convTargets, createForward, createSummaryForward, searchTargets } = await import('../forward')

const conv = (id: number, type: string, more = {}) => ({ kind: 'conv', unread: 0, conv: { id, type, name: `群${id}`, status: 'active', ...more } })
const peer = (id: number, display_name: string) => ({ peer_user: { id, display_name } })
const target = (convId: number) => ({ key: `c${convId}`, name: `群${convId}`, shape: 'square' as const, convId })
const lina = { key: 'u21', name: '李娜', shape: 'person' as const, userId: 21 }
const sent = () => h.forward.mock.calls.map((c) => c[1] as { id: string; msg_ids: string[]; mode: string; target_conv_ids: number[] })

beforeEach(() => {
  vi.resetAllMocks()
  h.search.mockReturnValue([])
  session.convEntries.value = [
    conv(1, 'group'),
    conv(2, 'direct', peer(12, '张伟')),
    conv(3, 'group', { mute_all: true, readonly_reason: 'conv_muted' }),
    conv(4, 'group', { status: 'dissolved' }),
    conv(5, 'group', { status: 'left' }),
    conv(6, 'app', { title: '审批' }),
    { ...conv(7, 'app'), kind: 'ai' },
    conv(8, 'self'),
  ]
})

describe('转发会话总结', () => {
  it('联系人先取单聊；没得到结果时再点，每个会话仍用原来的消息 ID；没成功时说明原因', async () => {
    const send = createSummaryForward('s1')
    h.direct.mockResolvedValue({ id: 70 })
    h.ai.mockRejectedValueOnce(new TypeError('Failed to fetch')).mockRejectedValueOnce(new ApiError(404, 'not_found', '总结不存在或已过保留时间')).mockResolvedValueOnce({ items: [] })
    expect((await send([], [target(1), lina])).problem).toContain('网络连接失败')
    expect(await send([], [target(1), lina])).toEqual({ problem: '总结不存在或已过保留时间' })
    expect(await send([], [target(1), lina])).toEqual({ results: [{ target: target(1), problem: undefined }, { target: lina, problem: undefined }] })
    const reqs = h.ai.mock.calls.map(([r]) => r)
    expect(reqs[0]).toEqual({ task_id: 's1', targets: [{ conv_id: 1, msg_id: expect.any(String) }, { conv_id: 70, msg_id: expect.any(String) }] })
    expect([reqs[1], reqs[2], h.direct.mock.calls.length]).toEqual([reqs[0], reqs[0], 1])
  })
})

describe('能选哪些目标', () => {
  it('不列应用会话、AI 对话和已退出、已解散的群；全员禁言的列出来但不能选', () => {
    expect(convTargets.value.map((t) => [t.name, t.blocked])).toEqual([
      ['群1', undefined],
      ['张伟', undefined],
      ['群3', '全员禁言中，只有群主和群管理员可以发言'],
      ['文件传输助手', undefined],
    ])
  })

  it('搜索：单聊也认拼音，和联系人一样写部门；没有会话的联系人接在后面，本人、停用的和已有单聊的不重复列', () => {
    const user = (id: number, display_name: string, more = {}) => ({ id, display_name, depts: [{ dept_id: 3 }], ...more })
    h.search.mockReturnValue([user(12, '张伟'), user(30, '张敏'), user(9, '王强'), user(31, '张停', { disabled: true })])
    expect(searchTargets(' zhang ').map((t) => [t.key, t.sub])).toEqual([['c2', '部门5'], ['u30', '部门3']])
    expect(searchTargets('群1').map((t) => t.key)).toContain('c1')
    expect(searchTargets('')).toBe(convTargets.value)
  })
})

describe('发出转发', () => {
  it('每个目标单独给结果；联系人先取单聊', async () => {
    h.direct.mockResolvedValue({ id: 50 })
    h.forward.mockResolvedValue({ items: [{ conv_id: 1, err: { code: 'conv_muted', msg: '' } }, { conv_id: 50, msg_ids: ['x'] }] })
    const out = await createForward(1024, 'merged')(['a', 'b'], [target(1), lina])
    expect(h.forward).toHaveBeenCalledWith(1024, { id: expect.stringMatching(/^[0-9a-f-]{36}$/), msg_ids: ['a', 'b'], mode: 'merged', target_conv_ids: [1, 50] })
    expect(out.results!.map((r) => [r.target.name, r.problem])).toEqual([['群1', '全员禁言中，只有群主和群管理员可以发言'], ['李娜', undefined]])
  })

  it('没得到结果时重试用同一个请求 ID；换了目标或内容就是新的', async () => {
    const send = createForward(1024, 'each')
    h.forward.mockRejectedValueOnce(new TypeError('Failed to fetch')).mockRejectedValueOnce(new ApiError(500, 'internal', '内部错误')).mockResolvedValue({ items: [] })
    expect((await send(['a'], [target(1)])).problem).toContain('网络连接失败')
    await send(['a'], [target(1)])
    await send(['a'], [target(1)])
    await send(['a'], [target(1)]) // 上一次已经有结果
    await send(['a'], [target(1), target(2)])
    const ids = sent().map((r) => r.id)
    expect(ids[1]).toBe(ids[0])
    expect(ids[2]).toBe(ids[0])
    expect(new Set(ids).size).toBe(3)
  })

  it('有不能转发的消息：带回是哪几条', async () => {
    h.forward.mockRejectedValue(new ApiError(400, 'invalid_request', '', { msg_ids: ['b'] }))
    expect(await createForward(1024, 'each')(['a', 'b'], [target(1)])).toEqual({ problem: '有 1 条消息不能转发，一条都没有发出', badIds: ['b'] })
  })

  it('取不到单聊的联系人单独算失败，不影响别的；全都取不到就不发请求', async () => {
    h.direct.mockRejectedValue(new ApiError(403, 'peer_disabled', '对方账号已停用'))
    h.forward.mockResolvedValue({ items: [{ conv_id: 1, msg_ids: ['x'] }] })
    const send = createForward(1024, 'each')
    expect((await send(['a'], [lina, target(1)])).results!.map((r) => r.problem)).toEqual(['对方账号已停用', undefined])
    expect(sent()[0]!.target_conv_ids).toEqual([1])
    expect((await send(['a'], [lina])).results).toHaveLength(1)
    expect(h.forward).toHaveBeenCalledTimes(1)
  })
})
