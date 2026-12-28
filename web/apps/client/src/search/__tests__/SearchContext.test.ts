import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SearchContext, { type ContextMessage } from '../SearchContext.vue'
import { track } from '../../test/support'

function line(key: string, partial: Partial<ContextMessage> = {}): ContextMessage {
  return { key, day: '今天', mine: false, hit: false, name: '李娜', userId: 21, time: '10:41', parts: [{ text: '前一条', hit: false }], ...partial }
}

const messages = [
  line('b1'),
  line('h', { hit: true, parts: [{ text: '明天上午十点', hit: false }, { text: '评审', hit: true }, { text: '，地点三楼 301', hit: false }] }),
  line('a1', { mine: true, name: '', userId: undefined, time: '10:43', parts: [{ text: '收到', hit: false }] }),
]

function mountContext(props: Partial<InstanceType<typeof SearchContext>['$props']> = {}) {
  return track(
    mount(SearchContext, {
      props: {
        title: '信息技术部',
        day: '今天',
        messages,
        loading: false,
        error: undefined,
        others: [
          { key: 'o1', parts: [{ text: '接口设计', hit: false }, { text: '评审', hit: true }, { text: '通过', hit: false }], meta: '周婷 · 12 月 8 日' },
          { key: 'o2', parts: [{ text: '没有高亮', hit: false }], meta: '赵磊 · 12 月 5 日' },
        ],
        avatarOf: () => undefined,
        ...props,
      },
      attachTo: document.body,
    }),
  )
}

describe('搜索结果右侧的消息上下文', () => {
  it('会话名、命中那天的说明和“定位到聊天”', async () => {
    const wrapper = mountContext()
    expect(wrapper.find('.inh h2').text()).toBe('信息技术部')
    expect(wrapper.find('.inh p').text()).toBe('今天 · 命中消息前后的聊天')
    await wrapper.find('.btn-p').trigger('click')
    expect(wrapper.emitted('locate')).toHaveLength(1)
    expect(wrapper.find('.cxn').text()).toBe('已撤回的消息不会出现在搜索结果里。离线时只能搜索本机已缓存的记录。')
  })

  it('前后的聊天按顺序列出，命中那条是高亮气泡，本人发的靠右', () => {
    const wrapper = mountContext()
    const bubbles = wrapper.findAll('.cxs .bub')
    expect(bubbles.map((b) => b.text())).toEqual(['前一条', '明天上午十点评审，地点三楼 301', '收到'])
    expect(bubbles[1]!.classes()).toContain('hit')
    expect(bubbles[1]!.find('mark').text()).toBe('评审')
    expect(bubbles[2]!.classes()).toContain('my')
    const rows = wrapper.findAll('.cxs .msg')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.find('.who').text()).toBe('李娜10:41')
    expect(wrapper.findAll('.cxs .mine')).toHaveLength(1)
  })

  it('换了一天插一条日期线；系统消息居中成一行', () => {
    const wrapper = mountContext({
      messages: [
        line('y1', { day: '昨天', time: '17:48' }),
        line('y2', { day: '昨天' }),
        line('t1'),
        line('s1', { system: '张三邀请李娜加入了群聊', name: '', userId: undefined, parts: [] }),
      ],
    })
    expect(wrapper.findAll('.dv').map((d) => d.text())).toEqual(['昨天', '今天'])
    expect(wrapper.findAll('.sys').map((s) => s.text())).toEqual(['张三邀请李娜加入了群聊'])
    expect(wrapper.findAll('.bub')).toHaveLength(3)
  })

  it('前后的聊天没取到时说明原因；取的时候显示正在取', () => {
    const loading = mountContext({ loading: true })
    expect(loading.find('.cxb > [role="status"]').text()).toBe('正在取命中消息前后的聊天…')
    loading.unmount()
    const failed = mountContext({ messages: [], error: '前后的聊天没有取到' })
    expect(failed.find('.cxb > [role="status"]').text()).toBe('前后的聊天没有取到')
    expect(failed.findAll('.bub')).toHaveLength(0)
  })

  it('这个会话里的其他结果：片段、发送人和时间；点一条切过去', async () => {
    const wrapper = mountContext()
    expect(wrapper.find('.cxo .sech').text()).toBe('这个会话里的其他结果2 条')
    const others = wrapper.findAll('.sm1')
    expect(others[0]!.text()).toBe('接口设计评审通过周婷 · 12 月 8 日')
    expect(others[0]!.find('mark').text()).toBe('评审')
    await others[1]!.trigger('click')
    expect(wrapper.emitted('pick')).toEqual([['o2']])
  })

  it('没有其他结果', () => {
    const wrapper = mountContext({ others: [] })
    expect(wrapper.find('.cxo .sech').text()).toBe('这个会话里的其他结果0 条')
    expect(wrapper.find('.cxz').text()).toBe('没有其他结果。')
  })
})
