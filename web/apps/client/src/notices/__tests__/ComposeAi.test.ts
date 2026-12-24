import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Ref } from 'vue'
import ComposeAi from '../ComposeAi.vue'
import type { Drafted, Picked } from '../body'
import type { WritingVM } from '../../ai/writing'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({
  run: vi.fn(),
  again: vi.fn(),
  stop: vi.fn(),
  discard: vi.fn(),
  vm: undefined as unknown as Ref<WritingVM | undefined>,
  problem: undefined as unknown as Ref<string | undefined>,
}))
vi.mock('../../im/ai', async () => {
  const { ref } = await import('vue')
  h.problem = ref()
  const model = { name: 'qwen', provider: '', is_public: false }
  return { PUBLIC_NOTE: '', mayUsePublic: () => false, useAiStatus: () => undefined, aiProblem: () => h.problem.value, aiStatus: ref({ features: [{ feature: 'writing', model }] }) }
})
vi.mock('../../ai/writing', async () => {
  h.vm = (await import('vue')).ref()
  return { useWriting: () => h }
})

const insert = vi.fn<(text: string, apart?: boolean) => void>()
const replace = vi.fn<(target: Picked, text: string) => string | undefined>()
const done = (text: string): WritingVM => ({ text, source: '内网平台 · qwen', stopped: false, ready: true })
const picked = (text: string, styled = false): Picked => ({ text, styled, raw: text, range: document.createRange() })

function open() {
  const w = track(mount(ComposeAi, { props: { open: true, insert, replace }, attachTo: document.body }))
  const buttons = () => w.findAll('.ibody button').map((b) => b.text())
  const click = (text: string) => w.findAll('.ibody button').find((b) => b.text() === text)!.trigger('click')
  return { w, buttons, click }
}

beforeEach(() => {
  vi.resetAllMocks()
  h.run.mockResolvedValue(undefined)
  h.again.mockResolvedValue(undefined)
  h.vm.value = h.problem.value = undefined
})

describe('公告的 AI 起草', () => {
  it('写了要求才能生成；点了“插入正文”才进正文，另一稿替换前一稿', async () => {
    const p = open()
    expect(p.buttons()).toEqual([])
    await p.w.get('textarea').setValue(' 假期值班 ')
    await p.click('生成')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'notice', action: 'draft', instruction: '假期值班' })
    h.vm.value = done('第一稿')
    await p.w.vm.$nextTick()
    expect(p.w.get('.aibh').text()).toContain('第 1 稿')
    expect(p.w.get('.aibh').text()).toContain('由 AI 生成，仅供参考')
    expect(insert).not.toHaveBeenCalled()
    await p.click('插入正文')
    await p.w.setProps({ drafted: { source: '第一稿', edited: false } })
    expect([insert.mock.calls, p.buttons()]).toEqual([[['第一稿']], ['生成', '重新生成', '放弃']])
    await p.click('重新生成')
    h.vm.value = done('第二稿')
    await p.w.vm.$nextTick()
    expect([h.again.mock.calls.length, p.w.get('.aibh').text().includes('第 2 稿')]).toEqual([1, true])
    await p.click('替换为这一稿')
    expect(insert).toHaveBeenLastCalledWith('第二稿')
  })

  it('按正文里现在是哪一稿显示：前一稿自己改过，先说明、可以另外插入；撤销换稿能再换；删光了能再插入', async () => {
    const p = open()
    h.vm.value = done('第二稿')
    const see = async (drafted?: Drafted) => {
      await p.w.setProps({ drafted })
      return [p.buttons(), p.w.get('.dr').text().includes('已插入正文'), p.w.get('.dr').text().includes('你改过')]
    }
    expect(await see({ source: '第一稿', edited: true })).toEqual([['另外插入', '替换为这一稿', '重新生成', '放弃'], false, true])
    await p.click('另外插入')
    await p.click('替换为这一稿')
    expect(insert.mock.calls).toEqual([['第二稿', true], ['第二稿']])
    expect(await see({ source: '第二稿', edited: false })).toEqual([['重新生成', '放弃'], true, false])
    expect(await see({ source: '第二稿', edited: true })).toEqual([['重新生成', '放弃'], true, false])
    expect(await see({ source: '第一稿', edited: false })).toEqual([['替换为这一稿', '重新生成', '放弃'], false, false])
    expect(await see()).toEqual([['插入正文', '重新生成', '放弃'], false, false])
  })

  it('润色选中的文字：换的是发起时选中的那段；换不了写明原因，结果还留着', async () => {
    const p = open()
    const first = picked('请注意', true)
    await p.w.setProps({ picked: first })
    await p.click('润色选中的文字')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'notice', action: 'polish', text: '请注意' })
    h.vm.value = done('敬请留意')
    await p.w.setProps({ picked: undefined })
    expect(p.w.get('.dr').text()).toContain('格式不保留')
    replace.mockReturnValueOnce('这段文字已经改过')
    await p.click('替换选中的文字')
    expect([p.w.get('.dr [role=status]').text(), h.discard.mock.calls.length]).toEqual(['这段文字已经改过', 0])
    await p.click('替换选中的文字')
    expect([replace.mock.calls[1]?.[1], h.discard.mock.calls.length, insert.mock.calls]).toEqual(['敬请留意', 1, []])
    await p.w.setProps({ picked: picked('字'.repeat(5001)) })
    expect(p.w.text()).toContain('一次最多润色 5000 字')
    expect(p.buttons()).not.toContain('润色选中的文字')
  })

  it('没发起成时结果、针对的文字、第几稿都不变', async () => {
    const p = open()
    const first = picked('请注意')
    await p.w.setProps({ picked: first })
    await p.click('润色选中的文字')
    h.vm.value = done('敬请留意')
    await p.w.setProps({ picked: picked('另一段') })
    h.run.mockReturnValue(undefined)
    h.again.mockReturnValue(undefined)
    await p.click('润色选中的文字')
    await p.w.get('textarea').setValue('假期值班')
    await p.click('生成')
    await p.click('重新生成')
    expect(p.w.get('.aibh').text()).toContain('润色结果')
    await p.click('替换选中的文字')
    expect(replace.mock.calls).toEqual([[first, '敬请留意']])
  })

  it('用不了时只写原因，已经有的结果还能插入；生成中能停止', async () => {
    const p = open()
    h.vm.value = { text: '写了一半', status: '正在生成…', stopped: false, ready: false }
    await p.w.vm.$nextTick()
    expect(p.buttons()).toEqual(['停止生成', '放弃'])
    h.vm.value = done('写好了')
    h.problem.value = '恢复连接后可用'
    await p.w.vm.$nextTick()
    expect([p.w.get('[role=status]').text(), p.w.find('textarea').exists(), p.buttons()]).toEqual(['恢复连接后可用', false, ['插入正文', '放弃']])
  })
})
