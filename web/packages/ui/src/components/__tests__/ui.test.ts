import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import {
  ImAlert,
  ImAvatar,
  ImEmpty,
  ImLoading,
  ImMessageBubble,
  initTheme,
  setThemeMode,
  themeMode,
} from '../../index'

beforeEach(() => {
  // jsdom 没有实现 matchMedia，补一个最小桩（跟随系统用）
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      addEventListener() {},
      removeEventListener() {},
    }),
  })
  localStorage.clear()
  setThemeMode('light')
})

describe('主题', () => {
  it('initTheme 默认跟随系统，令牌挂在 html 根元素上', () => {
    localStorage.setItem('im.theme', 'system')
    initTheme()
    expect(themeMode.mode).toBe('system')
    expect(['light', 'dark']).toContain(document.documentElement.dataset.theme)
  })

  it('切到深色后根元素带 data-theme=dark 与 dark 类', () => {
    setThemeMode('dark')
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(localStorage.getItem('im.theme')).toBe('dark')
  })

  it('切回浅色清掉 dark 类', () => {
    setThemeMode('light')
    expect(document.documentElement.dataset.theme).toBe('light')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })
})

describe('基础组件', () => {
  it('头像按姓名取规范色板变量，同姓名同色', () => {
    const a = mount(ImAvatar, { props: { name: '李娜' } })
    const b = mount(ImAvatar, { props: { name: '李娜' } })
    const styleOf = (w: ReturnType<typeof mount>) =>
      (w.get('.im-avatar').attributes('style') ?? '')
    expect(styleOf(a)).toMatch(/--av-\d+/)
    expect(styleOf(a)).toBe(styleOf(b))
    // AI 头像走琥珀令牌
    const ai = mount(ImAvatar, { props: { name: 'AI 助手', kind: 'ai' } })
    expect(ai.get('.im-avatar').classes()).toContain('is-ai')
  })

  it('自己的气泡用 is-own', () => {
    const mine = mount(ImMessageBubble, { props: { own: true }, slots: { default: '你好' } })
    expect(mine.get('.im-bubble-row').classes()).toContain('is-own')
    const other = mount(ImMessageBubble, { slots: { default: '你好' } })
    expect(other.get('.im-bubble-row').classes()).not.toContain('is-own')
  })

  it('空态显示传入文案', () => {
    const w = mount(ImEmpty, { props: { text: '还没有会话' } })
    expect(w.get('.im-empty-text').text()).toBe('还没有会话')
  })

  it('加载态有 role=status', () => {
    const w = mount(ImLoading, { props: { text: '正在同步…' } })
    expect(w.get('[role="status"]').text()).toContain('正在同步…')
  })

  it('提示按 kind 用状态令牌，bad 用 role=alert', () => {
    const bad = mount(ImAlert, { props: { kind: 'bad', text: '发送失败' } })
    expect(bad.get('[role="alert"]').classes()).toContain('is-bad')
    const ok = mount(ImAlert, { props: { kind: 'ok', text: '已发送' } })
    expect(ok.get('.im-alert').classes()).toContain('is-ok')
  })
})
