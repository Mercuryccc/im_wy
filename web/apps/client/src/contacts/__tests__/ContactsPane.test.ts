import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { ApiError } from '@im/core'
import type { OrgContact, OrgSyncResponse } from '@im/protocol'
import { im } from '../../client'
import { toasts } from '../../im/notify'
import { book, bookTick, openDirect, reloadOrg, sendFilesTo, view } from '../../im/session'
import ContactsPane from '../ContactsPane.vue'
import { deptId, query, selectedUserId } from '../state'
import { contact, track } from '../../test/support'

// 通讯录簿用真的（session 里的 book）；连接层和“发消息”换成桩，本人固定是王强（9）
vi.mock('../../client', () => ({
  im: {
    state: 'online',
    onStateChange: () => () => {},
    onRetry: () => () => {},
    onPush: () => () => {},
    org: { user: vi.fn(), presence: vi.fn() },
    convs: { commonGroups: vi.fn() },
  },
}))
vi.mock('../../im/session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../im/session')>()
  const { ref } = await import('vue')
  return { ...actual, bookTick: ref(0), meId: ref(9), openDirect: vi.fn(), sendFilesTo: vi.fn(), reloadOrg: vi.fn() }
})

// tygo 把可空的 parent_id 生成为可选 number，服务端对顶级部门实际输出 null
const ROOT = null as unknown as number

const WANG: OrgContact = contact({ id: 9, display_name: '王强', pinyin: 'wangqiang', pinyin_initials: 'wq', depts: [{ dept_id: 32, title: '系统管理员', primary: true, sort: 1 }], extension: '8021' })
const LI: OrgContact = contact({
  id: 21,
  display_name: '李娜',
  pinyin: 'lina',
  pinyin_initials: 'ln',
  depts: [{ dept_id: 3, title: '部门副主任', primary: true, sort: 2 }],
  extension: '8002',
  restricted: ['phone', 'office'],
})
const ZHAO: OrgContact = contact({ id: 12, display_name: '赵磊', pinyin: 'zhaolei', pinyin_initials: 'zl', depts: [{ dept_id: 3, title: '部门主任', primary: true, sort: 1 }] })

const FULL: OrgSyncResponse = {
  mode: 'full',
  version: 'o_12873_5f2a',
  depts: [
    { id: 1, parent_id: ROOT, name: '本单位', sort: 0, group_conv_id: 3001 },
    { id: 3, parent_id: 1, name: '信息技术部', sort: 2, leader_ids: [12, 21], group_conv_id: 3003 },
    { id: 32, parent_id: 3, name: '运维组', sort: 2 },
    { id: 31, parent_id: 3, name: '网络与安全组', sort: 1 },
  ],
  users: [WANG, LI, ZHAO, contact({ id: 40, display_name: '同群的人', depts: undefined, limited: true })],
  removed_dept_ids: [],
  removed_user_ids: [],
}

const HIDDEN = '按单位规定不公开'

function mountPane() {
  return track(mount(ContactsPane, { attachTo: document.body }))
}

function rows(wrapper: ReturnType<typeof mountPane>) {
  return wrapper.findAll('.ct tbody tr')
}

/** 一行的六格：姓名格只取名字（头像的首字不算）。 */
function cells(row: ReturnType<typeof rows>[number]): string[] {
  return row.findAll('td').map((td, i) => (i === 0 ? td.get('.wn').text() : td.text()).trim())
}

function rowOf(wrapper: ReturnType<typeof mountPane>, name: string) {
  const found = rows(wrapper).find((r) => r.text().includes(name))
  if (!found) throw new Error(`成员表里没有 ${name}`)
  return found
}

function kv(wrapper: ReturnType<typeof mountPane>): Record<string, string> {
  const out: Record<string, string> = {}
  const dts = wrapper.findAll('.kvs dt')
  dts.forEach((dt) => {
    const dd = dt.element.nextElementSibling
    out[dt.text().trim()] = dd?.textContent?.trim() ?? ''
  })
  return out
}

async function pick(wrapper: ReturnType<typeof mountPane>, name: string): Promise<void> {
  await rowOf(wrapper, name).trigger('click')
  await flushPromises()
}

beforeEach(() => {
  vi.mocked(im.org.user).mockReset()
  vi.mocked(im.org.presence).mockReset()
  vi.mocked(im.convs.commonGroups).mockReset()
  vi.mocked(openDirect).mockReset()
  book.clear()
  book.apply(FULL)
  book.setMe(WANG)
  deptId.value = 3
  query.value = ''
  selectedUserId.value = undefined
  view.value = 'contacts'
  vi.mocked(im.org.presence).mockResolvedValue([{ user_id: 9, status: 'online' }, { user_id: 21, status: 'busy', note: '会议中' }])
  // 默认接口返回通讯录里已有的资料
  vi.mocked(im.org.user).mockImplementation((id) => Promise.resolve(book.user(id) as OrgContact))
  vi.mocked(im.convs.commonGroups).mockResolvedValue({ items: [{ id: 3001, name: '项目周会', member_count: 5 }] })
})

afterEach(() => {
  view.value = 'messages'
})

describe('通讯录', () => {
  it('成员表列出本部门（含下级）的人；不公开的字段显示“按单位规定不公开”，没填的显示“—”', async () => {
    const wrapper = mountPane()
    await flushPromises()
    expect(wrapper.get('.pnh h2').text()).toBe('信息技术部3 人')
    expect(wrapper.get('.pnh p').text().replace(/\s+/g, ' ')).toBe('本单位 / 信息技术部 · 部门主任 赵磊 · 含网络与安全组、运维组')
    expect(wrapper.get('.act .btn').text()).toContain('进入部门群')

    const list = rows(wrapper)
    expect(list.map((r) => r.text())).toHaveLength(3)
    // 部门直属的在前，再按排序
    expect(cells(list[0]!)).toEqual(['赵磊', '部门主任', '部门领导', '—', '—', '—'])
    expect(cells(list[1]!)).toEqual(['李娜', '部门副主任', '部门领导', '忙碌 · 会议中', '8002', HIDDEN])
    expect(cells(list[2]!)).toEqual(['王强我', '系统管理员', '运维组', '在线', '8021', '—'])
    expect(wrapper.get('.tfo').text().replace(/\s+/g, ' ')).toContain('共 3 人 · 在线 1 人')
  })

  it('没有共同的群：说明用次要的颜色，有群名时不用', async () => {
    vi.mocked(im.convs.commonGroups).mockResolvedValue({ items: [] })
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '李娜')
    expect([wrapper.get('.gtx').text(), wrapper.get('.gtx').classes()]).toEqual(['还没有共同的群', ['gtx', 'none']])
  })

  it('点一行打开资料卡：字段可见性同样生效；发消息走单聊', async () => {
    vi.mocked(im.org.user).mockResolvedValue(LI)
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '李娜')
    const card = wrapper.get('.info.pf')
    expect(card.get('h3').text()).toBe('李娜')
    expect(card.get('.hsub').text()).toBe('部门副主任 · 信息技术部')
    expect(kv(wrapper)).toEqual({ 部门: '信息技术部', 工号: 'IT0021', 分机: '8002', 手机: HIDDEN, 办公室: HIDDEN, 账号: '本系统账号' })
    expect(wrapper.findAll('.hact .btn').map((b) => b.text().trim())).toEqual(['发消息', '发文件'])
    expect(wrapper.get('.gtx').text()).toBe('项目周会')
    expect(rowOf(wrapper, '李娜').attributes('aria-selected')).toBe('true')

    await wrapper.findAll('.hact .btn')[0]!.trigger('click')
    expect(openDirect).toHaveBeenCalledWith(21)
    await wrapper.findAll('.hact .btn')[1]!.trigger('click')
    expect(sendFilesTo).toHaveBeenCalledWith(21)
  })

  it('资料卡在姓名下面写个性签名；没填、只有姓名的人不写', async () => {
    const wrapper = mountPane()
    await flushPromises()
    const sig = async (more: Partial<OrgContact>) => {
      vi.mocked(im.org.user).mockResolvedValue({ ...LI, ...more })
      selectedUserId.value = undefined
      await flushPromises()
      await pick(wrapper, '李娜')
      return wrapper.find('.hero .sig').exists() && wrapper.get('.hero .sig').text()
    }
    expect([await sig({ signature: '周五在机房' }), await sig({ signature: ' ' }), await sig({ signature: '周五在机房', limited: true })]).toEqual(['周五在机房', false, false])
  })

  it('取不到最新资料时沿用通讯录里的', async () => {
    vi.mocked(im.org.user).mockRejectedValue(new Error('404'))
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '赵磊')
    expect(wrapper.get('.info.pf h3').text()).toBe('赵磊')
    expect(kv(wrapper).工号).toBe('IT0012')
  })

  it('已经看不到这个人（被隐藏、隔离、停用）：收起资料卡并说明，重新同步，不留着旧资料', async () => {
    vi.mocked(im.org.user).mockRejectedValue(new ApiError(404, 'not_found', '用户不存在'))
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '赵磊')
    expect([wrapper.find('.info.pf h3').exists(), toasts.value.at(-1)?.text, vi.mocked(reloadOrg).mock.calls.length]).toEqual([false, '现在看不到这个人的资料了', 1])
  })

  it('按小组筛选：连同下级部门的人，和按钮上的人数一样', async () => {
    deptId.value = 1
    const wrapper = mountPane()
    await flushPromises()
    const seg = wrapper.findAll('.pane button').find((b) => b.text().startsWith('信息技术部'))!
    expect(seg.text().replace(/\s+/g, '')).toBe('信息技术部3')
    await seg.trigger('click')
    expect(rows(wrapper).map((r) => r.get('b').text())).toEqual(['赵磊', '李娜', '王强'])
    expect(wrapper.get('.tfo').text()).toContain('共 3 人')
  })

  it('兼任的人：表头和职务列写在这个部门的职务，看上级部门时写下级里的；搜索结果写主部门的', async () => {
    const both = { ...ZHAO, depts: [...ZHAO.depts!, { dept_id: 32, title: '运维组组长', sort: 0 }] }
    book.apply({ ...FULL, mode: 'delta', users: [both], depts: [{ id: 32, parent_id: 3, name: '运维组', sort: 2, leader_ids: [12] }] })
    deptId.value = 32
    const wrapper = mountPane()
    await flushPromises()
    const titles = () => rows(wrapper).map((r) => cells(r).slice(0, 2))
    const team = (name: string) => cells(rows(wrapper).find((r) => cells(r)[0] === name)!).slice(1, 3)
    const pickTeam = (name: string) => wrapper.findAll('.pane button').find((b) => b.text().startsWith(name))!.trigger('click')
    expect(wrapper.get('.pnh p').text()).toContain('运维组组长 赵磊')
    expect(titles()).toEqual([['赵磊', '运维组组长'], ['王强我', '系统管理员']])
    deptId.value = 3
    await flushPromises()
    expect(titles()[0]).toEqual(['赵磊', '部门主任'])
    await pickTeam('运维组')
    expect(titles()[0]).toEqual(['赵磊', '运维组组长'])
    // “小组”和“职务”写同一个归属：选了哪个小组就都是它的
    const li = { ...ZHAO, id: 77, display_name: '钱进', depts: [{ dept_id: 3, title: '副主任', primary: true, sort: 9 }, { dept_id: 32, title: '技术顾问', sort: 9 }] }
    book.apply({ ...FULL, mode: 'delta', users: [li], depts: [] })
    ;(bookTick as unknown as { value: number }).value++
    await flushPromises()
    expect(team('钱进')).toEqual(['技术顾问', '运维组'])
    await pickTeam('全部')
    expect(team('钱进')).toEqual(['副主任', '部门直属'])
    deptId.value = 1
    await flushPromises()
    expect(titles()).toContainEqual(['赵磊', '部门主任'])
    expect(team('钱进')).toEqual(['副主任', '信息技术部'])
    deptId.value = 32
    const heads = () => wrapper.findAll('.ct thead th').map((h) => h.text())
    expect(heads()).toContain('小组')
    query.value = '赵磊'
    await flushPromises()
    // 搜索时这一列是所在部门
    expect([heads().includes('部门'), heads().includes('小组')]).toEqual([true, false])
    expect(titles()).toEqual([['赵磊', '部门主任']])
  })

  it('资料卡开着时通讯录同步：不公开的字段、停用跟着变，看不到这个人了就收起', async () => {
    book.apply({ ...FULL, mode: 'delta', users: [{ ...ZHAO, phone: '139' }] })
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '赵磊')
    const sync = async (more: Partial<OrgSyncResponse>) => {
      book.apply({ mode: 'delta', version: 'v', depts: [], users: [], removed_dept_ids: [], removed_user_ids: [], ...more })
      ;(bookTick as unknown as { value: number }).value++
      await flushPromises()
    }
    expect(kv(wrapper).手机).toBe('139')
    await sync({ users: [{ ...ZHAO, restricted: ['phone'] }] })
    expect([kv(wrapper).手机, wrapper.findAll('.hact .btn').length]).toEqual([HIDDEN, 2])
    await sync({ users: [{ ...ZHAO, disabled: true }] })
    expect([wrapper.get('.info.pf h3 .tg').text(), wrapper.findAll('.hact .btn').length]).toEqual(['已停用', 0])
    await sync({ removed_user_ids: [12] })
    expect([wrapper.find('.info.pf h3').exists(), selectedUserId.value]).toEqual([false, undefined])
  })

  it('按“在线的排前面”：排好就不再查在线状态；换了部门再查一次，满 60 秒再查一次', async () => {
    vi.useFakeTimers()
    try {
      const wrapper = mountPane()
      const wait = (ms: number) => vi.advanceTimersByTimeAsync(ms)
      const asked = () => vi.mocked(im.org.presence).mock.calls.length
      await wait(100)
      const before = asked()
      await wrapper.get('select').setValue('online')
      await wait(2_000)
      expect([asked(), rows(wrapper)[0]!.get('b').text()]).toEqual([before, '王强'])
      deptId.value = 32
      await wait(1_000)
      expect(asked()).toBe(before + 1)
      await wait(60_000)
      expect(asked()).toBe(before + 2)
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('点到自己：显示“我的资料”，没有发消息；点了去个人设置', async () => {
    const wrapper = mountPane()
    await flushPromises()
    await pick(wrapper, '王强')
    expect(wrapper.get('.info.pf h3 .tg').text()).toBe('我')
    expect(wrapper.findAll('.hact .btn').map((b) => b.text().trim())).toEqual(['我的资料'])
    // 自己的群不叫共同群组，也不用说明字段为什么看不到
    const card = () => ['我的群组', '共同群组', '看不到的字段'].filter((t) => wrapper.get('.info.pf').text().includes(t))
    expect(card()).toEqual(['我的群组'])
    await pick(wrapper, '李娜')
    expect(card()).toEqual(['共同群组', '看不到的字段'])
    await pick(wrapper, '王强')
    await wrapper.get('.hact .btn').trigger('click')
    expect(view.value).toBe('settings')
  })

  it('没有部门群的部门不显示“进入部门群”；搜索时显示匹配的人', async () => {
    deptId.value = 31
    const wrapper = mountPane()
    await flushPromises()
    expect(wrapper.find('.act').exists()).toBe(false)
    expect(wrapper.get('.emp').text()).toContain('这个部门还没有可显示的人')

    query.value = 'zl'
    await flushPromises()
    expect(wrapper.get('.pnh h2').text()).toBe('搜索结果1 人')
    expect(rows(wrapper).map((r) => r.get('b').text())).toEqual(['赵磊'])
  })
})
