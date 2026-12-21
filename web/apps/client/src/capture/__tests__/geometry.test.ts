import { describe, expect, it } from 'vitest'
import { fromPoints, handlePoint, move, resize, shotName, toolbarAt, toPixels } from '../geometry'

const screen = { w: 1920, h: 1080 }

describe('截图选区', () => {
  it('往任意方向拖都得到正的矩形，出屏幕的部分截掉', () => {
    expect(fromPoints(500, 400, 200, 100, screen)).toEqual({ x: 200, y: 100, w: 300, h: 300 })
    expect(fromPoints(1800, 1000, 2100, -50, screen)).toEqual({ x: 1800, y: 0, w: 120, h: 1000 })
  })

  it('拉伸点只动所在的边，拖过对边时翻转', () => {
    const r = { x: 100, y: 100, w: 200, h: 100 }
    expect(resize(r, 'se', 50, 20, screen)).toEqual({ x: 100, y: 100, w: 250, h: 120 })
    expect(resize(r, 'n', 30, -40, screen)).toEqual({ x: 100, y: 60, w: 200, h: 140 })
    expect(resize(r, 'w', 300, 0, screen)).toEqual({ x: 300, y: 100, w: 100, h: 100 })
  })

  it('移动时大小不变、不出屏幕', () => {
    expect(move({ x: 100, y: 100, w: 200, h: 100 }, -500, 2000, screen)).toEqual({ x: 0, y: 980, w: 200, h: 100 })
  })

  it('拉伸点在四角和四边中点', () => {
    const r = { x: 10, y: 20, w: 100, h: 50 }
    expect(handlePoint(r, 'nw')).toEqual({ x: 10, y: 20 })
    expect(handlePoint(r, 's')).toEqual({ x: 60, y: 70 })
    expect(handlePoint(r, 'e')).toEqual({ x: 110, y: 45 })
  })
})

describe('工具条位置', () => {
  const bar = { w: 400, h: 48 }

  it('右对齐选区、在选区下方 8', () => {
    expect(toolbarAt({ x: 240, y: 222, w: 1240, h: 446 }, bar, screen)).toEqual({ x: 1080, y: 676 })
  })

  it('下方放不下放上方，都放不下放在选区里，左右不出屏幕', () => {
    expect(toolbarAt({ x: 0, y: 500, w: 100, h: 560 }, bar, screen)).toEqual({ x: 8, y: 444 })
    expect(toolbarAt({ x: 0, y: 0, w: 1920, h: 1080 }, bar, screen)).toEqual({ x: 1512, y: 1024 })
  })
})

describe('换算成截图像素', () => {
  it('150% 缩放：CSS 像素乘 1.5，四条边各自取整', () => {
    const image = { w: 2880, h: 1620 }
    expect(toPixels({ x: 10.2, y: 20, w: 100.5, h: 33.3 }, 1.5, 1.5, image)).toEqual({ x: 15, y: 30, w: 151, h: 50 })
  })

  it('不超出截图', () => {
    expect(toPixels({ x: 1900, y: 1000, w: 30, h: 90 }, 1, 1, screen)).toEqual({ x: 1900, y: 1000, w: 20, h: 80 })
  })
})

it('保存的文件名：年-月-日 时.分', () => {
  expect(shotName(new Date(2026, 11, 5, 9, 7))).toBe('2026-12-05 09.07')
})
