import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { conversationCaps, type StoredConversation } from '@im/core'
import type { ConvMember } from '@im/protocol'
import GroupInfoPanel from '../GroupInfoPanel.vue'
import { conv, member, track } from '../../test/support'

const ME = 9

function mountPanel(partial: Partial<StoredConversation>, members: ConvMember[] = [member(ME, '王强', 'owner'), member(21, '李娜')]) {
  const c = conv({ id: 3001, name: '项目周会', owner_id: ME, ...partial })
  return track(
    mount(GroupInfoPanel, {
      props: { conv: c, caps: conversationCaps(c, ME), members, meId: ME, nameOf: () => undefined, avatarOf: () => undefined },
    }),
  )
}

/** 三张卡片：群公告、成员、设置；群文件和群机器人由聊天页放进来。 */
function sections(wrapper: ReturnType<typeof mountPanel>) {
  const all = wrapper.findAll('.card.sec')
  return { members: all[1]! }
}

describe('群信息栏', () => {
  it('在群里：显示成员人数和管理入口', () => {
    const { members } = sections(mountPanel({}))
    expect(members.text()).toContain('成员2')
    expect(members.text()).toContain('管理')
    expect(members.findAll('.mm .ell').map((m) => m.text())).toEqual(['王强', '李娜'])
  })

  it('点别的成员弹出资料卡；本人的不能点', async () => {
    const wrapper = mountPanel({})
    const [me, li] = wrapper.findAll('.mm')
    await me!.trigger('click')
    expect([me!.element.tagName, wrapper.emitted('person')]).toEqual(['SPAN', undefined])
    await li!.trigger('click')
    expect(wrapper.emitted('person')).toEqual([[{ id: 21, display_name: '李娜' }, li!.element]])
  })

  it('已解散的群：不显示人数、成员和管理入口', () => {
    // 传进来的还是解散前取到的名单：界面不能再把它显示出来
    const { members } = sections(mountPanel({ status: 'dissolved', member_count: 0 }))
    expect(members.text()).toContain('不在群里时不显示成员')
    expect(members.text()).not.toContain('成员0')
    expect(members.findAll('.mm')).toHaveLength(0)
    expect(members.find('button').exists()).toBe(false)
  })

  it('没有公告：能改的、不能改的、已经不在群里的说法不同', () => {
    const text = (c: Partial<StoredConversation>) => mountPanel(c).get('.ip').text()
    expect([text({}), text({ owner_id: 12, role: 'member' }), text({ status: 'dissolved' })]).toEqual(['还没有群公告', '群主和群管理员可以设置群公告', '没有群公告'])
  })

  it('被移出的群：没有“查看全部”，只有群公告、本人的免打扰和置顶', () => {
    const wrapper = mountPanel({ owner_id: 12, role: 'member', status: 'removed' })
    const { members } = sections(wrapper)
    expect(members.find('button').exists()).toBe(false)
    expect(wrapper.find('[aria-labelledby="lb-mute"]').exists()).toBe(true)
    expect(wrapper.find('[aria-labelledby="lb-pin"]').exists()).toBe(true)
  })

  it('成员格两行：1K 每行 5 格、2K 每行 6 格，放不下时最后一格是剩下的人数', async () => {
    const members = Array.from({ length: 23 }, (_, i) => member(100 + i, `成员${i}`))
    const wrapper = mountPanel({}, members)
    const widen = async (px: number) => {
      vi.stubGlobal('innerWidth', px)
      window.dispatchEvent(new Event('resize'))
      await wrapper.vm.$nextTick()
    }
    await widen(1920)
    expect(wrapper.findAll('.mm')).toHaveLength(10)
    expect(wrapper.get('.more').text()).toBe('+14')
    await widen(2560)
    expect(wrapper.findAll('.mm')).toHaveLength(12)
    expect(wrapper.get('.more').text()).toBe('+12')
    await wrapper.setProps({ members: members.slice(0, 12) })
    expect(wrapper.findAll('.mm')).toHaveLength(12)
    expect(wrapper.find('.more').exists()).toBe(false)
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  window.dispatchEvent(new Event('resize'))
})
