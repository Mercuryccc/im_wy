/**
 * @im/ui：设计令牌 + 基础组件。
 *
 * 颜色一律取自 tokens.css 的变量，不允许写死色值（本交付项验收项）；
 * 组件只负责基础形态，业务界面在 acct-core-login 起（client）、admin-web-shell 起（admin）组装。
 */
export { default as ImAvatar } from './components/ImAvatar.vue'
export { default as ImMessageBubble } from './components/ImMessageBubble.vue'
export { default as ImEmpty } from './components/ImEmpty.vue'
export { default as ImLoading } from './components/ImLoading.vue'
export { default as ImAlert } from './components/ImAlert.vue'
export { default as ImThemeToggle } from './components/ImThemeToggle.vue'
export { initTheme, setThemeMode, themeMode, resolvedTheme } from './theme'
export type { ThemeMode, ResolvedTheme } from './theme'
export { avatarColorVar, avatarInitial } from './avatar'
