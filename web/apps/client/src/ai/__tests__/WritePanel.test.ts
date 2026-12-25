import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Ref } from 'vue'
import WritePanel from '../WritePanel.vue'
import type { TextSpan, WritingVM } from '../writing'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ run: vi.fn(), again: vi.fn(), stop: vi.fn(), vm: undefined as unknown as Ref<WritingVM | undefined>, pub: false, problem: undefined as unknown as Ref<string | undefined> }))
vi.mock('../../im/ai', async () => {
  h.problem = (await import('vue')).ref()
  return { aiProblem: () => h.problem.value, PUBLIC_NOTE: '内容会脱敏后发给第三方模型', mayUsePublic: () => h.pub }
})
vi.mock('../writing', async () => {
  h.vm = (await import('vue')).ref()
  return { translateTo: () => 'en', useWriting: () => ({ vm: h.vm, run: h.run, again: h.again, stop: h.stop }) }
})

const done: WritingVM = { text: '周六 20:00 发布', source: '内网平台 · qwen', stopped: false, ready: true }
const span: TextSpan = { start: 3, text: '周六发布' }
const apply = vi.fn<(mode: string, result: string, target?: TextSpan) => string | undefined>()

function open(props: { selected?: TextSpan; draft?: string; keyboard?: boolean } = {}) {
  const w = track(mount(WritePanel, { props: { convId: 8, draft: '各位，周六发布', keyboard: false, apply, ...props }, attachTo: document.body }))
  const items = () => w.findAll('[role=menuitemradio]').map((b) => b.text())
  const buttons = () => w.findAll('.awa button').map((b) => b.text())
  const click = (text: string) => w.findAll('button').find((b) => b.text() === text)!.trigger('click')
  return { w, items, buttons, click }
}

beforeEach(() => {
  vi.resetAllMocks()
  h.run.mockResolvedValue(undefined)
  h.again.mockResolvedValue(undefined)
  h.vm.value = h.problem.value = undefined
  h.pub = false
})

describe('AI 写作面板', () => {
  it('没选中文字时只有回复建议；选中后各种写法都有，请求带那段文字', async () => {
    const p = open({ draft: '' })
    expect([p.items(), p.w.get('.awm p').text()]).toEqual([['回复建议'], '在输入框里选中文字后，可以改写、润色、缩写、扩写和翻译'])
    await p.click('回复建议')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'chat', action: 'reply', conv_id: 8 })
    await p.w.setProps({ selected: span, draft: '各位，周六发布' })
    expect(p.items()).toEqual(['改写', '润色', '缩写', '扩写', '翻译成英文', '回复建议'])
    await p.click('翻译成英文')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'chat', action: 'translate', text: '周六发布', target_lang: 'en' })
    await p.click('回复建议')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'chat', action: 'reply', text: '各位，周六发布', conv_id: 8 })
    expect(apply).not.toHaveBeenCalled()
  })

  it('生成好了点“替换”“插入”才放进去，针对的是发起时选中的那段；放不进去写明原因', async () => {
    const p = open({ selected: span })
    await p.click('润色')
    h.vm.value = { text: '周六', status: '正在生成…', stopped: false, ready: false }
    await p.w.vm.$nextTick()
    expect(p.buttons()).toEqual(['停止生成', '放弃'])
    h.vm.value = done
    await p.w.setProps({ selected: { start: 0, text: '各位' } })
    expect([p.buttons(), p.w.get('.tg').text(), p.w.get('.cap').text()]).toEqual([['替换', '插入', '重新生成', '放弃'], '内网平台 · qwen', '由 AI 生成，仅供参考 · 确认后才放进输入框，不会自动发送'])
    apply.mockReturnValueOnce('原来的文字已经改过')
    await p.click('替换')
    expect(p.w.get('[role=status]').text()).toBe('原来的文字已经改过')
    await p.click('插入')
    expect(apply.mock.calls).toEqual([['replace', done.text, span], ['insert', done.text, span]])
  })

  it('没发起成时标题、针对的文字、结果都不变；用不了时不给写法，已有的结果还能放进去', async () => {
    const p = open({ selected: span })
    await p.click('润色')
    h.vm.value = done
    await p.w.setProps({ selected: { start: 0, text: '各位' } })
    h.run.mockReturnValueOnce(undefined)
    await p.click('缩写')
    expect(p.w.get('.aibh strong').text()).toBe('润色')
    await p.click('替换')
    expect(apply).toHaveBeenLastCalledWith('replace', done.text, span)
    h.problem.value = '恢复连接后可用'
    await p.w.vm.$nextTick()
    expect([p.items(), p.w.get('.awm p').text(), p.buttons()]).toEqual([[], '恢复连接后可用', ['替换', '插入', '放弃']])
  })

  it('放不进去以后重新生成：原来的提示不盖着排队位置和失败原因', async () => {
    const p = open({ selected: span })
    await p.click('润色')
    h.vm.value = done
    await p.w.vm.$nextTick()
    apply.mockReturnValueOnce('原来的文字已经改过')
    await p.click('替换')
    const line = () => p.w.get('[role=status]').text()
    h.again.mockReturnValueOnce(undefined) // 没发起成
    await p.click('重新生成')
    expect(line()).toBe('原来的文字已经改过')
    await p.click('重新生成')
    h.vm.value = { text: '', status: '排队中，前面还有 2 人', stopped: false, ready: false }
    await p.w.vm.$nextTick()
    expect(line()).toBe('排队中，前面还有 2 人')
    h.vm.value = { text: '', problem: 'AI 服务暂时不可用', stopped: false, ready: false }
    await p.w.vm.$nextTick()
    expect(line()).toBe('AI 服务暂时不可用')
  })

  it('回复建议针对整份草稿，重新生成时按现在的', async () => {
    const p = open({ draft: '好的' })
    await p.click('回复建议')
    h.vm.value = done
    await p.w.vm.$nextTick()
    await p.click('插入')
    expect(apply).toHaveBeenLastCalledWith('insert', done.text, { start: 0, text: '好的', all: true })
    await p.w.setProps({ draft: '好的，我下午去' })
    await p.click('重新生成')
    expect(h.run).toHaveBeenLastCalledWith({ scene: 'chat', action: 'reply', text: '好的，我下午去', conv_id: 8 })
    await p.click('替换')
    expect(apply).toHaveBeenLastCalledWith('replace', done.text, { start: 0, text: '好的，我下午去', all: true })
  })

  it('没生成成的不能放进去；可能用公网模型时写明；放弃和 Esc 都关掉', async () => {
    h.pub = true
    const p = open({ selected: span, keyboard: true })
    await p.w.vm.$nextTick()
    expect(document.activeElement?.textContent).toContain('改写')
    expect(p.w.get('.cap').text()).toContain('内容会脱敏后发给第三方模型')
    await p.click('改写')
    h.vm.value = { text: '写了一半', problem: 'AI 服务暂时不可用', stopped: false, ready: false }
    await p.w.vm.$nextTick()
    expect([p.buttons(), p.w.get('[role=status]').text()]).toEqual([['重新生成', '放弃'], 'AI 服务暂时不可用'])
    await p.click('放弃')
    await p.w.get('.awp').trigger('keydown', { key: 'Escape' })
    expect(p.w.emitted('close')).toHaveLength(2)
  })
})
