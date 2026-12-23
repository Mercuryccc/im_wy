import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ goNotices: vi.fn(), goFiles: vi.fn(), loadNotices: vi.fn(), loadFiles: vi.fn() }))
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
    me: ref({ id: 9, display_name: '王强' }),
    meProfile: ref({ id: 9, depts: [{ dept_id: 3, primary: true }] }),
    bookTick: ref(0),
    book: { dept: (id: number) => (id === 3 ? { name: '信息技术部' } : undefined) },
  }
})

type Ref<T> = { value: T }
const { composeOptions } = (await import('../../notices/state')) as unknown as { composeOptions: Ref<unknown> }
const state = (await import('../state')) as unknown as { notices: Ref<unknown>; files: Ref<unknown> }
const { greeting, todayText } = await import('../greeting')
const { default: WorkbenchView } = await import('../WorkbenchView.vue')

const at = '2026-12-21T02:00:00.000Z'
const notice = (id: number, more = {}) => ({ id, title: `公告${id}`, important: false, scope_kind: 'all', publish_dept: { id: 2, name: '综合办公室' }, published_at: at, read_at: at, ...more })
const entry = { id: 901, space_id: 3, kind: 'file', name: '试点安排.xlsx', file: { size: 1024 }, updated_by: { id: 9, display_name: '王强' }, updated_at: at }
const GB = 1024 ** 3

beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 11, 15, 9, 0) })
  vi.clearAllMocks()
  composeOptions.value = undefined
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

  it('知识库问答还没有：不放输入框，也没有能点进去的入口', () => {
    const w = mount(WorkbenchView)
    expect(w.text()).toContain('问文件库还没有开放')
    expect(w.find('input').exists()).toBe(false)
    expect(w.find('.ask button').exists()).toBe(false)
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

  it('没有内容和取不到时都有说明', async () => {
    state.notices.value = { status: 'ready', data: { items: [], unread: 0 } }
    state.files.value = { status: 'failed', data: { spaces: [], recent: [] } }
    const w = mount(WorkbenchView)
    expect(w.text()).toContain('还没有收到公告')
    expect(w.text()).toContain('文件库没有取到')
    await w.get('section[aria-label="文件库"] .btn').trigger('click')
    expect(h.loadFiles).toHaveBeenCalledTimes(1)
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
