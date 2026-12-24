import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import SummaryCard from '../SummaryCard.vue'
import type { SummaryVM } from '../summary'
import { track } from '../../test/support'

const vm = (more: Partial<SummaryVM> = {}): SummaryVM => ({ taskId: 's1', range: 'unread', title: '未读消息总结（48 条）', caption: '仅你可见 · 由 AI 生成，仅供参考', lines: ['明天评审', '请王强审阅'], canForward: true, ...more })
const open = (more?: Partial<SummaryVM>) => track(mount(SummaryCard, { props: { vm: vm(more) } }))
const buttons = (w: ReturnType<typeof open>) => w.findAll('button').map((b) => b.text())

describe('会话总结卡片', () => {
  it('生成好的：条数、说明、每条要点；转发、关闭', async () => {
    const w = open()
    expect([w.get('strong').text(), w.get('.cap').text(), w.findAll('li').map((l) => l.text())]).toEqual(['未读消息总结（48 条）', '仅你可见 · 由 AI 生成，仅供参考', ['明天评审', '请王强审阅']])
    expect(buttons(w)).toEqual(['转发', '关闭'])
    for (const b of w.findAll('button')) await b.trigger('click')
    expect([w.emitted('forward')?.length, w.emitted('close')?.length]).toEqual([1, 1])
  })

  it('正在生成能停止；没生成成写明原因，能重来', () => {
    const live = open({ status: '正在总结…', canForward: false })
    expect([buttons(live), live.get('[role=status]').text()]).toEqual([['停止生成', '关闭'], '正在总结…'])
    const bad = open({ lines: [], problem: 'AI 服务暂时不可用', retry: { range: 'unread', label: '重新总结' }, canForward: false })
    expect([buttons(bad), bad.get('[role=status]').text()]).toEqual([['重新总结', '关闭'], 'AI 服务暂时不可用'])
    const read = open({ lines: [], problem: 'AI 服务暂时不可用', retry: { range: 'today', label: '总结今天', note: '已算已读' }, canForward: false })
    expect([buttons(read), read.get('.note').text()]).toEqual([['总结今天', '关闭'], '已算已读'])
  })
})
