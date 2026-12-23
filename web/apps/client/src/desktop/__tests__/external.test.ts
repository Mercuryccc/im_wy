import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ desktop: false, invoke: vi.fn(), toast: vi.fn(), base: '' }))
vi.mock('../bridge', () => ({ isDesktop: () => h.desktop, invoke: h.invoke }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../client', () => ({ im: { rest: { resolveUrl: (p: string) => (/^https?:/.test(p) ? p : h.base + p) } } }))

const { onExternalClick, openExternal, serverUrl } = await import('../external')
const LINK = 'https://im.example/a?code=wl_secret'

const event = (more = {}) => ({ button: 0, preventDefault: vi.fn(), ...more })
const click = (href: string, more = {}) => {
  const e = event(more)
  onExternalClick(e as unknown as MouseEvent, href)
  return e.preventDefault
}

beforeEach(() => {
  vi.clearAllMocks()
  h.invoke.mockResolvedValue(undefined)
  h.desktop = false
  h.base = ''
  vi.stubGlobal('location', { href: 'https://im.example/#/workbench' })
})
afterEach(() => vi.unstubAllGlobals())

describe('打开外部网址', () => {
  it('浏览器端开新标签页，对方页面不能反过来操作聊天页', async () => {
    const open = vi.fn()
    vi.stubGlobal('window', { open })
    await openExternal(LINK)
    expect(open).toHaveBeenCalledWith(LINK, '_blank', 'noopener,noreferrer')
    expect(h.invoke).not.toHaveBeenCalled()
  })

  it('桌面端交给系统默认浏览器；打不开时把错误交给调用方', async () => {
    h.desktop = true
    await openExternal(LINK)
    expect(h.invoke).toHaveBeenCalledWith('open_external', { url: LINK })
    h.invoke.mockRejectedValue(new Error('没能打开系统的默认浏览器'))
    await expect(openExternal(LINK)).rejects.toThrow('没能打开')
  })
})

describe('外部链接的点击', () => {
  it('浏览器端不插手：单击、Ctrl 点击、中键、右键都交给浏览器', () => {
    for (const more of [{}, { ctrlKey: true }, { button: 1 }, { button: 2 }]) expect(click(LINK, more)).not.toHaveBeenCalled()
    expect(h.invoke).not.toHaveBeenCalled()
  })

  it('桌面端：单击、Ctrl 点击、中键都打开一次；右键留给菜单', () => {
    h.desktop = true
    for (const more of [{}, { ctrlKey: true }, { shiftKey: true }, { button: 1 }]) expect(click(LINK, more)).toHaveBeenCalledTimes(1)
    expect(h.invoke).toHaveBeenCalledTimes(4)
    expect(click(LINK, { button: 2 })).not.toHaveBeenCalled()
    expect(h.invoke).toHaveBeenCalledTimes(4)
  })

  it('相对地址先换成服务器上的完整地址', () => {
    expect(serverUrl('/admin/')).toBe('https://im.example/admin/')
    h.desktop = true
    vi.stubGlobal('location', { href: 'http://tauri.localhost/' })
    h.base = 'https://server.example'
    click('/admin/')
    expect(h.invoke).toHaveBeenCalledWith('open_external', { url: 'https://server.example/admin/' })
  })

  it('打不开时给提示，提示和日志里不带地址', async () => {
    const logs = (['log', 'warn', 'error'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
    h.desktop = true
    h.invoke.mockRejectedValue(new Error(LINK))
    click(LINK)
    await vi.waitFor(() => expect(h.toast).toHaveBeenCalledTimes(1))
    expect(h.toast.mock.calls[0]?.[0]).toBe('没能打开系统的默认浏览器，请再试一次')
    for (const log of logs) expect(log).not.toHaveBeenCalled()
  })
})
