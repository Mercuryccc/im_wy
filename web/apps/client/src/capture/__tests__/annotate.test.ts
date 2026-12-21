// @vitest-environment node
// 截图标注的几何与取色：箭头形状、马赛克经过的格子、格子平均色。画到画布上的部分在浏览器里看。
import { describe, expect, it } from 'vitest'
import { arrowShape, cellColor, cellKey, cellsAlong, lineHeight } from '../annotate'

describe('截图标注', () => {
  it('箭头：尖在终点，杆停在箭头里面；线宽 4 时箭头长宽 18（原型）', () => {
    const { end, head } = arrowShape({ x: 0, y: 0 }, { x: 100, y: 0 }, 4)
    expect(head[0]).toEqual({ x: 100, y: 0 })
    expect(head[1]).toEqual({ x: 82, y: 9 })
    expect(head[2]).toEqual({ x: 82, y: -9 })
    expect(end.x).toBeCloseTo(85.6)
    expect(end.y).toBeCloseTo(0)
  })

  it('箭头比箭头还短时箭头缩到整段长', () => {
    const { head } = arrowShape({ x: 0, y: 0 }, { x: 0, y: 10 }, 4)
    expect(head[1].y).toBeCloseTo(0)
    expect(head[2].y).toBeCloseTo(0)
  })

  it('马赛克：笔刷经过的格子（格子中心在笔刷半径内），不出截图左上', () => {
    // 一个点、半径 10、格子 10：中心 (5,5) (15,5) (5,15) (15,15) 离 (10,10) 都约 7.07
    expect(cellsAlong({ x: 10, y: 10 }, { x: 10, y: 10 }, 10, 10)).toEqual([
      [0, 0],
      [1, 0],
      [0, 1],
      [1, 1],
    ])
    // 一条横线经过同一行的格子
    const row = cellsAlong({ x: 0, y: 25 }, { x: 40, y: 25 }, 4, 10)
    expect(row).toEqual([
      [0, 2],
      [1, 2],
      [2, 2],
      [3, 2],
    ])
    expect(cellsAlong({ x: 0, y: 0 }, { x: 0, y: 0 }, 6, 10).every(([i, j]) => i >= 0 && j >= 0)).toBe(true)
  })

  it('格子平均色；超出截图的部分不算', () => {
    // 3 × 2 的截图：左边一列红、其余蓝
    const w = 3
    const rgba = new Uint8ClampedArray(w * 2 * 4)
    for (let y = 0; y < 2; y++) {
      for (let x = 0; x < w; x++) rgba.set(x === 0 ? [200, 0, 0, 255] : [0, 0, 100, 255], (y * w + x) * 4)
    }
    expect(cellColor(rgba, w, 2, 0, 0, 2)).toBe('rgb(100,0,50)')
    expect(cellColor(rgba, w, 2, 1, 0, 2)).toBe('rgb(0,0,100)')
  })

  it('格子编号与行高', () => {
    const key = cellKey(7, 3)
    expect([key % 65536, Math.floor(key / 65536)]).toEqual([7, 3])
    expect(lineHeight(22)).toBe(32)
  })
})
