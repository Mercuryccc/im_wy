import { describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { OrgContact } from '@im/protocol'
import type { StoredConversation } from '@im/core'
import type { ConvEntry } from '../../im/session'
import ConversationList from '../ConversationList.vue'
import { contact, track } from '../../test/support'

interface Display {
  title: string
  preview: string
  time: number
  mention: boolean
}

const AT = Date.parse('2026-12-18T02:30:00.000Z')

function entry(partial: Partial<StoredConversation> & { id: number }, unread = 0, kind: ConvEntry['kind'] = 'conv'): ConvEntry {
  return { kind, conv: { type: 'direct', max_seq: 0, ...partial }, unread }
}

const group = entry({ id: 3001, type: 'group', name: '项目周会', pinned: true }, 3)
const zhang = entry({ id: 2048, peer_user: { id: 31, display_name: '张伟' }, muted: true }, 120)
const li = entry({ id: 2049, peer_user: { id: 21, display_name: '李娜' } })
const self = entry({ id: 4001, type: 'self', title: '文件传输助手', peer_user: undefined }, 0)
const app = entry({ id: 5001, type: 'app', peer_app_id: 5, peer_user: undefined })
const ai = entry({ id: 5002, type: 'app', peer_app_id: 9, peer_user: undefined }, 2, 'ai')

function display(e: ConvEntry): Display {
  const c = e.conv
  return {
    title: e.kind === 'ai' ? 'AI 助手' : (c.name ?? c.peer_user?.display_name ?? c.title ?? ''),
    preview: e === group ? '张伟：这个口径和财务那边确认了吗？' : '收到，我下午看完给意见。',
    time: AT,
    mention: e === li,
  }
}

function mountList(entries: ConvEntry[], searchContacts: (q: string) => OrgContact[] = () => []) {
  return track(
    mount(ConversationList, {
      props: { entries, activeId: zhang.conv.id, display, avatarOf: () => undefined, searchContacts },
      attachTo: document.body,
    }),
  )
}

function menuItems(): string[] {
  return [...document.body.querySelectorAll('[role="menu"] [role="menuitem"]')].map((b) => b.textContent?.trim() ?? '')
}

function clickMenuItem(label: string): void {
  const item = [...document.body.querySelectorAll('[role="menu"] [role="menuitem"]')].find((b) => b.textContent?.includes(label))
  item?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
}

it('最后一条没发出去：摘要前面写明', async () => {
  const w = mountList([group, li])
  await w.setProps({ display: (e: ConvEntry) => ({ ...display(e), failed: e === group }) })
  expect(w.findAll('.cp').map((p) => p.text())).toEqual(['[发送失败] 张伟：这个口径和财务那边确认了吗？', '[有人@我] 收到，我下午看完给意见。'])
})

describe('会话总结', () => {
  const open = async (summary: { problem?: string; note?: string }, i: number) => {
    const wrapper = mountList([group, li])
    await wrapper.setProps({ summary })
    await wrapper.findAll('[role="listitem"]')[i]!.trigger('contextmenu')
    await flushPromises()
    return wrapper
  }

  it('菜单里总结未读、总结今天；没有未读的只有总结今天；可能用公网模型时写明', async () => {
    const wrapper = await open({ note: '内容会脱敏后发给第三方模型' }, 0)
    expect(menuItems()).toEqual(expect.arrayContaining(['总结未读', '总结今天']))
    expect(document.body.querySelector('[role="menu"] p')?.textContent).toContain('内容会脱敏后发给第三方模型')
    clickMenuItem('总结未读')
    expect(wrapper.emitted('summarize')).toEqual([[3001, 'unread']])
    wrapper.unmount()
    await open({}, 1)
    expect(menuItems().filter((t) => t.startsWith('总结'))).toEqual(['总结今天'])
  })

  it('用不了时写明原因，没有能点的', async () => {
    await open({ problem: '恢复连接后可用' }, 0)
    expect(menuItems().some((t) => t.startsWith('总结'))).toBe(false)
    expect(document.body.querySelector('[role="menu"] p')?.textContent).toContain('总结：恢复连接后可用')
  })
})

describe('会话列表', () => {
  it('每行显示标题、摘要、置顶和免打扰图标、未读数；当前会话高亮', () => {
    const wrapper = mountList([group, zhang, li])
    const rows = wrapper.findAll('[role="listitem"]')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.text()).toContain('项目周会')
    expect(rows[0]!.find('[aria-label="已置顶"]').exists()).toBe(true)
    expect(rows[0]!.find('.bdg').text()).toBe('3')
    // 超过 99 显示 99+；免打扰的会话未读数不飘红
    expect(rows[1]!.text()).toContain('张伟')
    expect(rows[1]!.find('[aria-label="已免打扰"]').exists()).toBe(true)
    expect(rows[1]!.find('.bdg').text()).toBe('99+')
    expect(rows[1]!.find('.bdg').classes()).toContain('mt')
    expect(rows[1]!.attributes('aria-current')).toBe('true')
    // 有人 @ 我
    expect(rows[2]!.text()).toContain('[有人@我]')
    expect(wrapper.get('h1').text()).toBe('消息123 条未读')
  })

  it('应用和 AI 会话带标签', () => {
    const wrapper = mountList([self, app, ai])
    const rows = wrapper.findAll('[role="listitem"]')
    expect(rows[0]!.text()).toContain('文件传输助手')
    expect(rows[0]!.find('.tg').exists()).toBe(false)
    expect(rows[1]!.find('.tg').text()).toBe('应用')
    expect(rows[2]!.text()).toContain('AI 助手')
    expect(rows[2]!.find('.tg').text()).toBe('AI')
  })

  it('降级时 AI 助手用不了：标签不再是琥珀色', async () => {
    const wrapper = mountList([ai])
    expect(wrapper.get('.tg').classes()).toContain('am')
    await wrapper.setProps({ offline: { online: 1, groupOnline: () => undefined, waiting: new Map() } })
    expect([wrapper.get('.ci').classes().includes('off'), wrapper.get('.tg').classes().includes('am')]).toEqual([true, false])
  })

  it('“AI 助手”入口没有会话操作：置顶、免打扰、从列表移除都不能作用到某个对话上', async () => {
    const wrapper = mountList([{ ...ai, conv: { ...ai.conv, pinned: true, muted: true } }])
    const row = wrapper.get('[role="listitem"]')
    await row.trigger('contextmenu')
    await flushPromises()
    expect([row.find('.mo').exists(), row.find('.ico').exists(), row.find('.pin').exists(), menuItems()]).toEqual([false, false, false, []])
  })

  it('点一行抛出 select；「···」菜单里置顶、免打扰、群设置、从列表移除', async () => {
    const wrapper = mountList([group, zhang])
    await wrapper.findAll('.ci-main')[0]!.trigger('click')
    expect(wrapper.emitted('select')?.[0]).toEqual([group])

    await wrapper.findAll('.mo')[0]!.trigger('click')
    await flushPromises()
    expect(menuItems()).toEqual(['取消置顶', '消息免打扰', '群设置…', '从列表移除'])
    clickMenuItem('取消置顶')
    await flushPromises()
    expect(wrapper.emitted('pin')?.[0]).toEqual([3001, false])
    // 选完菜单收起
    expect(document.body.querySelector('[role="menu"]')).toBeNull()

    await wrapper.findAll('.mo')[1]!.trigger('click')
    await flushPromises()
    // 单聊没有群设置
    expect(menuItems()).toEqual(['置顶会话', '取消消息免打扰', '从列表移除'])
    clickMenuItem('取消消息免打扰')
    clickMenuItem('从列表移除')
    await flushPromises()
    expect(wrapper.emitted('mute')?.[0]).toEqual([2048, false])
    expect(wrapper.emitted('hide')?.[0]).toEqual([2048])
  })

  it('搜索按标题过滤会话，命中通讯录的人给出“发消息”；最后一条是到搜索页搜聊天记录的入口', async () => {
    const hits = [contact({ id: 21, display_name: '李娜' }), contact({ id: 22, display_name: '李四' })]
    const wrapper = mountList([group, zhang], (q) => hits.filter((c) => c.display_name.includes(q)))
    await wrapper.get('input[type="search"]').setValue('李')
    const rows = wrapper.findAll('[role="listitem"]')
    expect(rows).toHaveLength(3)
    expect(rows.every((r) => r.classes('hit'))).toBe(true)
    expect(rows[0]!.text()).toContain('发消息')
    expect(rows[0]!.text()).toContain('通讯录')
    await rows[1]!.find('.ci-main').trigger('click')
    expect(wrapper.emitted('openDirect')?.[0]).toEqual([22])
    expect(rows[2]!.text()).toContain('在聊天记录和文件里搜索')
    expect(rows[2]!.text()).toContain('找到“李”出现过的消息和文件')
    await rows[2]!.find('.ci-main').trigger('click')
    expect(wrapper.emitted('searchMessages')?.[0]).toEqual(['李'])
  })

  it('从列表移除了的群：平时不显示，搜群名找得到，点了打开；不出现“没有匹配的会话”', async () => {
    const hidden = { id: 3009, type: 'group', name: 'Alpha 联调群', member_count: 6, max_seq: 0 } as StoredConversation
    const wrapper = mountList([group])
    await wrapper.setProps({ unlistedGroups: [hidden] })
    expect(wrapper.findAll('.ci')).toHaveLength(1)
    await wrapper.get('input[type="search"]').setValue('alpha')
    const row = wrapper.findAll('.ci.hit')[0]!
    expect([row.get('.cn').text(), row.get('.cp').text(), row.get('.lk').text()]).toEqual(['Alpha 联调群', '6 人', '打开'])
    expect(wrapper.find('.cl-empty').exists()).toBe(false)
    await row.get('.ci-main').trigger('click')
    expect(wrapper.emitted('select')).toEqual([[{ kind: 'conv', conv: hidden, unread: 0 }]])
    await wrapper.get('input[type="search"]').setValue('不存在')
    expect(wrapper.find('.cl-empty').exists()).toBe(true)
  })

  it('搜到自己：写“文件传输助手”，不写“发消息”', async () => {
    const wrapper = mountList([group], () => [contact({ id: 9, display_name: '王强' }), contact({ id: 21, display_name: '李娜' })])
    await wrapper.setProps({ meId: 9 })
    await wrapper.get('input[type="search"]').setValue('王')
    expect(wrapper.findAll('.hit .lk').slice(0, 2).map((e) => e.text())).toEqual(['文件传输助手', '发消息'])
  })

  it('还没有文件传输助手的会话时，搜索给出“打开”入口', async () => {
    const wrapper = mountList([group])
    await wrapper.get('input[type="search"]').setValue('文件')
    const row = wrapper.findAll('.ci.hit')[0]!
    expect(row.text()).toContain('文件传输助手')
    await row.find('.ci-main').trigger('click')
    expect(wrapper.emitted('openSelf')).toHaveLength(1)
  })

  it('没有匹配时显示空态；标题栏的加号发起群聊', async () => {
    const wrapper = mountList([group])
    await wrapper.get('input[type="search"]').setValue('不存在的会话')
    expect(wrapper.get('.cl-empty').text()).toContain('没有匹配的会话')
    await wrapper.get('[aria-label="发起群聊"]').trigger('click')
    expect(wrapper.emitted('createGroup')).toHaveLength(1)
  })
})
