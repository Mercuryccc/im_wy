import { describe, expect, it } from 'vitest'
import { layout, pageAt, pagesIn, pixelRatio } from '../layout'

const A4 = { width: 600, height: 800 }

describe('PDF 页面排布', () => {
  it('按缩放算每页位置，横竖混排也对得上', () => {
    const l = layout([A4, { width: 800, height: 600 }, A4], 0.5, 16, 20)
    expect(l).toEqual({ tops: [20, 436, 752], heights: [400, 300, 400], total: 1168 })
    expect([0, 435, 436, 5000].map((y) => pageAt(l, y))).toEqual([0, 0, 1, 2])
  })

  it('一千页里只给出看得到的几页', () => {
    const l = layout(Array.from({ length: 1000 }, () => A4), 1, 16)
    expect(pagesIn(l, 0, 900, 0)).toEqual([0, 1])
    expect(pagesIn(l, 816 * 500 + 10, 700, 0)).toEqual([500])
    expect(pagesIn(l, 816 * 500 + 10, 700, 400)).toEqual([499, 500, 501])
    // 正好停在两页之间的空白里
    expect(pagesIn(l, 802, 10, 0)).toEqual([])
    expect(pagesIn(layout([], 1, 16), 0, 900, 0)).toEqual([])
  })

  it('放得很大时降低画布倍数，单页不超过 1600 万像素', () => {
    expect(pixelRatio(800, 1100, 2)).toBe(2)
    const r = pixelRatio(3200, 4400, 2)
    expect(3200 * r * 4400 * r).toBeCloseTo(16_000_000, 0)
  })
})
