import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ send: vi.fn(), toast: vi.fn() }))

vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', () => ({ avatarOf: () => undefined }))
vi.mock('../forward', () => {
  const all = Array.from({ length: 11 }, (_, i) => ({ key: `c${i}`, name: `群${i}`, shape: 'square', convId: i, blocked: i === 10 ? '全员禁言中' : undefined }))
  return { createForward: () => h.send, createSummaryForward: () => h.send, searchTargets: (k: string) => all.filter((t) => t.name.includes(k)) }
})

const { default: ForwardDialog } = await import('../ForwardDialog.vue')

const open = () => track(mount(ForwardDialog, { props: { convId: 1024, msgIds: ['a', 'b', 'c'], mode: 'merged', title: '合并转发', brief: '3 条消息' }, attachTo: document.body }))
const box = (w: VueWrapper, i: number) => w.findAll('.cs input')[i]!
const button = (w: VueWrapper, text: string) => w.findAll('button').find((b) => b.text().includes(text))!
const result = (i: number, problem?: string) => ({ target: { key: `c${i}`, name: `群${i}`, shape: 'square', convId: i }, problem })

beforeEach(() => vi.clearAllMocks())

describe('转发弹窗', () => {
  it('最多选 9 个，满了之后其余的不能选；不能发言的一直不能选', async () => {
    const w = open()
    expect(button(w, '转发').attributes('disabled')).toBeDefined()
    expect(box(w, 10).attributes('disabled')).toBeDefined()
    for (let i = 0; i < 9; i++) await box(w, i).setValue(true)
    expect(w.get('.sh').text()).toContain('9 / 9')
    expect(w.get('.sh').text()).toContain('最多 9 个')
    expect(box(w, 9).attributes('disabled')).toBeDefined()
    await box(w, 0).setValue(false)
    expect(box(w, 9).attributes('disabled')).toBeUndefined()
  })

  it('全部发出：提示并关掉', async () => {
    h.send.mockResolvedValue({ results: [result(0), result(1)] })
    const w = open()
    await box(w, 0).setValue(true)
    await box(w, 1).setValue(true)
    await button(w, '转发').trigger('click')
    await flushPromises()
    expect(h.send).toHaveBeenCalledWith(['a', 'b', 'c'], [expect.objectContaining({ key: 'c0' }), expect.objectContaining({ key: 'c1' })])
    expect(h.toast).toHaveBeenCalledWith('已转发给 2 个会话', 'ok')
    expect(w.emitted('close')).toHaveLength(1)
  })

  it('只发给一个：提示里写名称', async () => {
    h.send.mockResolvedValue({ results: [result(3)] })
    const w = open()
    await box(w, 3).setValue(true)
    await button(w, '转发').trigger('click')
    await flushPromises()
    expect(h.toast).toHaveBeenCalledWith('已转发给“群3”', 'ok')
  })

  it('有没发出去的：列出每个目标和原因，只重试这些', async () => {
    h.send.mockResolvedValueOnce({ results: [result(0), result(1, '全员禁言中')] }).mockResolvedValueOnce({ results: [result(1)] })
    const w = open()
    await box(w, 0).setValue(true)
    await box(w, 1).setValue(true)
    await button(w, '转发').trigger('click')
    await flushPromises()
    expect(w.get('.sum').text()).toBe('1 个已转发，1 个没有发出去')
    expect(w.findAll('.res .why').map((x) => x.text())).toEqual(['已转发', '全员禁言中'])
    expect(w.emitted('sent')).toHaveLength(1)
    await button(w, '重试没发出去的').trigger('click')
    await flushPromises()
    expect(h.send.mock.calls[1]![1]).toEqual([expect.objectContaining({ key: 'c1' })])
    expect(w.emitted('close')).toHaveLength(1)
  })

  it('有不能转发的消息：说明几条，可以去掉后转发其余的', async () => {
    h.send.mockResolvedValueOnce({ problem: '有 1 条消息不能转发，一条都没有发出', badIds: ['b'] }).mockResolvedValueOnce({ results: [result(0)] })
    const w = open()
    await box(w, 0).setValue(true)
    await button(w, '转发').trigger('click')
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain('有 1 条消息不能转发')
    await button(w, '去掉这 1 条，转发其余 2 条').trigger('click')
    await flushPromises()
    expect(h.send.mock.calls[1]![0]).toEqual(['a', 'c'])
    expect(w.emitted('close')).toHaveLength(1)
  })
})
