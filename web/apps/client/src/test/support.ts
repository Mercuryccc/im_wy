/**
 * 界面单测公用的桩和夹具。jsdom 没有布局（元素尺寸、滚动位置都是 0）也没有 ResizeObserver，
 * 虚拟列表这类依赖布局的组件用 useFakeLayout() 给一个固定视口和可写的滚动位置。
 */
import { afterEach, beforeEach, vi } from 'vitest'
import type { ConvMember, OrgContact } from '@im/protocol'
import type { StoredConversation } from '@im/core'

export interface RoEntry {
  target: Element
  borderBoxSize?: Array<{ blockSize: number }>
}
type RoCallback = (entries: RoEntry[]) => void

const observers: RoCallback[] = []

/** 挂着的 ResizeObserver 回调，按创建顺序（组件里行元素的那个先于视口的那个）。 */
export function resizeObservers(): RoCallback[] {
  return observers
}

const tops = new WeakMap<Element, number>()

/** 固定视口高度；总高度取第一个子元素的 style.height（虚拟列表的占位层）。 */
export function useFakeLayout(viewHeight = 600): void {
  beforeEach(() => {
    observers.length = 0
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(private readonly cb: RoCallback) {
          observers.push(this.cb)
        }
        observe(): void {}
        unobserve(): void {}
        disconnect(): void {}
      },
    )
    vi.spyOn(Element.prototype, 'clientHeight', 'get').mockReturnValue(viewHeight)
    vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockImplementation(function (this: Element) {
      return parseFloat((this.firstElementChild as HTMLElement | null)?.style.height ?? '') || 0
    })
    vi.spyOn(Element.prototype, 'scrollTop', 'get').mockImplementation(function (this: Element) {
      return tops.get(this) ?? 0
    })
    vi.spyOn(Element.prototype, 'scrollTop', 'set').mockImplementation(function (this: Element, value: number) {
      tops.set(this, value)
    })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })
}

/** 等一帧（requestAnimationFrame 在 jsdom 里按定时器触发）。 */
export function nextFrame(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 50))
}

// ---- 夹具 ----

export function contact(partial: Partial<OrgContact> & { id: number; display_name: string }): OrgContact {
  return { username: `IT${String(partial.id).padStart(4, '0')}`, pinyin: partial.display_name, pinyin_initials: 'x', ...partial }
}

export function member(userId: number, name: string, role = 'member'): ConvMember {
  return { user: { id: userId, display_name: name }, role }
}

export function conv(partial: Partial<StoredConversation> & { id: number }): StoredConversation {
  return { type: 'group', max_seq: 0, ...partial }
}

const mounted: Array<{ unmount: () => void }> = []

/** 登记挂载的组件，测试结束后统一卸载（浮层经 Teleport 留在 body 里的节点也随之清掉）。 */
export function track<T extends { unmount: () => void }>(wrapper: T): T {
  mounted.push(wrapper)
  return wrapper
}

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
})

// jsdom 没有 scrollIntoView（搜索列表把选中项滚到视野里时用到）
Object.defineProperty(Element.prototype, 'scrollIntoView', { value: () => {}, configurable: true, writable: true })
