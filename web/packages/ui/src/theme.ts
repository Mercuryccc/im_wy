/**
 * 主题（前端工程骨架交付项）：浅色 / 深色 / 跟随系统。
 *
 * 令牌挂在 <html data-theme="…"> 上；Element Plus 的暗色基线用 html.dark
 * （见 element.css 说明）。偏好存 localStorage（界面偏好不是聊天数据，
 * 计划只禁止浏览器端把消息写进本地存储）。
 */
import { reactive } from 'vue'

export type ThemeMode = 'light' | 'dark' | 'system'
export type ResolvedTheme = 'light' | 'dark'

const STORAGE_KEY = 'im.theme'

const state = reactive({
  mode: 'system' as ThemeMode,
})

let media: MediaQueryList | null = null

export function resolvedTheme(): ResolvedTheme {
  if (state.mode === 'system') {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  }
  return state.mode
}

function apply(): void {
  const resolved = resolvedTheme()
  const root = document.documentElement
  root.dataset.theme = resolved
  root.classList.toggle('dark', resolved === 'dark')
}

/** 在应用入口调用一次；跟随系统时监听系统主题变化。 */
export function initTheme(): void {
  const saved = localStorage.getItem(STORAGE_KEY)
  if (saved === 'light' || saved === 'dark' || saved === 'system') {
    state.mode = saved
  }
  media = window.matchMedia('(prefers-color-scheme: dark)')
  media.addEventListener('change', () => {
    if (state.mode === 'system') apply()
  })
  // 同一个浏览器里的其他页面（客户端、管理后台、桌面端小窗口）改了外观，这里跟着变
  window.addEventListener('storage', (e) => {
    const next = e.newValue
    if (e.key !== STORAGE_KEY || (next !== 'light' && next !== 'dark' && next !== 'system')) return
    state.mode = next
    apply()
  })
  apply()
}

export function setThemeMode(mode: ThemeMode): void {
  state.mode = mode
  localStorage.setItem(STORAGE_KEY, mode)
  apply()
}

export const themeMode = state
