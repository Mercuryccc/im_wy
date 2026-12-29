import { beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ apps: vi.fn(), notices: vi.fn(), spaces: vi.fn(), recent: vi.fn(), me: undefined as unknown }))

vi.mock('../../client', () => ({
  im: { workbench: { apps: h.apps }, notices: { list: h.notices }, spaces: { list: h.spaces, recent: h.recent }, onPush: vi.fn(), onStateChange: vi.fn() },
}))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    connection: ref('connecting'),
    meId: ref(0),
    view: ref('messages'),
    filesPath: ref(''),
    book: {
      get me() {
        return h.me
      },
    },
  }
})

vi.mock('../../notices/state', async () => ({ unreadCount: (await import('vue')).ref(0) }))

type Ref<T> = { value: T }
const session = (await import('../../im/session')) as unknown as { connection: Ref<string>; meId: Ref<number>; view: Ref<string> }
const { unreadCount } = (await import('../../notices/state')) as unknown as { unreadCount: Ref<number> }
const state = await import('../state')

const settle = () => new Promise((r) => setTimeout(r, 0))
const space = (id: number, kind: string, more = {}) => ({ id, kind, state: 'active', name: `空间${id}`, ...more })
const calls = () => [h.apps, h.notices, h.spaces, h.recent].map((f) => f.mock.calls.length)
const push = (kind: string) => state.onWorkbenchPush({ v: 1, t: 'event.push', d: { kind } } as never)

async function enter(conn = 'online'): Promise<void> {
  session.meId.value = 9
  session.connection.value = conn
  session.view.value = 'workbench'
  await settle()
}

beforeEach(async () => {
  session.meId.value = 0
  session.view.value = 'messages'
  session.connection.value = 'connecting'
  await settle()
  vi.clearAllMocks()
  h.me = undefined
  h.apps.mockResolvedValue({ items: [{ kind: 'builtin', key: 'notices' }], passwordless_enabled: true })
  h.notices.mockResolvedValue({ items: [{ id: 88 }], unread_count: 1 })
  h.spaces.mockResolvedValue({ items: [space(1, 'personal'), space(2, 'dept', { dept: { id: 4 } }), space(3, 'group')] })
  h.recent.mockResolvedValue({ items: [] })
})

describe('工作台的数据', () => {
  it('打开工作台才读取；离开后再回来重新读取', async () => {
    session.meId.value = 9
    session.connection.value = 'online'
    await settle()
    expect(calls()).toEqual([0, 0, 0, 0])
    await enter()
    expect(calls()).toEqual([1, 1, 1, 1])
    expect(state.apps.value).toMatchObject({ status: 'ready', data: { passwordless_enabled: true } })
    expect(state.notices.value.data.unread).toBe(1)
    session.view.value = 'contacts'
    await settle()
    await enter()
    expect(calls()).toEqual([2, 2, 2, 2])
  })

  it('正在连接时先等，连上才读取；重新连上再读取一次', async () => {
    await enter('connecting')
    expect(h.apps).not.toHaveBeenCalled()
    session.connection.value = 'online'
    await settle()
    session.connection.value = 'reconnecting'
    await settle()
    expect(h.apps).toHaveBeenCalledTimes(1)
    session.connection.value = 'online'
    await settle()
    expect(h.apps).toHaveBeenCalledTimes(2)
  })

  it('一块取不到不影响另外两块；重试成功后恢复', async () => {
    h.apps.mockRejectedValueOnce(new Error('500'))
    await enter()
    expect([state.apps, state.notices, state.files].map((c) => c.value.status)).toEqual(['failed', 'ready', 'ready'])
    await state.loadApps()
    expect(state.apps.value.status).toBe('ready')
  })

  it('降级时才第一次打开：取不到；恢复以后自动取一次', async () => {
    for (const f of [h.apps, h.notices, h.spaces, h.recent]) f.mockRejectedValueOnce(new Error('连不上'))
    await enter('degraded')
    const status = () => [state.apps, state.notices, state.files].map((c) => c.value.status)
    expect(status()).toEqual(['failed', 'failed', 'failed'])
    session.connection.value = 'online'
    await settle()
    expect([status(), calls()]).toEqual([['ready', 'ready', 'ready'], [2, 2, 2, 2]])
  })

  it('刷新失败时保留已经显示的内容', async () => {
    await enter()
    h.apps.mockRejectedValue(new Error('500'))
    await state.loadApps()
    expect(state.apps.value).toMatchObject({ status: 'ready', data: { items: [{ key: 'notices' }] } })
  })

  it('退出登录清空；上一个账号回来得晚的结果丢掉', async () => {
    let late!: (v: unknown) => void
    h.apps.mockReturnValue(new Promise((ok) => (late = ok)))
    await enter()
    session.meId.value = 0
    await settle()
    late({ items: [{ kind: 'sso', app_id: 5 }], passwordless_enabled: true })
    await settle()
    expect(state.apps.value).toEqual({ status: 'loading', data: { items: [], passwordless_enabled: false } })
    expect(state.notices.value.data.items).toEqual([])
  })

  it('本人的个人空间写“我的文件”，和文件库里一样；别人共享来的照原来的名称', async () => {
    h.spaces.mockResolvedValue({ items: [space(1, 'personal', { owner: { id: 9 } }), space(3, 'group')] })
    h.recent.mockResolvedValue({ items: [{ space_name: '王强的个人空间', entry: { space_id: 1 } }, { space_name: '李娜的个人空间', entry: { space_id: 7 } }] })
    await enter()
    const { spaces, recent } = state.files.value.data
    expect([spaces.map((s) => s.name), recent.map((r) => r.space_name)]).toEqual([['我的文件', '空间3'], ['我的文件', '李娜的个人空间']])
  })

  it('有公告变化时只刷新公告栏；不在工作台时不取', async () => {
    await enter()
    for (const kind of ['notice_new', 'notice_recalled', 'notice_state', 'space_updated']) push(kind)
    expect(calls()).toEqual([1, 4, 1, 1])
    // 弹窗里点了“我已阅读”：未读数变了，公告栏跟着刷新
    unreadCount.value = 3
    await settle()
    expect(h.notices).toHaveBeenCalledTimes(5)
    session.view.value = 'messages'
    await settle()
    push('notice_new')
    unreadCount.value = 2
    await settle()
    expect(h.notices).toHaveBeenCalledTimes(5)
  })
})

describe('文件库卡片上的空间', () => {
  it('本人主部门的空间和第一个还在用的群空间', () => {
    h.me = { depts: [{ dept_id: 6, primary: true }] }
    const list = [space(1, 'personal'), space(2, 'dept', { dept: { id: 4 } }), space(5, 'dept', { dept: { id: 6 } }), space(3, 'group', { state: 'group_dissolved' }), space(4, 'group')]
    expect(state.cardSpaces(list as never).map((s) => s.id)).toEqual([5, 4])
  })

  it('没有部门空间时显示我的文件，不重复', () => {
    expect(state.cardSpaces([space(1, 'personal')] as never).map((s) => s.id)).toEqual([1])
    expect(state.cardSpaces([space(4, 'group')] as never).map((s) => s.id)).toEqual([4])
    expect(state.cardSpaces([])).toEqual([])
  })
})
