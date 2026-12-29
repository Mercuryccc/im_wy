import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ goNotices: vi.fn(), goFiles: vi.fn(), loadNotices: vi.fn(), loadFiles: vi.fn(), askFiles: vi.fn(), toast: vi.fn(), offline: false }))
vi.mock('../../im/direct', () => ({ needsServer: (name: string) => name, blockedOffline: (text: string) => h.offline && !h.toast(text) }))
vi.mock('../../ai/chats', () => ({ askFiles: h.askFiles }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../../im/ai', async () => {
  const { ref, shallowRef } = await import('vue')
  const [problem, isPublic, picked] = [ref<string>(), ref(false), shallowRef()]
  return { problem, isPublic, picked, pickedOption: (mode: string) => (mode === 'kb' ? picked.value : undefined), aiProblem: () => problem.value, aiStatus: shallowRef(), mayUsePublic: () => isPublic.value, PUBLIC_NOTE: '内容会脱敏后发给第三方模型', useAiStatus: () => undefined }
})
vi.mock('../AppsCard.vue', () => ({ default: { render: () => null } }))
vi.mock('../../notices/route', () => ({ go: h.goNotices }))
vi.mock('../../files/state', () => ({ go: h.goFiles }))
vi.mock('../../notices/state', async () => ({ composeOptions: (await import('vue')).shallowRef() }))
vi.mock('../state', async () => {
  const { shallowRef } = await import('vue')
  return { notices: shallowRef(), files: shallowRef(), loadNotices: h.loadNotices, loadFiles: h.loadFiles }
})
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    connection: ref('online'),
    me: ref({ id: 9, display_name: '王强' }),
    meProfile: ref({ id: 9, depts: [{ dept_id: 3, primary: true }] }),
    bookTick: ref(0),
    book: { dept: (id: number) => (id === 3 ? { name: '信息技术部' } : undefined) },
  }
})

type Ref<T> = { value: T }
const { composeOptions } = (await import('../../notices/state')) as unknown as { composeOptions: Ref<unknown> }
const { connection } = (await import('../../im/session')) as unknown as { connection: Ref<string> }
const state = (await import('../state')) as unknown as { notices: Ref<unknown>; files: Ref<unknown> }
const ai = (await import('../../im/ai')) as unknown as { problem: Ref<string | undefined>; isPublic: Ref<boolean>; picked: Ref<unknown>; aiStatus: Ref<unknown> }
const { greeting, todayText } = await import('../greeting')
const { default: WorkbenchView } = await import('../WorkbenchView.vue')

const at = '2026-12-21T02:00:00.000Z'
const notice = (id: number, more = {}) => ({ id, title: `公告${id}`, important: false, scope_kind: 'all', publish_dept: { id: 2, name: '综合办公室' }, published_at: at, read_at: at, ...more })
const entry = { id: 901, space_id: 3, kind: 'file', name: '试点安排.xlsx', file: { size: 1024 }, updated_by: { id: 9, display_name: '王强' }, updated_at: at }
const GB = 1024 ** 3

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 15, 9, 0) })
  vi.clearAllMocks()
  h.offline = false
  composeOptions.value = ai.problem.value = ai.picked.value = undefined
  ai.isPublic.value = false
  connection.value = 'online'
  ai.aiStatus.value = { features: [{ feature: 'kb', available: true, model: { name: 'qwen', provider: '单位大模型平台', is_public: false } }] }
  state.notices.value = { status: 'ready', data: { items: [notice(88, { important: true, read_at: null }), notice(87)], unread: 1 } }
  state.files.value = {
    status: 'ready',
    data: { spaces: [{ id: 3, name: '信息技术部空间', used_bytes: 46 * GB, quota_bytes: 200 * GB }], recent: [{ space_name: '信息技术部空间', entry }] },
  }
})
afterEach(() => vi.useRealTimers())

describe('工作台页', () => {
  it('页头写部门和日期，问候语带姓名；过了中午跟着变', async () => {
    const w = mount(WorkbenchView)
    expect(w.get('header').text()).toContain('信息技术部 · 2026 年 12 月 15 日 周二')
    expect(w.text()).toContain('上午好，王强')
    await vi.advanceTimersByTimeAsync(3 * 3_600_000)
    expect(w.text()).toContain('下午好，王强')
    w.unmount()
  })

  it('问文件库：写了才能问，也能点示例问题；写明用的模型', async () => {
    const w = mount(WorkbenchView)
    expect([w.get('.askt .tg').text(), w.find('.ask .help').exists()]).toEqual(['内网平台 · qwen', false])
    expect(w.get('.askb button').attributes('disabled')).toBeDefined()
    await w.get('.askb input').setValue('  ')
    await w.get('.askb').trigger('submit')
    expect(h.askFiles).not.toHaveBeenCalled()
    await w.get('.askb input').setValue(' 采购要几家报价？ ')
    await w.get('.askb').trigger('submit')
    await w.findAll('.sug button')[0]!.trigger('click')
    expect(h.askFiles.mock.calls).toEqual([['采购要几家报价？'], ['出差报销需要哪些材料？']])
    ai.isPublic.value = true
    await w.vm.$nextTick()
    expect(w.get('.ask .help').text()).toBe('内容会脱敏后发给第三方模型')
  })

  it('在 AI 助手页选过别的模型：写的是选的那个，和提问用的一致', async () => {
    const w = mount(WorkbenchView)
    ai.picked.value = { model_id: '3:deepseek', name: 'deepseek', provider: '', is_public: true }
    await w.vm.$nextTick()
    expect(w.get('.askt .tg').text()).toBe('公网 · deepseek')
  })

  it('用不了时写明原因，不放输入框和示例问题', () => {
    ai.problem.value = '本月额度已用完'
    const w = mount(WorkbenchView)
    expect([w.get('.ask [role=status]').text(), w.find('.ask input').exists(), w.find('.ask button').exists()]).toEqual(['本月额度已用完', false, false])
  })

  it('不出现 V2 的功能', () => {
    expect(mount(WorkbenchView).text()).not.toMatch(/审批|考勤|待办|工单/)
  })

  it('公告栏：未读数、点开看详情、看全部', async () => {
    const w = mount(WorkbenchView)
    const card = w.get('section[aria-label="公告"]')
    expect(card.text()).toContain('1 条未读')
    expect(card.findAll('.row').map((r) => r.get('span').text())).toEqual(['重要', '全员'])
    await card.get('.row').trigger('click')
    expect(h.goNotices).toHaveBeenLastCalledWith({ at: 'detail', id: 88 })
    await card.get('.all').trigger('click')
    expect(h.goNotices).toHaveBeenLastCalledWith({ at: 'list', tab: 'all' })
  })

  it('文件库：空间容量和最近使用的文件', async () => {
    const w = mount(WorkbenchView)
    const card = w.get('section[aria-label="文件库"]')
    expect(card.text()).toContain('46 / 200 GB')
    await card.get('.row').trigger('click')
    expect(h.goFiles).toHaveBeenCalledWith({ at: 'entry', spaceId: 3, entryId: 901 })
  })

  it('降级时公告和文件库的入口都不跳走，说明原因', async () => {
    composeOptions.value = {}
    const w = mount(WorkbenchView)
    h.offline = true
    const notice = w.get('section[aria-label="公告"]')
    const file = w.get('section[aria-label="文件库"]')
    for (const el of [w.get('header .btn'), notice.get('.row'), notice.get('.all'), file.get('.row'), file.get('.all')]) await el.trigger('click')
    expect(h.toast.mock.calls.flat()).toEqual(['公告', '公告', '公告', '文件库', '文件库'])
    expect([h.goNotices, h.goFiles].flatMap((f) => f.mock.calls)).toEqual([])
  })

  it('没有内容和取不到时都有说明', async () => {
    state.notices.value = { status: 'ready', data: { items: [], unread: 0 } }
    state.files.value = { status: 'failed', data: { spaces: [], recent: [] } }
    const w = mount(WorkbenchView)
    expect(w.text()).toContain('还没有收到公告')
    expect(w.text()).toContain('文件库没有取到')
    await w.get('section[aria-label="文件库"] .btn').trigger('click')
    expect(h.loadFiles).toHaveBeenCalledTimes(1)
  })

  it('降级时没有取到过的写恢复后可用，不放重试；取到过的照常显示', async () => {
    connection.value = 'degraded'
    state.notices.value = { status: 'loading', data: { items: [], unread: 0 } }
    state.files.value = { status: 'failed', data: { spaces: [], recent: [] } }
    const w = mount(WorkbenchView)
    const card = (title: string) => w.get(`section[aria-label="${title}"]`)
    const hint = (title: string) => [card(title).get('[role=status]').text(), card(title).find('.btn').exists()]
    expect([hint('公告'), hint('文件库')]).toEqual([['恢复连接后可用', false], ['恢复连接后可用', false]])
    connection.value = 'online'
    await w.vm.$nextTick()
    expect(hint('文件库')[1]).toBe(true)
    connection.value = 'degraded'
    state.notices.value = { status: 'ready', data: { items: [notice(87)], unread: 0 } }
    await w.vm.$nextTick()
    expect(card('公告').text()).toContain('公告87')
  })

  it('能发布公告的人才有“发布公告”', async () => {
    expect(mount(WorkbenchView).text()).not.toContain('发布公告')
    composeOptions.value = {}
    const w = mount(WorkbenchView)
    await w.get('header .btn').trigger('click')
    expect(h.goNotices).toHaveBeenCalledWith({ at: 'compose', draftId: 0 })
  })
})

it('问候语和日期', () => {
  const day = (hour: number) => new Date(2026, 11, 20, hour)
  expect([0, 11, 12, 17, 18, 23].map((hour) => greeting(day(hour)))).toEqual(['上午好', '上午好', '下午好', '下午好', '晚上好', '晚上好'])
  expect(todayText(day(0))).toBe('2026 年 12 月 20 日 周日')
})
