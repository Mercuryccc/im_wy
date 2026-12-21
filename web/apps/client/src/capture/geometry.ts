/**
 * 截图遮罩页的几何计算（「截图、标注与桌面端文件集成」）：框选、拉伸、移动选区，放工具条，换算成截图像素。
 * 坐标都是遮罩窗口里的 CSS 像素；截图本身是物理像素，按“截图宽 ÷ 窗口宽”换算（缩放比例不同的显示器各自换算）。
 */

export interface Rect {
  x: number
  y: number
  w: number
  h: number
}

export interface Size {
  w: number
  h: number
}

/** 选区的 8 个拉伸点：四角和四边中点。 */
export const HANDLES = ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w'] as const
export type Handle = (typeof HANDLES)[number]

const clamp = (v: number, lo: number, hi: number): number => Math.min(Math.max(v, lo), hi)

/** 由两条对边得到矩形：拖过对边时自动翻转，并限制在屏幕内。 */
function fromEdges(l: number, t: number, r: number, b: number, bounds: Size): Rect {
  const x0 = clamp(Math.min(l, r), 0, bounds.w)
  const x1 = clamp(Math.max(l, r), 0, bounds.w)
  const y0 = clamp(Math.min(t, b), 0, bounds.h)
  const y1 = clamp(Math.max(t, b), 0, bounds.h)
  return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 }
}

/** 框选：从按下的点拖到当前点。 */
export function fromPoints(ax: number, ay: number, bx: number, by: number, bounds: Size): Rect {
  return fromEdges(ax, ay, bx, by, bounds)
}

/** 拖动拉伸点：只动这个点所在的边。 */
export function resize(r: Rect, handle: Handle, dx: number, dy: number, bounds: Size): Rect {
  let [l, t, rr, b] = [r.x, r.y, r.x + r.w, r.y + r.h]
  if (handle.includes('w')) l += dx
  if (handle.includes('e')) rr += dx
  if (handle.includes('n')) t += dy
  if (handle.includes('s')) b += dy
  return fromEdges(l, t, rr, b, bounds)
}

/** 拖动整个选区：大小不变，不出屏幕。 */
export function move(r: Rect, dx: number, dy: number, bounds: Size): Rect {
  return { ...r, x: clamp(r.x + dx, 0, bounds.w - r.w), y: clamp(r.y + dy, 0, bounds.h - r.h) }
}

/** 拉伸点的中心位置。 */
export function handlePoint(r: Rect, handle: Handle): { x: number; y: number } {
  const x = handle.includes('w') ? r.x : handle.includes('e') ? r.x + r.w : r.x + r.w / 2
  const y = handle.includes('n') ? r.y : handle.includes('s') ? r.y + r.h : r.y + r.h / 2
  return { x, y }
}

export function inside(r: Rect, x: number, y: number): boolean {
  return x >= r.x && x <= r.x + r.w && y >= r.y && y <= r.y + r.h
}

/** 两层工具条（工具条和属性条）离选区和屏幕边的距离（原型：选区下方 8）。 */
const GAP = 8

/**
 * 工具条放哪（左上角）：右边与选区对齐、在选区下方；下方放不下放上方，都放不下放在选区里面的右下角。
 * 左右不出屏幕。
 */
export function toolbarAt(r: Rect, bar: Size, bounds: Size): { x: number; y: number } {
  const x = clamp(r.x + r.w - bar.w, GAP, Math.max(GAP, bounds.w - bar.w - GAP))
  const below = r.y + r.h + GAP
  if (below + bar.h <= bounds.h - GAP) return { x, y: below }
  const above = r.y - GAP - bar.h
  if (above >= GAP) return { x, y: above }
  return { x, y: Math.max(GAP, r.y + r.h - GAP - bar.h) }
}

/** 选区换算成截图里的像素区域（k = 截图宽 ÷ 窗口宽）；四条边各自取整，相邻选区不会差一像素。 */
export function toPixels(r: Rect, kx: number, ky: number, image: Size): Rect {
  const l = clamp(Math.round(r.x * kx), 0, image.w)
  const t = clamp(Math.round(r.y * ky), 0, image.h)
  const rr = clamp(Math.round((r.x + r.w) * kx), 0, image.w)
  const b = clamp(Math.round((r.y + r.h) * ky), 0, image.h)
  return { x: l, y: t, w: rr - l, h: b - t }
}

/** 保存的文件名：2026-12-21 10.42（原型的写法，冒号不能出现在 Windows 文件名里）。 */
export function shotName(d: Date): string {
  const p = (n: number): string => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}.${p(d.getMinutes())}`
}
