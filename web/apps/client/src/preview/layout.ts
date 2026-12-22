/** PDF 页面的排布：算出每页的位置，只画看得到的几页。页数可能上千，查找用二分。 */

export interface Size {
  width: number
  height: number
}

export interface Layout {
  /** 每页上边的位置。 */
  tops: number[]
  heights: number[]
  total: number
}

export function layout(sizes: Size[], scale: number, gap: number, start = 0): Layout {
  const tops: number[] = []
  const heights: number[] = []
  let y = start
  for (const s of sizes) {
    const h = Math.round(s.height * scale)
    tops.push(y)
    heights.push(h)
    y += h + gap
  }
  return { tops, heights, total: y }
}

/** 上边不晚于 y 的最后一页（从 0 数）。 */
export function pageAt(l: Layout, y: number): number {
  let lo = 0
  let hi = l.tops.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (l.tops[mid]! <= y) lo = mid
    else hi = mid - 1
  }
  return lo
}

/** 窗口里看得到的页，上下各多留 extra 像素。 */
export function pagesIn(l: Layout, top: number, height: number, extra: number): number[] {
  if (!l.tops.length || height <= 0) return []
  const out: number[] = []
  const end = top + height + extra
  for (let i = pageAt(l, top - extra); i < l.tops.length && l.tops[i]! < end; i++) {
    if (l.tops[i]! + l.heights[i]! > top - extra) out.push(i)
  }
  return out
}

/** 画布的像素倍数：按屏幕缩放放大，单页最多 1600 万像素，免得放大后占满内存。 */
export function pixelRatio(width: number, height: number, dpr: number, max = 16_000_000): number {
  return Math.min(dpr, Math.sqrt(max / Math.max(1, width * height)))
}
