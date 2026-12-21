// @vitest-environment node
// 桌面端拖放：Tauri 给的是窗口内的物理像素，要按缩放比例换成 CSS 像素再判断落点。
import { describe, expect, it } from 'vitest'
import { inside } from '../drop'

describe('拖放位置', () => {
  it('物理像素按缩放比例换算后判断是否落在区域里', () => {
    const el = { getBoundingClientRect: () => ({ left: 100, top: 50, right: 500, bottom: 450 }) } as unknown as HTMLElement
    expect(inside(el, { x: 151, y: 76 }, 1.5)).toBe(true) // 100.7, 50.7
    expect(inside(el, { x: 149, y: 76 }, 1.5)).toBe(false) // 99.3
    expect(inside(el, { x: 450, y: 400 }, 1)).toBe(true)
    expect(inside(el, { x: 750, y: 600 }, 1.5)).toBe(false) // 500 是右边界，不算在里面
    expect(inside(undefined, { x: 1, y: 1 })).toBe(false)
  })
})
