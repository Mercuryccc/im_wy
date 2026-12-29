import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { Conv, ConvMember, Space } from '@im/protocol'
import { im } from '../../client'
import { convEntries as entries, engine } from '../../im/session'
import { card } from '../../contacts/card'
import GroupSettingsDrawer from '../GroupSettingsDrawer.vue'
import MemberPicker from '../MemberPicker.vue'
import { member, nextFrame, track, useFakeLayout } from '../../test/support'

// 群设置自己取群资料和成员：把连接层换成桩；本人固定是王强（9）
vi.mock('../../client', () => ({
  im: {
    state: 'anonymous',
    onStateChange: () => () => {},
    onRetry: () => () => {},
    onPush: () => () => {},
    convs: { get: vi.fn(), members: vi.fn(), robots: vi.fn(), settings: vi.fn(), update: vi.fn() },
    apps: { lookup: vi.fn(), iconUrl: () => undefined },
    spaces: { list: vi.fn() },
  },
}))
vi.mock('../../im/session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../im/session')>()
  const { ref } = await import('vue')
  return { ...actual, meId: ref(9), convEntries: ref([]) }
})

useFakeLayout(800)

const ME = 9
const convEntries = entries as unknown as { value: unknown[] }

/** membersFail：模拟服务端对非成员的响应（取成员列表返回 403）。 */
async function open(conv: Partial<Conv>, roles: Array<[number, string]>, membersFail = false): Promise<ReturnType<typeof mountDrawer>> {
  const members: ConvMember[] = roles.map(([id, role]) => member(id, { [ME]: '王强', 12: '赵磊', 21: '李娜', 31: '刘洋' }[id]!, role))
  vi.mocked(im.convs.get).mockResolvedValue({
    id: 3001,
    type: 'group',
    name: '项目周会',
    member_count: members.length,
    max_seq: 40,
    role: 'member',
    status: 'active',
    joined_seq: 0,
    read_seq: 40,
    unread: 0,
    pinned: false,
    muted: false,
    created_at: '2026-12-01T00:00:00.000Z',
    ...conv,
  })
  if (membersFail) vi.mocked(im.convs.members).mockRejectedValue(new Error('403 forbidden'))
  else vi.mocked(im.convs.members).mockResolvedValue({ items: members })
  const wrapper = mountDrawer()
  await flushPromises()
  await nextFrame()
  await flushPromises()
  return wrapper
}

function mountDrawer() {
  return track(mount(GroupSettingsDrawer, { props: { convId: 3001 }, attachTo: document.body }))
}

type Wrapper = ReturnType<typeof mountDrawer>

/** 成员页里某个人的那一行。 */
function memberRow(wrapper: Wrapper, name: string) {
  return wrapper.findAll('.vl-item .mr').find((row) => row.text().includes(name))
}

function buttonsOf(row: ReturnType<typeof memberRow> | undefined): string[] {
  return row?.findAll('button.btn').map((b) => b.text().trim()) ?? []
}

async function settingsTab(wrapper: Wrapper): Promise<void> {
  await wrapper
    .findAll('[role="tab"]')
    .find((tab) => tab.text().includes('设置'))
    ?.trigger('click')
  await flushPromises()
}

function texts(wrapper: Wrapper, selector: string): string[] {
  return wrapper.findAll(selector).map((el) => el.text().replace(/\s+/g, ' ').trim())
}

beforeEach(() => {
  vi.mocked(im.convs.get).mockReset()
  vi.mocked(im.convs.members).mockReset()
  vi.mocked(im.convs.robots).mockReset().mockResolvedValue({ items: [], can_manage: false, max_robots: 10 })
  vi.mocked(im.spaces.list).mockReset().mockResolvedValue({ items: [] })
})

describe('群设置按角色显示入口', () => {
  it('点别人的头像、姓名弹出资料卡；本人的不能点', async () => {
    const wrapper = await open({ owner_id: ME }, [[ME, 'owner'], [21, 'member']])
    await memberRow(wrapper, '王强')!.get('.mp').trigger('click')
    expect(card.value).toBeUndefined()
    const li = memberRow(wrapper, '李娜')!.get('button.mp')
    await li.trigger('click')
    expect(card.value).toEqual({ id: 21, name: '李娜', anchor: li.element })
    card.value = undefined
  })

  it('群主：设管理员、移出成员、转让群主、改名、群公告、全员禁言、解散；要先转让，没有退出群聊', async () => {
    const wrapper = await open({ owner_id: ME }, [[ME, 'owner'], [21, 'admin'], [12, 'member'], [31, 'member']])
    expect(wrapper.get('.drh .num').text()).toContain('你是群主')
    expect(texts(wrapper, '.gsr .btn')).toContain('添加成员')
    // 群主能移出任何人，包括群管理员（convs.md）
    expect(buttonsOf(memberRow(wrapper, '李娜'))).toEqual(['取消管理员', '移出'])
    expect(buttonsOf(memberRow(wrapper, '赵磊'))).toEqual(['设为管理员', '移出'])
    expect(buttonsOf(memberRow(wrapper, '王强'))).toEqual([])
    expect(texts(wrapper, '.note .btn')).toContain('转让群主…')
    // 移出前写明后果
    await memberRow(wrapper, '赵磊')!.findAll('button').find((b) => b.text() === '移出')!.trigger('click')
    expect(document.body.textContent).toContain('把“赵磊”移出群聊后，对方不能再在群里发消息，也看不到之后的消息；以后重新加入，也不能再从服务器取回移出前的聊天记录。')

    await settingsTab(wrapper)
    expect(texts(wrapper, '.flb')).toEqual(['群名称', '群公告'])
    expect(wrapper.get('#gs-mute-all').text()).toBe('全员禁言')
    expect(texts(wrapper, '.dz .btn')).toEqual(['解散群聊'])
    expect(wrapper.get('.dzn').text()).toContain('群主要先转让群主才能退出')
  })

  it('解散前写明后果：开过群空间的写明文件只有群主还能看，没开过的不写，没取到时带“如果”', async () => {
    const ask = async (): Promise<string> => {
      const wrapper = await open({ owner_id: ME }, [[ME, 'owner'], [12, 'member']])
      await settingsTab(wrapper)
      await wrapper.get('.dz .btn').trigger('click')
      const text = document.body.querySelector('[role="alertdialog"], .dlg, dialog')?.textContent ?? ''
      wrapper.unmount()
      return text
    }
    const files = '解散后只有你还能查看和下载群空间里的文件，其他人都打不开，请先通知大家另存。'
    const none = await ask()
    expect([none.includes('解散“项目周会”后所有成员都退出'), none.includes('群空间')]).toEqual([true, false])
    vi.mocked(im.spaces.list).mockResolvedValue({ items: [{ id: 7, kind: 'group', name: '项目周会' } as Space] })
    const opened = await ask()
    expect([opened.includes(`存档。${files}`), opened.includes('如果')]).toEqual([true, false])
    vi.mocked(im.spaces.list).mockRejectedValue(new Error('503'))
    expect(await ask()).toContain(`如果开过群空间，${files}`)
  })

  it('添加成员：标题写明在做什么，能从最近联系人里选', async () => {
    convEntries.value = [{ kind: 'conv', unread: 0, conv: { id: 5, type: 'direct', max_seq: 0, peer_user: { id: 21, display_name: '李娜' } } }]
    const wrapper = await open({ owner_id: ME }, [[ME, 'owner'], [12, 'member']])
    expect(wrapper.get('#gs-title').text()).toBe('群设置 · 项目周会')
    await wrapper.findAll('.gsr .btn').find((b) => b.text() === '添加成员')!.trigger('click')
    expect(wrapper.get('#gs-title').text()).toBe('添加成员 · 项目周会')
    expect(wrapper.getComponent(MemberPicker).props('recentIds')).toEqual([21])
  })

  it('群管理员：能移出普通成员、改名、群公告、全员禁言、退群；不能设管理员、转让或解散', async () => {
    const wrapper = await open({ owner_id: 12, role: 'admin' }, [[12, 'owner'], [21, 'admin'], [ME, 'admin'], [31, 'member']])
    expect(wrapper.get('.drh .num').text()).toContain('你是群管理员')
    expect(texts(wrapper, '.gsr .btn')).toContain('添加成员')
    expect(buttonsOf(memberRow(wrapper, '赵磊'))).toEqual([])
    expect(buttonsOf(memberRow(wrapper, '李娜'))).toEqual([])
    expect(buttonsOf(memberRow(wrapper, '刘洋'))).toEqual(['移出'])
    expect(texts(wrapper, '.note .btn')).toEqual([])

    await settingsTab(wrapper)
    expect(texts(wrapper, '.flb')).toEqual(['群名称', '群公告'])
    expect(wrapper.find('#gs-mute-all').exists()).toBe(true)
    expect(texts(wrapper, '.dz .btn')).toEqual(['退出群聊'])
    expect(wrapper.get('.dz .btn').attributes('disabled')).toBeUndefined()
  })

  it('普通成员：能添加成员、能退群；看不到设管理员、移出、改名、群公告、全员禁言、解散', async () => {
    const wrapper = await open({ owner_id: 12, role: 'member' }, [[12, 'owner'], [21, 'admin'], [ME, 'member'], [31, 'member']])
    expect(wrapper.get('.drh .num').text()).toContain('你是群成员')
    expect(texts(wrapper, '.gsr .btn')).toContain('添加成员')
    for (const name of ['赵磊', '李娜', '刘洋']) expect(buttonsOf(memberRow(wrapper, name))).toEqual([])
    expect(wrapper.get('.note').text()).toContain('群里的成员都可以添加成员')

    await settingsTab(wrapper)
    expect(texts(wrapper, '.flb')).toEqual([])
    expect(wrapper.find('#gs-mute-all').exists()).toBe(false)
    // @所有人 的系统规则照常显示
    expect(wrapper.get('.sts').text()).toContain('仅群主和群管理员可以使用')
    expect(texts(wrapper, '.dz .btn')).toEqual(['退出群聊'])
  })

  it('部门群：不显示拉人、移人、退群和解散；群管理员仍能改群公告、开全员禁言', async () => {
    const wrapper = await open({ dept_id: 3, name: '信息技术部', role: 'admin' }, [[21, 'admin'], [ME, 'admin'], [12, 'member']])
    expect(wrapper.get('.drh .num').text()).toContain('部门群')
    expect(texts(wrapper, '.gsr .btn')).toEqual([])
    for (const name of ['赵磊', '李娜']) expect(buttonsOf(memberRow(wrapper, name))).toEqual([])
    expect(wrapper.get('.note').text()).toContain('部门群的成员随组织架构自动调整')

    await settingsTab(wrapper)
    expect(texts(wrapper, '.flb')).toEqual(['群公告'])
    expect(wrapper.find('#gs-mute-all').exists()).toBe(true)
    expect(wrapper.find('.dz').exists()).toBe(false)
  })

  it('已解散的群只读：不显示全员禁言、退群和解散，标题说明群已解散', async () => {
    const wrapper = await open({ owner_id: ME, status: 'dissolved' }, [[ME, 'owner'], [21, 'member']], true)
    expect(wrapper.get('.drh .num').text()).toContain('该群聊已解散')
    expect(texts(wrapper, '.gsr .btn')).toEqual([])
    // 不再是成员：不请求成员列表（服务端对非成员返回 403），也不显示旧名单
    expect(im.convs.members).not.toHaveBeenCalled()
    expect(wrapper.findAll('.vl-item .mr')).toHaveLength(0)
    expect(wrapper.get('.gcs').text()).toBe('不在群里时不显示成员')
    await settingsTab(wrapper)
    expect(wrapper.find('#gs-mute-all').exists()).toBe(false)
    expect(wrapper.find('.dz').exists()).toBe(false)
    expect(texts(wrapper, '.flb')).toEqual([])
    // 消息免打扰、置顶是本人的设置，仍然可以改
    expect(wrapper.find('[aria-labelledby="gs-mute"]').exists()).toBe(true)
    expect(wrapper.find('[aria-labelledby="gs-pin"]').exists()).toBe(true)
  })

  it('抽屉开着时在别处改了免打扰、置顶：开关跟着变，点一次就能改回来，没保存的群公告还在', async () => {
    const wrapper = await open({ owner_id: ME }, [[ME, 'owner'], [12, 'member']])
    await settingsTab(wrapper)
    const notice = wrapper.get<HTMLTextAreaElement>('textarea')
    await notice.setValue('周五下午机房停电')
    const mute = wrapper.get('[aria-labelledby="gs-mute"]')
    const pin = wrapper.get('[aria-labelledby="gs-pin"]')
    const state = () => [mute, pin].map((s) => s.attributes('aria-checked'))
    expect(state()).toEqual(['false', 'false'])
    engine.applyLocalConvSettings(3001, { pinned: true, muted: true, hidden_seq: 0 })
    await vi.waitFor(() => expect(state()).toEqual(['true', 'true']))
    vi.mocked(im.convs.settings).mockResolvedValue({ pinned: true, muted: false, hidden_seq: 0 })
    await mute.trigger('click')
    expect(im.convs.settings).toHaveBeenCalledWith(3001, { muted: false })
    await vi.waitFor(() => expect(state()).toEqual(['false', 'true']))
    expect(notice.element.value).toBe('周五下午机房停电')
  })

  it('保存一项、开关全员禁言：另外写了一半的留着；没改过的跟着变；公告保存后去掉首尾空格', async () => {
    const wrapper = await open({ owner_id: ME, notice: { text: '旧公告' } as never }, [[ME, 'owner'], [12, 'member']])
    await settingsTab(wrapper)
    let server = await im.convs.get(3001)
    vi.mocked(im.convs.update).mockImplementation(async (_, req) => {
      server = { ...server, ...req, notice: req.notice === undefined ? server.notice : { text: req.notice } } as never
      vi.mocked(im.convs.get).mockResolvedValue(server)
      return server
    })
    const name = wrapper.get<HTMLInputElement>('input[maxlength="30"]')
    const notice = wrapper.get<HTMLTextAreaElement>('textarea')
    const now = () => [name.element.value, notice.element.value]
    const click = async (text: string) => {
      await wrapper.findAll('button').find((b) => b.text().trim() === text)!.trigger('click')
      await flushPromises()
    }
    await notice.setValue(' 周五下午机房停电 ')
    await name.setValue('新群名')
    await click('保存')
    expect(now()).toEqual(['新群名', ' 周五下午机房停电 '])
    await name.setValue('又想改')
    await wrapper.get('[aria-labelledby="gs-mute-all"]').trigger('click')
    await flushPromises()
    expect([server.mute_all, ...now()]).toEqual([true, '又想改', ' 周五下午机房停电 '])
    await click('保存公告')
    expect(now()).toEqual(['又想改', '周五下午机房停电'])
    // 没改过的：别处改的公告随下一次刷新换上
    server = { ...server, notice: { text: '别处改的' } } as never
    await click('保存')
    expect(now()).toEqual(['又想改', '别处改的'])
  })

  it('已退出的群：不显示添加成员、移出、退群', async () => {
    const wrapper = await open({ owner_id: 12, role: 'member', status: 'left' }, [[12, 'owner'], [ME, 'member']])
    expect(wrapper.get('.drh .num').text()).toContain('你已退出该群聊')
    expect(texts(wrapper, '.gsr .btn')).toEqual([])
    await settingsTab(wrapper)
    expect(wrapper.find('.dz').exists()).toBe(false)
  })

  it('打开后焦点在抽屉里，Esc 关闭；有确认弹窗时 Esc 只关弹窗', async () => {
    const wrapper = await open({ owner_id: ME, role: 'owner' }, [[ME, 'owner'], [21, 'member']])
    expect(document.activeElement).toBe(wrapper.get('.gsd').element)
    await settingsTab(wrapper)
    await wrapper.findAll('.dz .btn').at(-1)!.trigger('click')
    expect(wrapper.find('[role=alertdialog]').exists()).toBe(true)
    const esc = () => document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    esc()
    await flushPromises()
    expect(wrapper.find('[role=alertdialog]').exists()).toBe(false)
    expect(wrapper.emitted('close')).toBeUndefined()
    esc()
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('被移出的群：不请求成员列表，抽屉照常打开并说明现状', async () => {
    const wrapper = await open({ owner_id: 12, role: 'member', status: 'removed' }, [], true)
    expect(wrapper.find('[role="dialog"]').exists()).toBe(true)
    expect(wrapper.get('.drh .num').text()).toContain('你已被移出该群聊')
    expect(im.convs.members).not.toHaveBeenCalled()
    expect(wrapper.emitted('close')).toBeUndefined()
  })
})
