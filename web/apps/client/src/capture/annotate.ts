/**
 * 截图标注（原型 Screenshot 的工具条与属性条，「截图、标注与桌面端文件集成」）：矩形、箭头、文字、马赛克。
 *
 * 标注的坐标是遮罩窗口里的 CSS 像素（与选区一致），画在一块与截图同样大小（物理像素）的画布上，
 * 发送、保存、复制时与截图一起按选区裁出。颜色固定用浅色外观的取值（原型 .swc i[data-theme=light]），
 * 深色外观下截出的图也一样。
 * 线宽、字号、笔刷的像素值原型没给（待确认）：矩形边框“中”= 3（原型 .anb），文字“中”= 22（原型 .ant）。
 */

export type Tool = 'rect' | 'arrow' | 'text' | 'mosaic'
/** 细 / 中 / 粗，或 小 / 中 / 大。 */
export type Level = 0 | 1 | 2
export type ColorKey = 'r' | 'o' | 'b' | 'g' | 'k'

export const TOOLS: Array<{ tool: Tool; name: string }> = [
  { tool: 'rect', name: '矩形' },
  { tool: 'arrow', name: '箭头' },
  { tool: 'text', name: '文字' },
  { tool: 'mosaic', name: '马赛克' },
]
export const LEVELS: readonly Level[] = [0, 1, 2]
export const WIDTH_NAMES = ['细', '中', '粗'] as const
export const SIZE_NAMES = ['小', '中', '大'] as const
/** 颜色按钮与对应的颜色变量（原型 k-r / k-o / k-b / k-g / k-k）。 */
export const COLORS: Array<{ key: ColorKey; name: string; token: string }> = [
  { key: 'r', name: '红色', token: '--bad' },
  { key: 'o', name: '橙色', token: '--warn' },
  { key: 'b', name: '蓝色', token: '--bl' },
  { key: 'g', name: '绿色', token: '--ok' },
  { key: 'k', name: '黑色', token: '--ink' },
]

/** 矩形、箭头的线宽（CSS 像素）。 */
export const LINE_WIDTHS: Record<Level, number> = { 0: 2, 1: 3, 2: 5 }
/** 文字的字号（CSS 像素），行高按原型 22 / 32 的比例。 */
export const FONT_SIZES: Record<Level, number> = { 0: 16, 1: 22, 2: 30 }
/** 马赛克笔刷的直径（CSS 像素）。 */
export const BRUSHES: Record<Level, number> = { 0: 16, 1: 28, 2: 44 }
/** 马赛克格子的边长（CSS 像素）。 */
export const MOSAIC_CELL = 10
/** 文字底色左右的留白（原型 .ant：padding 0 6）。 */
export const TEXT_PAD = 6

export const lineHeight = (size: number): number => Math.round((size * 32) / 22)

export interface Point {
  x: number
  y: number
}

export type Mark =
  | { kind: 'rect'; x: number; y: number; w: number; h: number; color: string; width: number }
  | { kind: 'arrow'; from: Point; to: Point; color: string; width: number }
  | { kind: 'text'; x: number; y: number; text: string; color: string; size: number }
  /** 马赛克：截图像素里的格子（边长 cell）→ 格子的平均色。 */
  | { kind: 'mosaic'; cell: number; cells: Map<number, string> }

/** 浅色外观的取值：标注颜色、文字底色、字体。 */
export interface Palette {
  colors: Record<ColorKey, string>
  sheet: string
  font: string
}

/** 箭头：杆从起点画到箭头底边，箭头是实心三角（原型箭头标注：线宽 4、箭头长宽约 18）。 */
export function arrowShape(from: Point, to: Point, width: number): { end: Point; head: [Point, Point, Point] } {
  const dx = to.x - from.x
  const dy = to.y - from.y
  const len = Math.hypot(dx, dy) || 1
  const [ux, uy] = [dx / len, dy / len]
  const l = Math.min(6 + width * 3, len)
  const half = l / 2
  const base = { x: to.x - ux * l, y: to.y - uy * l }
  return {
    end: { x: to.x - ux * l * 0.8, y: to.y - uy * l * 0.8 },
    head: [to, { x: base.x - uy * half, y: base.y + ux * half }, { x: base.x + uy * half, y: base.y - ux * half }],
  }
}

/** 点到线段的距离。 */
function distance(p: Point, a: Point, b: Point): number {
  const [dx, dy] = [b.x - a.x, b.y - a.y]
  const l2 = dx * dx + dy * dy
  const t = l2 ? Math.min(1, Math.max(0, ((p.x - a.x) * dx + (p.y - a.y) * dy) / l2)) : 0
  return Math.hypot(p.x - (a.x + t * dx), p.y - (a.y + t * dy))
}

/** 笔刷从 a 拖到 b（截图像素）经过的格子：格子中心离这段线不超过笔刷半径。返回 [列, 行]。 */
export function cellsAlong(a: Point, b: Point, radius: number, cell: number): Array<[number, number]> {
  const out: Array<[number, number]> = []
  const i0 = Math.floor((Math.min(a.x, b.x) - radius) / cell)
  const i1 = Math.floor((Math.max(a.x, b.x) + radius) / cell)
  const j0 = Math.floor((Math.min(a.y, b.y) - radius) / cell)
  const j1 = Math.floor((Math.max(a.y, b.y) + radius) / cell)
  for (let j = Math.max(0, j0); j <= j1; j++) {
    for (let i = Math.max(0, i0); i <= i1; i++) {
      if (distance({ x: (i + 0.5) * cell, y: (j + 0.5) * cell }, a, b) <= radius) out.push([i, j])
    }
  }
  return out
}

/** 格子在截图（RGBA）里的平均色；格子超出截图的部分不算。 */
export function cellColor(rgba: Uint8ClampedArray, width: number, height: number, i: number, j: number, cell: number): string {
  let [r, g, b, n] = [0, 0, 0, 0]
  const [x1, y1] = [Math.min(width, (i + 1) * cell), Math.min(height, (j + 1) * cell)]
  for (let y = j * cell; y < y1; y++) {
    for (let x = i * cell; x < x1; x++) {
      const o = (y * width + x) * 4
      r += rgba[o]!
      g += rgba[o + 1]!
      b += rgba[o + 2]!
      n++
    }
  }
  return n ? `rgb(${Math.round(r / n)},${Math.round(g / n)},${Math.round(b / n)})` : 'rgb(0,0,0)'
}

/** 马赛克格子的编号（同一笔里每个格子只算一次）。 */
export const cellKey = (i: number, j: number): number => j * 65536 + i

/**
 * 把标注画到画布上（画布与截图一样大，k = 截图像素 ÷ CSS 像素）。先清空，按顺序画，后画的盖住先画的。
 */
export function drawMarks(ctx: CanvasRenderingContext2D, marks: readonly Mark[], kx: number, ky: number, palette: Palette): void {
  ctx.setTransform(1, 0, 0, 1, 0, 0)
  ctx.clearRect(0, 0, ctx.canvas.width, ctx.canvas.height)
  for (const m of marks) {
    if (m.kind === 'mosaic') {
      ctx.setTransform(1, 0, 0, 1, 0, 0)
      for (const [key, color] of m.cells) {
        ctx.fillStyle = color
        ctx.fillRect((key % 65536) * m.cell, Math.floor(key / 65536) * m.cell, m.cell, m.cell)
      }
      continue
    }
    ctx.setTransform(kx, 0, 0, ky, 0, 0)
    if (m.kind === 'rect') {
      // 与原型 .anb 一样边框画在矩形里面
      const inset = m.width / 2
      ctx.lineWidth = m.width
      ctx.strokeStyle = m.color
      ctx.beginPath()
      ctx.roundRect(m.x + inset, m.y + inset, Math.max(0, m.w - m.width), Math.max(0, m.h - m.width), 4)
      ctx.stroke()
    } else if (m.kind === 'arrow') {
      const { end, head } = arrowShape(m.from, m.to, m.width)
      ctx.lineWidth = m.width
      ctx.lineCap = 'round'
      ctx.strokeStyle = m.color
      ctx.fillStyle = m.color
      ctx.beginPath()
      ctx.moveTo(m.from.x, m.from.y)
      ctx.lineTo(end.x, end.y)
      ctx.stroke()
      ctx.beginPath()
      ctx.moveTo(head[0].x, head[0].y)
      ctx.lineTo(head[1].x, head[1].y)
      ctx.lineTo(head[2].x, head[2].y)
      ctx.closePath()
      ctx.fill()
    } else {
      // 与原型 .ant 一样：底色 --sheet、左右留白 6、圆角 4、粗体
      const lh = lineHeight(m.size)
      ctx.font = `700 ${m.size}px ${palette.font}`
      ctx.textBaseline = 'middle'
      const w = ctx.measureText(m.text).width + TEXT_PAD * 2
      ctx.fillStyle = palette.sheet
      ctx.beginPath()
      ctx.roundRect(m.x, m.y, w, lh, 4)
      ctx.fill()
      ctx.fillStyle = m.color
      ctx.fillText(m.text, m.x + TEXT_PAD, m.y + lh / 2)
    }
  }
  ctx.setTransform(1, 0, 0, 1, 0, 0)
}
