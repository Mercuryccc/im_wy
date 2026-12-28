import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

vi.mock('../../im/images', () => ({ imageEntry: () => undefined, loadImage: vi.fn() }))
const { default: ImageCard } = await import('../ImageCard.vue')

const file = { id: 0, name: 'a.png', size: 10, mime: 'image/png', kind: 'image' as const, width: 4, height: 3 }
const receiving = (state: 'waiting' | 'running' | 'failed', error?: string) => ({ state, received: 0, size: 10, error })

describe('直连图片的接收', () => {
  it('没在收的、还在等的给“接收”，没收成的给“重新接收”；正在收时没有按钮', async () => {
    const w = mount(ImageCard, { props: { file, direct: { canReceive: true } } })
    const label = () => (w.find('.retry').exists() ? w.get('.retry').text() : '')
    expect([w.text(), label()]).toEqual([expect.stringContaining('图片还没有接收'), '接收'])
    await w.get('.retry').trigger('click')
    expect(w.emitted('receive')).toHaveLength(1)
    await w.setProps({ direct: { canReceive: true, receiving: receiving('failed', '文件内容校验不一致') } })
    expect([w.text(), label()]).toEqual([expect.stringContaining('文件内容校验不一致'), '重新接收'])
    for (const [state, text] of [['waiting', '接收'], ['running', '']] as const) {
      await w.setProps({ direct: { canReceive: true, receiving: receiving(state) } })
      expect(label()).toBe(text)
    }
    await w.setProps({ direct: { canReceive: false } })
    expect(label()).toBe('')
    await w.setProps({ direct: { canReceive: false, refused: true } })
    expect([w.text(), label()]).toEqual([expect.stringContaining('服务器没有存档，不能接收'), ''])
  })
})
