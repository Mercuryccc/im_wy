import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

vi.mock('../../client', () => ({ im: { retryNow: vi.fn() } }))
vi.mock('../../im/direct', async () => {
  const { ref } = await import('vue')
  return {
    backlogText: (b: { messages: number }) => `${b.messages} 条消息`,
    directOn: ref(true),
    directProblem: ref(''),
    resync: ref(),
    resyncing: ref(false),
    retries: ref(7),
    serverDown: ref(true),
  }
})

const direct = (await import('../../im/direct')) as unknown as Record<string, { value: unknown }>
const { default: DirectBar } = await import('../DirectBar.vue')

describe('降级横幅', () => {
  it('读屏软件播报的只有固定说明，不含重连次数和按钮', async () => {
    const w = mount(DirectBar)
    const said = w.get('[role=status]')
    expect(said.text()).toContain('已切换到局域网直连')
    expect(said.text()).not.toContain('第 7 次')
    expect(said.find('button').exists()).toBe(false)
    expect(w.text()).toContain('正在重连 · 第 7 次')
    direct.directOn!.value = false
    direct.directProblem!.value = '这台电脑没有可用的直连证书'
    await w.vm.$nextTick()
    expect(w.get('[role=status]').text()).toContain('暂不能直连。这台电脑没有可用的直连证书。')
  })

  it('补传进度在播报区域外面，用进度条表示', () => {
    direct.serverDown!.value = false
    direct.resyncing!.value = true
    direct.resync!.value = { messages: 4, files: 0, done: 1 }
    const w = mount(DirectBar)
    expect(w.get('[role=status]').text()).not.toContain('1 / 4')
    expect(w.get('[role=progressbar]').attributes('aria-valuenow')).toBe('25')
  })
})
