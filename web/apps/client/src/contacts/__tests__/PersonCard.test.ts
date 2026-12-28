/** 小资料卡：点成员、头像弹出；谁有“发消息”，看不到时写什么，什么时候收起。 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { Ref } from 'vue'
import { ApiError } from '@im/core'
import type { OrgContact } from '@im/protocol'
import { im } from '../../client'
import { activeConvId, book, bookTick, openDirect } from '../../im/session'
import { contact, track } from '../../test/support'
import { card, togglePerson } from '../card'
import PersonCard from '../PersonCard.vue'

vi.mock('../../client', () => ({
  im: { state: 'online', onStateChange: () => () => {}, onRetry: () => () => {}, onPush: () => () => {}, org: { user: vi.fn(), presence: vi.fn() } },
}))
vi.mock('../../im/session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../im/session')>()
  const { ref } = await import('vue')
  return { ...actual, bookTick: ref(0), meId: ref(9), activeConvId: ref(1), openDirect: vi.fn() }
})

const LI: OrgContact = contact({ id: 21, display_name: '李娜', depts: [{ dept_id: 3, title: '部门副主任', primary: true, sort: 2 }], extension: '8002', office: '三楼 309', restricted: ['phone'], signature: '周五在机房' })

const box = () => document.querySelector<HTMLElement>('.im-pop')
const text = () => box()?.textContent?.replace(/\s+/g, ' ').trim()
const send = () => box()?.querySelector<HTMLElement>('.btn-p')

let anchor: HTMLElement
async function open(id: number, name: string): Promise<void> {
  track(mount(PersonCard, { attachTo: document.body }))
  togglePerson(id, name, anchor)
  await flushPromises()
}

beforeEach(() => {
  document.body.innerHTML = '<button id="a"></button>'
  anchor = document.getElementById('a')!
  book.clear()
  book.apply({ mode: 'full', version: 'v1', depts: [{ id: 3, parent_id: null as unknown as number, name: '信息技术部', sort: 1 }], users: [LI], removed_dept_ids: [], removed_user_ids: [] })
  vi.mocked(openDirect).mockReset()
  vi.mocked(im.org.presence).mockReset().mockResolvedValue([{ user_id: 21, status: 'busy', note: '会议中' }])
  vi.mocked(im.org.user).mockReset().mockResolvedValue(LI)
})

describe('小资料卡', () => {
  it('职务和部门、状态、个性签名、按规则可见的字段；点“发消息”收起并打开单聊', async () => {
    await open(21, '李娜')
    expect(text()).toContain('李娜部门副主任 · 信息技术部忙碌 · 会议中')
    expect(box()!.querySelector('.sig')!.textContent!.trim()).toBe('周五在机房')
    expect(Array.from(box()!.querySelectorAll('dd')).map((d) => d.textContent!.trim())).toEqual(['8002', '按单位规定不公开', '三楼 309'])
    send()!.click()
    await flushPromises()
    expect([vi.mocked(openDirect).mock.calls, box()]).toEqual([[[21]], null])
  })

  it('只有姓名的人：没有“发消息”和联系方式，不查在线状态；停用的、本人也没有“发消息”', async () => {
    vi.mocked(im.org.user).mockResolvedValue({ id: 54, display_name: '黄磊', limited: true } as OrgContact)
    await open(54, '黄磊')
    expect(text()).toContain('不在你的通讯录可见范围内，只显示姓名')
    expect([send(), box()!.querySelector('dl'), box()!.querySelector('.stx'), vi.mocked(im.org.presence).mock.calls.length]).toEqual([null, null, null, 0])
    for (const u of [{ ...LI, disabled: true }, { ...LI, id: 9 }]) {
      vi.mocked(im.org.user).mockResolvedValue(u)
      card.value = { id: u.id, name: u.display_name, anchor }
      await flushPromises()
      expect([box()!.querySelectorAll('dd').length, send()]).toEqual([3, null])
    }
  })

  it('已经看不到这个人：不留旧资料，写明原因；只是没连上就沿用通讯录里的', async () => {
    vi.mocked(im.org.user).mockRejectedValue(new ApiError(404, 'not_found', '用户不存在'))
    await open(21, '李娜')
    expect(text()).toContain('现在看不到这个人的资料')
    expect([box()!.querySelector('dl'), box()!.querySelector('.sig'), send()]).toEqual([null, null, null])
    vi.mocked(im.org.user).mockRejectedValue(new TypeError('Failed to fetch'))
    ;(bookTick as Ref<number>).value++
    await flushPromises()
    expect([text()!.includes('三楼 309'), !!send()]).toEqual([true, true])
  })

  it('先点的人后返回：不盖掉后点的', async () => {
    let late = (_: OrgContact): void => undefined
    vi.mocked(im.org.user).mockReturnValueOnce(new Promise((r) => (late = r)))
    await open(21, '李娜')
    vi.mocked(im.org.user).mockResolvedValue(contact({ id: 12, display_name: '赵磊' }))
    card.value = { id: 12, name: '赵磊', anchor }
    await flushPromises()
    late(LI)
    await flushPromises()
    expect(text()).toContain('赵磊')
  })

  it('收起：再点同一处、点外面、换会话、头像从页面上没了；按 Esc 焦点回到头像，下面的抽屉不跟着关', async () => {
    await open(21, '李娜')
    const again = async () => {
      expect(box()).toBeNull()
      togglePerson(21, '李娜', anchor)
      await flushPromises()
      expect(box()).not.toBeNull()
    }
    togglePerson(21, '李娜', anchor)
    await flushPromises()
    await again()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    await again()
    activeConvId.value = 2
    await flushPromises()
    await again()
    const below = vi.fn()
    window.addEventListener('keydown', below)
    box()!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    window.removeEventListener('keydown', below)
    await flushPromises()
    expect([below.mock.calls.length, document.activeElement]).toEqual([0, anchor])
    await again()
    anchor.remove()
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(box()).toBeNull()
  })

  it('下面放不下就放到头像上面，不盖住头像', async () => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(200)
    vi.spyOn(anchor, 'getBoundingClientRect').mockReturnValue({ top: 600, bottom: 636, left: 20, right: 56 } as DOMRect)
    await open(21, '李娜')
    expect(box()!.style.top).toBe('392px')
    vi.restoreAllMocks()
  })
})
