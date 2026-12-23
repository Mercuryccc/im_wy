/**
 * 窗口档位（规范「分辨率适配」）：按窗口的逻辑宽度分，不看屏幕本身的像素。
 * - narrow（窄于 1440）：先收起右侧信息栏，再收窄二级栏；最小窗口 1280×720 走这一档。
 * - base：1K 布局（1920×1080），也是 4K 屏按 200% 缩放时的布局。
 * - wide（2400 及以上）：2K 布局（2560×1440），也是 4K 屏按 150% 缩放时的布局。
 * 字号、控件高度和圆角各档相同，多出的空间用来加宽各栏、多显示内容。
 */
import { computed, ref } from 'vue'

export type Tier = 'narrow' | 'base' | 'wide'

export const NARROW_BELOW = 1440
export const WIDE_FROM = 2400

export function tierOf(width: number): Tier {
  return width < NARROW_BELOW ? 'narrow' : width >= WIDE_FROM ? 'wide' : 'base'
}

const width = ref(window.innerWidth)
window.addEventListener('resize', () => (width.value = window.innerWidth))

export const tier = computed(() => tierOf(width.value))
