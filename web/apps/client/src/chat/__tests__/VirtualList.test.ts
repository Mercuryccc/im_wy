import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h, shallowRef, watch, type DefineComponent } from 'vue'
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
  floating?: (item: Item) => boolean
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

  it('不满一屏时说一声，每次重新排都说；满了就不说', async () => {
    const wrapper = mountList({ items: items(3) })
    await flushPromises()
    expect(wrapper.emitted('short')).toHaveLength(1)
    await wrapper.setProps({ items: items(9) }) // 576 像素，视口 600
    await flushPromises()
    expect(wrapper.emitted('short')).toHaveLength(2)
    await wrapper.setProps({ items: items(10) })
    await flushPromises()
    expect(wrapper.emitted('short')).toHaveLength(2)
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

  it('慢慢往上翻一点就不再跟随，不等离开底部多远；回到底部又跟随；内容变矮不算往上翻', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    const to = async (top: number, count: number) => {
      el.scrollTop = top
      await wrapper.get('.vl').trigger('scroll')
      await wrapper.setProps({ items: items(count) })
      await flushPromises()
      return el.scrollTop
    }
    const bottom = 60 * 64 - 600
    expect(await to(bottom, 60)).toBe(60 * 64) // 正好在最底部：浏览器自己收的，照样贴底
    await to(bottom, 60)
    el.scrollTop = bottom
    await wrapper.get('.vl').trigger('scroll')
    expect(await to(bottom - 3, 61)).toBe(bottom - 3)
    // 离底部再近也没跟着走，就不能说在底部，不然新消息没有提示
    el.scrollTop = 61 * 64 - 600 - 20
    await wrapper.get('.vl').trigger('scroll')
    el.scrollTop -= 3
    await wrapper.get('.vl').trigger('scroll')
    expect(lastEvent(wrapper, 'bottom')).toBe(false)
    expect(await to(61 * 64 - 600, 62)).toBe(62 * 64)
    // 刚滚过、scroll 事件还没到就来了新内容：不放回滚之前的地方
    el.scrollTop = 20 * 64
    await wrapper.setProps({ items: items(63) })
    await flushPromises()
    expect(el.scrollTop).toBe(20 * 64)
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

  it('翻到顶时取回更早的一页，同一刻列表又更新一次：原来最上面那行仍停在原处', async () => {
    const list = shallowRef(items(60))
    let again = true
    const Host = defineComponent(() => {
      watch(
        list,
        () => {
          if (again) list.value = [...list.value]
          again = false
        },
        { flush: 'post' },
      )
      return () => h(List, { items: list.value, itemKey: key, estimate: 64 }, { default: () => h('div') })
    })
    const wrapper = track(mount(Host, { attachTo: document.body }))
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    el.scrollTop = 0
    await wrapper.get('.vl').trigger('scroll')

    const older = Array.from({ length: 50 }, (_, i) => ({ id: i - 50 }))
    list.value = [...older, ...list.value]
    await flushPromises()
    expect(again).toBe(false)
    expect(el.scrollTop).toBe(50 * 64)
  })

  it('最上面是日期分隔条时，更早的消息插到它下面，原来的第一条消息仍停在原处', async () => {
    const date = { id: 999 }
    const wrapper = mountList({ items: [date, ...items(60)], floating: (item: Item) => item.id === 999 })
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    el.scrollTop = 0
    await wrapper.get('.vl').trigger('scroll')

    const older = Array.from({ length: 50 }, (_, i) => ({ id: i - 50 }))
    await wrapper.setProps({ items: [date, ...older, ...items(60)] })
    await flushPromises()
    expect(el.scrollTop).toBe(50 * 64)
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

  it('跳到最后一行后正好在最底部：接着来的照样跟随；行高才量出来时不跟着走；跳到中间的不跟随', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    const jump = async (targetKey: string) => {
      await wrapper.setProps({ targetKey })
      await flushPromises()
      return el.scrollTop
    }
    const at = await jump('k59')
    resizeObservers()[0]!([{ target: wrapper.get('[data-key="k59"]').element, borderBoxSize: [{ blockSize: 90 }] }])
    await nextFrame()
    await flushPromises()
    expect([el.scrollTop, lastEvent(wrapper, 'bottom')]).toEqual([at, true])
    await wrapper.setProps({ items: items(61) })
    await flushPromises()
    expect(el.scrollTop).toBe(61 * 64 + 26)
    const middle = await jump('k30')
    await wrapper.setProps({ items: items(62) })
    await flushPromises()
    expect([el.scrollTop, lastEvent(wrapper, 'bottom')]).toEqual([middle, false])
  })

  it('跳到倒数第几条后，换一份内容相同的、下面的行才量出更高：要找的那条不动；用户滚过就不再管它', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    const grow = async (key: string, blockSize: number) => {
      resizeObservers()[0]!([{ target: wrapper.get(`[data-key="${key}"]`).element, borderBoxSize: [{ blockSize }] }])
      await nextFrame()
      await flushPromises()
      return el.scrollTop
    }
    await wrapper.setProps({ targetKey: 'k55' })
    await flushPromises()
    const at = 55 * 64 - 180
    expect(el.scrollTop).toBe(at)
    await wrapper.setProps({ items: items(60) }) // 成员、已读回来了
    await flushPromises()
    expect(await grow('k57', 900)).toBe(at)
    expect(await grow('k54', 100)).toBe(at + 36) // 上面的变高了，跟着往下
    el.scrollTop = 52 * 64
    await wrapper.get('.vl').trigger('scroll')
    expect(await grow('k57', 1000)).toBe(52 * 64)
  })

  it('跳到最后一行，量出更高以后再来一条：仍跟随', async () => {
    const wrapper = mountList()
    await flushPromises()
    await wrapper.setProps({ targetKey: 'k59' })
    await flushPromises()
    await wrapper.setProps({ items: items(60) })
    resizeObservers()[0]!([{ target: wrapper.get('[data-key="k59"]').element, borderBoxSize: [{ blockSize: 300 }] }])
    await nextFrame()
    await flushPromises()
    await wrapper.setProps({ items: items(61) })
    await flushPromises()
    expect((wrapper.get('.vl').element as HTMLElement).scrollTop).toBe(60 * 64 + 300)
  })

  it('跳到最后一行，它变高了、还没重新布局时又来一条：也跟随', async () => {
    const wrapper = mountList()
    await flushPromises()
    await wrapper.setProps({ targetKey: 'k59' })
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    const pad = el.scrollHeight
    Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => pad + 600 }) // 这一行伸到外面
    await wrapper.setProps({ items: items(61) })
    delete (el as unknown as Record<string, unknown>).scrollHeight
    resizeObservers()[0]!([{ target: wrapper.get('[data-key="k59"]').element, borderBoxSize: [{ blockSize: 664 }] }])
    await nextFrame()
    await flushPromises()
    expect(el.scrollTop).toBe(60 * 64 + 664)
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

  it('上方的卡片一缩一伸：变高时位置被浏览器往上收，下一帧之前又变矮了，仍贴底', async () => {
    const wrapper = mountList()
    await flushPromises()
    const el = wrapper.get('.vl').element as HTMLElement
    const [, resized] = resizeObservers()
    const height = (h: number) => {
      vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(h)
      el.scrollTop = Math.min(el.scrollTop, 60 * 64 - h)
      resized!([])
    }
    height(600)
    await nextFrame()
    height(700)
    height(500)
    await nextFrame()
    await flushPromises()
    expect(el.scrollTop).toBe(60 * 64)
    expect(lastEvent(wrapper, 'bottom')).toBe(true)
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
