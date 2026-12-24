/**
 * 屏幕的像素倍数（Windows 缩放 150% 时是 1.5）：把窗口拖到缩放不同的显示器、改系统缩放时跟着变。
 * 画布按它定像素，不跟着变就会发糊。这时窗口的逻辑大小可能没变，不会有 resize 事件，所以听媒体查询。
 */
import { ref } from 'vue'

export const dpr = ref(window.devicePixelRatio || 1)

function listen(): void {
  window.matchMedia(`(resolution: ${dpr.value}dppx)`).addEventListener(
    'change',
    () => {
      dpr.value = window.devicePixelRatio || 1
      listen()
    },
    { once: true },
  )
}
listen()
