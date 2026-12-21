/**
 * 桌面端的拖放：Tauri 接管了 WebView 的文件拖放（网页收不到 drop 事件里的文件），改由 tauri://drag-* 事件
 * 告诉前端拖到了哪里、放下了哪些本机路径。位置是窗口内的物理像素，换算成 CSS 像素后判断是否落在目标区域里。
 */
import { onBeforeUnmount, onMounted } from 'vue'
import { isDesktop, listen } from './bridge'

interface DragPayload {
  paths?: string[]
  position?: { x: number; y: number }
}

export interface DesktopDropHandlers {
  /** 目标区域（聊天区）。 */
  target: () => HTMLElement | undefined
  /** 现在能不能往这里发文件（只读会话不能）。 */
  canDrop: () => boolean
  /** 拖着文件进入 / 离开目标区域。 */
  over: (inside: boolean) => void
  /** 在目标区域里放下。 */
  drop: (paths: string[]) => void
}

/** 物理像素的位置是否落在元素里。 */
export function inside(el: HTMLElement | undefined, pos: { x: number; y: number } | undefined, ratio?: number): boolean {
  if (!el || !pos) return false
  const k = ratio ?? (window.devicePixelRatio || 1)
  const r = el.getBoundingClientRect()
  const x = pos.x / k
  const y = pos.y / k
  return x >= r.left && x < r.right && y >= r.top && y < r.bottom
}

/** 在组件里调用：挂载时订阅，卸载时退订；浏览器端什么也不做（拖放由网页事件处理）。 */
export function useDesktopDrop(h: DesktopDropHandlers): void {
  if (!isDesktop()) return
  const offs: Array<() => void> = []
  let alive = true
  let hovering = false
  const set = (v: boolean) => {
    if (v === hovering) return
    hovering = v
    h.over(v)
  }
  const track = (p: DragPayload | null) => set(!!p && h.canDrop() && inside(h.target(), p.position))

  onMounted(async () => {
    const subs = await Promise.all([
      listen<DragPayload>('tauri://drag-enter', track),
      listen<DragPayload>('tauri://drag-over', track),
      listen<null>('tauri://drag-leave', () => set(false)),
      listen<DragPayload>('tauri://drag-drop', (p) => {
        const ok = h.canDrop() && inside(h.target(), p.position)
        set(false)
        if (ok && p.paths?.length) h.drop(p.paths)
      }),
    ]).catch(() => [] as Array<() => void>)
    if (alive) offs.push(...subs)
    else for (const off of subs) off()
  })
  onBeforeUnmount(() => {
    alive = false
    for (const off of offs.splice(0)) off()
  })
}
