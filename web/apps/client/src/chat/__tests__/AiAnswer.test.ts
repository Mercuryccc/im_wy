import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { track } from '../../test/support'
import AiAnswer from '../AiAnswer.vue'
import type { AiVM } from '../rows'

const show = (vm: Partial<AiVM>, actions = false) => track(mount(AiAnswer, { props: { vm: { text: '', caption: '由 AI 生成，仅供参考 · 内网平台 · qwen', canStop: false, ...vm }, actions } }))
const buttons = (w: ReturnType<typeof show>) => w.findAll('.aft button').map((b) => b.text())

describe('AI 回答', () => {
  it('写成了消息的：说明和操作', async () => {
    const w = show({ text: '每天 **400** 元', again: { msgId: 'q1', feature: 'chat' } }, true)
    expect(w.get('strong').text()).toBe('400')
    expect(w.get('.cap').text()).toBe('由 AI 生成，仅供参考 · 内网平台 · qwen')
    expect(buttons(w)).toEqual(['复制', '转发', '重新生成'])
    for (const b of w.findAll('.aft button')) await b.trigger('click')
    expect(['copy', 'forward', 'regenerate'].map((e) => w.emitted(e)?.length)).toEqual([1, 1, 1])
  })

  it('正在生成：能停止，不能停的只有说明；一直有“正在生成”的标记', async () => {
    const w = show({ text: '生成', live: 'streaming', status: '正在生成…', canStop: true }, true)
    expect([w.attributes('aria-busy'), buttons(w), w.get('.cap').text()]).toEqual(['true', ['停止生成'], '由 AI 生成，仅供参考 · 内网平台 · qwen'])
    await w.get('.aft button').trigger('click')
    expect(w.emitted('stop')).toHaveLength(1)
    const queued = show({ live: 'queued', status: '排队中，前面还有 2 人' })
    expect([buttons(queued), queued.find('.cap').exists()]).toEqual([[], false])
  })

  it('没生成成的：写明原因，没有正文就不写“由 AI 生成”；群里点提问跳过去', async () => {
    const w = show({ live: 'failed', problem: '今天的 AI 额度已用完', asked: { who: '李娜', text: '怎么报销', seq: 3, msgId: 'q1' } })
    expect([w.get('.bad').text(), w.find('.aft').exists()]).toEqual(['今天的 AI 额度已用完', false])
    await w.get('.ask').trigger('click')
    expect(w.emitted('locate')).toEqual([[3, 'q1']])
    expect(buttons(show({ live: 'failed', problem: '生成中断', again: { msgId: 'q1', feature: 'chat' } }, true))).toEqual(['重新生成'])
  })
})
