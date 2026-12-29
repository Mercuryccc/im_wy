import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({ addFile: vi.fn(), toast: vi.fn(), refresh: vi.fn(), go: vi.fn(), goNotices: vi.fn(), offline: false, desktop: false, invoke: vi.fn() }))

vi.mock('../../client', () => ({ im: { spaces: { addFile: h.addFile }, rest: { resolveUrl: (p: string) => (/^https?:/.test(p) ? p : `https://im.example${p}`) } } }))
vi.mock('../../desktop/bridge', () => ({ isDesktop: () => h.desktop, invoke: h.invoke }))
vi.mock('../../im/direct', () => ({ needsServer: (name: string) => name, blockedOffline: (text: string) => h.offline && !h.toast(text) }))
vi.mock('../../notices/route', () => ({ go: h.goNotices }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { book: { me: undefined }, meId: ref(9) }
})
vi.mock('../../im/transfers', () => ({ markStored: vi.fn() }))
vi.mock('../state', async () => {
  const { ref } = await import('vue')
  return { spaces: ref([]), shared: ref([]), refresh: h.refresh, go: h.go, homeSpace: (list: Array<{ kind: string }>) => list.find((s) => s.kind === 'dept') ?? list[0] }
})

const state = (await import('../state')) as unknown as { spaces: { value: unknown[] }; shared: { value: unknown[] } }
const { defaultTarget, saveTargets, saveToSpace } = await import('../save')
const { openLink } = await import('../links')
const { markStored } = await import('../../im/transfers')

const space = (id: number, kind: string, my_perm: string, more = {}) => ({ id, kind, name: `空间${id}`, my_perm, state: 'active', ...more })
const share = (id: number, perm: string) => ({ space_id: 52, perm, owner: { id: 21, display_name: '李娜' }, entry: { id, name: `资料${id}` } })

beforeEach(() => {
  vi.clearAllMocks()
  state.spaces.value = [
    space(40, 'personal', 'admin', { owner: { id: 9, display_name: '王强' } }),
    space(3, 'dept', 'readwrite', { dept: { id: 31 } }),
    space(4, 'dept', 'readonly', { dept: { id: 1 } }),
    space(12, 'group', 'admin', { conv_id: 1024 }),
    space(13, 'group', 'readonly', { conv_id: 1025, state: 'group_dissolved' }),
  ]
  state.shared.value = [share(1203, 'edit'), share(1204, 'view')]
})

describe('存入文件库', () => {
  it('只列有写权限的空间和可编辑的共享文件夹', () => {
    expect(saveTargets.value.map((t) => t.key)).toEqual(['s40', 's3', 's12', 'd1203'])
    expect(saveTargets.value[3]).toMatchObject({ name: '资料1203（李娜 共享）', spaceId: 52, dirId: 1203, root: '' })
  })

  it('先选本群的空间，没有就选部门空间', () => {
    expect(defaultTarget(saveTargets.value, 1024)?.key).toBe('s12')
    expect(defaultTarget(saveTargets.value, 1025)?.key).toBe('s3')
    expect(defaultTarget(saveTargets.value, 2000, 31)?.key).toBe('s3')
    expect(defaultTarget([], 1024)).toBeUndefined()
  })

  it('存成功：说明存到哪里，或成了第几版', async () => {
    const target = saveTargets.value[1]!
    h.addFile.mockResolvedValueOnce({ name: 'a.txt', version: 1 }).mockResolvedValueOnce({ name: 'a.txt', version: 2 })
    expect(await saveToSpace(target, 880, 7001)).toBeUndefined()
    expect(h.addFile).toHaveBeenLastCalledWith(3, { parent_id: 880, file_id: 7001 })
    expect(h.toast).toHaveBeenLastCalledWith('已存入空间3', 'ok')
    expect(vi.mocked(markStored).mock.calls).toEqual([[7001, '空间3']])
    await saveToSpace(target, 880, 7001)
    expect(h.toast).toHaveBeenLastCalledWith('a.txt 已更新为第 2 版', 'ok')
  })

  it('以前存下的名称里有方向控制符：显示时去掉', async () => {
    state.shared.value = [{ ...share(1203, 'edit'), entry: { id: 1203, name: '资料\u202e1203' } }]
    expect(saveTargets.value.at(-1)?.name).toBe('资料1203（李娜 共享）')
    h.addFile.mockResolvedValueOnce({ name: 'a\u202e.txt', version: 2 })
    await saveToSpace(saveTargets.value[1]!, 880, 7001)
    expect(h.toast).toHaveBeenLastCalledWith('a.txt 已更新为第 2 版', 'ok')
    h.addFile.mockRejectedValueOnce(new ApiError(409, 'space_name_exists', '', { suggested_name: 'a\u202e (1)' }))
    expect((await saveToSpace(saveTargets.value[1]!, 0, 7001))?.problem).toContain('“a (1)”')
  })

  it('没存成：同名文件夹给出建议，文件撤回或过期说清楚', async () => {
    const target = saveTargets.value[1]!
    h.addFile.mockRejectedValueOnce(new ApiError(409, 'space_name_exists', '', { suggested_name: 'a (1)' }))
    expect(await saveToSpace(target, 0, 7001)).toMatchObject({ suggested: 'a (1)' })
    h.addFile.mockRejectedValueOnce(new ApiError(404, 'not_found', '', {}))
    expect((await saveToSpace(target, 0, 7001))?.problem).toContain('撤回或过期')
    expect(h.refresh).not.toHaveBeenCalled()
    expect(markStored).not.toHaveBeenCalled()
  })
})

describe('消息里的网址', () => {
  const click = (href: string, more = {}) => {
    const e = { button: 0, preventDefault: vi.fn(), ...more }
    openLink(e as unknown as MouseEvent, href)
    return e.preventDefault
  }
  beforeEach(() => {
    h.desktop = false
    h.invoke.mockResolvedValue(undefined)
    vi.stubGlobal('location', { href: 'https://im.example/' })
  })

  it('降级时公告和文件库的地址不跳走，说明原因', () => {
    h.offline = true
    for (const path of ['notices/88', 'spaces/3/entries/901']) expect(click(`https://im.example/${path}`)).toHaveBeenCalled()
    expect(h.toast.mock.calls.flat()).toEqual(['公告', '文件库'])
    h.offline = false
    expect([h.go, h.goNotices].flatMap((f) => f.mock.calls)).toEqual([])
    click('https://im.example/notices/88')
    expect(h.goNotices).toHaveBeenCalledWith({ at: 'detail', id: 88 })
  })

  it('本服务器的文件库地址在应用内打开，其他照常', () => {
    expect(click('https://im.example/spaces/3/entries/901')).toHaveBeenCalled()
    expect(h.go).toHaveBeenCalledWith({ at: 'entry', spaceId: 3, entryId: 901 })
    expect(click('https://other.example/spaces/3/entries/901')).not.toHaveBeenCalled()
    expect(click('https://im.example/spaces/3/entries/901', { ctrlKey: true })).not.toHaveBeenCalled()
    expect(click('https://im.example/spaces/3/entries/901', { button: 1 })).not.toHaveBeenCalled()
    expect(h.go).toHaveBeenCalledTimes(1)
    expect(h.invoke).not.toHaveBeenCalled()
  })

  it('桌面端：本服务器的地址怎么点都在应用内打开，其他地址用系统默认浏览器', () => {
    h.desktop = true
    // 桌面端页面的来源不是服务器
    vi.stubGlobal('location', { href: 'http://tauri.localhost/' })
    for (const more of [{}, { ctrlKey: true }, { button: 1 }]) expect(click('https://im.example/spaces/3/entries/901', more)).toHaveBeenCalled()
    expect(h.go).toHaveBeenCalledTimes(3)
    expect(h.invoke).not.toHaveBeenCalled()
    for (const more of [{}, { ctrlKey: true }, { button: 1 }]) expect(click('https://other.example/a', more)).toHaveBeenCalled()
    expect(h.invoke.mock.calls).toEqual(Array(3).fill(['open_external', { url: 'https://other.example/a' }]))
  })
})
