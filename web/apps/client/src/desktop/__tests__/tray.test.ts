import { describe, expect, it, vi } from 'vitest'

vi.mock('@im/ui', () => ({
  avatarColorVar: () => 'var(--av-3)',
  avatarInitial: (name: string) => name.slice(0, 1),
}))
vi.mock('../../im/session', () => ({}))

const { buildTrayInfo } = await import('../tray')

const base = {
  name: '王强',
  online: true,
  connectionText: '已连接',
  host: 'im.local',
  quiet: false,
  dndUntil: 0,
  now: new Date(2026, 11, 22, 10, 42).getTime(),
  unread: 0,
  hotkeys: { toggle: 'Ctrl+Alt+W', capture: 'Ctrl+Alt+A' },
}

describe('托盘：状态点、提示文字和菜单内容', () => {
  it('在线：绿点，菜单显示“在线 · 已连接 服务器”', () => {
    const t = buildTrayInfo(base)
    expect(t.tone).toBe('online')
    expect(t.tooltip).toBe('局域网聊天工作台')
    expect(t.menu).toMatchObject({ name: '王强', initial: '王', color: 'var(--av-3)', status: '在线 · 已连接 im.local', tone: 'online', dndUntil: '' })
  })

  it('免打扰 1 小时：月亮，菜单显示几点自动恢复', () => {
    const t = buildTrayInfo({ ...base, quiet: true, dndUntil: base.now + 3600_000 })
    expect(t.tone).toBe('dnd')
    expect(t.menu.status).toBe('免打扰中 · 已连接 im.local')
    expect(t.menu.dndUntil).toBe('11:42')
    // 到点之后不再显示
    expect(buildTrayInfo({ ...base, dndUntil: base.now - 1 }).menu.dndUntil).toBe('')
  })

  it('连不上服务器：灰点，提示文字带上连接状态', () => {
    const t = buildTrayInfo({ ...base, online: false, quiet: true, connectionText: '正在重新连接…', unread: 120 })
    expect(t.tone).toBe('offline')
    expect(t.tooltip).toBe('局域网聊天工作台 · 99+ 条新消息 · 正在重新连接…')
    expect(t.menu.status).toBe('正在重新连接…')
  })

  it('没登录：不加点，菜单不显示姓名', () => {
    const t = buildTrayInfo({ ...base, name: '', online: false, connectionText: '未连接', unread: 3 })
    expect(t.tone).toBe('none')
    expect(t.tooltip).toBe('局域网聊天工作台 · 3 条新消息')
    expect(t.menu).toMatchObject({ name: '', status: '' })
  })
})
