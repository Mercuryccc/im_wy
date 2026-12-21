import { describe, expect, it } from 'vitest'
import { h, type DefineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import VirtualList from '../VirtualList.vue'
import { nextFrame, resizeObservers, track, useFakeLayout } from '../../test/support'

useFakeLayout(600)

interface Item {
  id: number
}
interface ListProps {
  items: Item[]
  itemKey: (item: Item) => string
  estimate?: number
  overscan?: number
  targetKey?: string
  stickToBottom?: boolean
}

const key = (item: Item) => `k${item.id}`
const items = (count: number): Item[] => Array.from({ length: count }, (_, id) => ({ id }))

/** 泛型组件在这里按 Item 这一固定类型挂载。 */
const List = VirtualList as unknown as DefineComponent<ListProps>

/** 行高 64、视口 600、上下各多渲染 480 的列表。 */
function mountList(props: Partial<ListProps> = {}) {
  return track(
    mount(List, {
      props: { items: items(60), itemKey: key, estimate: 64, overscan: 480, ...props },
      slots: { default: ({ item }: { item: Item }) => h('div', { class: 'row' }, String(item.id)) },
      attachTo: document.body,
    }),
  )
}

function renderedIds(wrapper: ReturnType<typeof mountList>): string[] {
  return wrapper.findAll('.vl-item .row').map((row) => row.text())
}

function lastEvent<T>(wrapper: ReturnType<typeof mountList>, name: string): T | undefined {
  const events = wrapper.emitted<T[]>(name)
  return events?.at(-1)?.[0]
}

describe('虚拟列表', () => {
  it('1 万条只渲染视口附近的行，总高度按估计行高', async () => {
    const wrapper = mountList({ items: items(10_000) })
    await flushPromises()
    const ids = renderedIds(wrapper)
    expect(ids.length).toBeGreaterThan(0)
    expect(ids.length).toBeLessThan(40)
    expect(ids.at(-1)).toBe('9999')
    expect((wrapper.get('.vl-pad').element as HTMLElement).style.height).toBe(`${10_000 * 64}px`)
  })

  it('聊天流打开时贴在底部；向上翻后不再跟随，滚回底部又跟随', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    expect(el.scrollTop).toBe(60 * 64)
    expect(lastEvent(wrapper, 'bottom')).toBe(true)

    el.scrollTop = 20 * 64
    await wrapper.get('.vl').trigger('scroll')
    expect(lastEvent(wrapper, 'bottom')).toBe(false)
    // 可见范围不含预渲染的部分
    expect(wrapper.emitted('range')?.at(-1)).toEqual([20, 29])

    // 不在底部时来了新消息：视口顶上那一行停在原处
    await wrapper.setProps({ items: items(61) })
    await flushPromises()
    expect(el.scrollTop).toBe(20 * 64)

    el.scrollTop = 61 * 64
    await wrapper.get('.vl').trigger('scroll')
    expect(lastEvent(wrapper, 'bottom')).toBe(true)
    await wrapper.setProps({ items: items(62) })
    await flushPromises()
    expect(el.scrollTop).toBe(62 * 64)
  })

  it('滚到接近顶部时发出 reachTop（向上翻历史）', async () => {
    const wrapper = mountList({ stickToBottom: false })
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    el.scrollTop = 600
    await wrapper.get('.vl').trigger('scroll')
    expect(wrapper.emitted('reachTop')).toBeUndefined()
    el.scrollTop = 100
    await wrapper.get('.vl').trigger('scroll')
    expect(wrapper.emitted('reachTop')).toHaveLength(1)
  })

  it('stickToBottom=false 的列表从顶部开始', async () => {
    const wrapper = mountList({ stickToBottom: false })
    await flushPromises()
    expect(renderedIds(wrapper)[0]).toBe('0')
    expect((wrapper.get('.vl').element as HTMLElement).scrollTop).toBe(0)
    expect(lastEvent(wrapper, 'bottom')).toBe(false)
  })

  it('targetKey 跳到指定行并发出 reached', async () => {
    const wrapper = mountList()
    await flushPromises()
    await wrapper.setProps({ targetKey: 'k30' })
    await flushPromises()
    // 放在视口上方约三分之一处（600 × 0.3 = 180）
    expect((wrapper.get('.vl').element as HTMLElement).scrollTop).toBe(30 * 64 - 180)
    expect(wrapper.emitted('reached')?.at(-1)).toEqual(['k30'])
    expect(renderedIds(wrapper)).toContain('30')
    expect(lastEvent(wrapper, 'bottom')).toBe(false)
  })

  it('行高实测到之后按实际高度重算总高度', async () => {
    const wrapper = mountList()
    await flushPromises()
    const last = wrapper.get('[data-key="k59"]').element
    resizeObservers()[0]!([{ target: last, borderBoxSize: [{ blockSize: 100 }] }])
    await nextFrame()
    await flushPromises()
    expect((wrapper.get('.vl-pad').element as HTMLElement).style.height).toBe(`${59 * 64 + 100}px`)
    // 贴底时总高度变了仍贴底
    expect((wrapper.get('.vl').element as HTMLElement).scrollTop).toBe(59 * 64 + 100)
  })

  it('自己滚到底后、scroll 事件到来前行变高了：仍贴底，不当成用户往上翻', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    expect(el.scrollTop).toBe(60 * 64)
    // 最后一行（比如刚发出的图片）先变高，滚动事件随后才到：按位置判断已不在底部
    const pad = wrapper.get('.vl-pad').element as HTMLElement
    pad.style.height = `${59 * 64 + 900}px`
    await wrapper.get('.vl').trigger('scroll')
    resizeObservers()[0]!([{ target: wrapper.get('[data-key="k59"]').element, borderBoxSize: [{ blockSize: 900 }] }])
    await nextFrame()
    await flushPromises()
    expect(el.scrollTop).toBe(59 * 64 + 900)

    // 用户自己往上翻仍然解除跟随
    el.scrollTop = 20 * 64
    await wrapper.get('.vl').trigger('scroll')
    expect(lastEvent(wrapper, 'bottom')).toBe(false)
    await wrapper.setProps({ items: items(61) })
    await flushPromises()
    expect(el.scrollTop).toBe(20 * 64)
  })

  it('卸载时不再回头按行下标取数据，清单和行一起换掉也不报错', async () => {
    const wrapper = mountList()
    await flushPromises()
    await wrapper.setProps({ items: [{ id: 1 }, { id: 2 }] })
    await flushPromises()
    expect(renderedIds(wrapper)).toEqual(['1', '2'])
    expect(() => wrapper.unmount()).not.toThrow()
  })
})
