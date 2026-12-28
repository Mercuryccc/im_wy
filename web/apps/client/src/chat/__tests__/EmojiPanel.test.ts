import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { Sticker } from '@im/protocol'
import { imageFetchers } from '../../im/images'
import EmojiPanel from '../EmojiPanel.vue'
import MessageRow from '../MessageRow.vue'
import type { MessageVM } from '../rows'
import { track } from '../../test/support'

/** 不真的去取缩略图、原图：一直停在“加载中”。 */
const fetchers = { ...imageFetchers }
beforeEach(() => {
  imageFetchers.thumb = () => new Promise<Blob>(() => {})
  imageFetchers.original = () => new Promise<Blob>(() => {})
})
afterEach(() => Object.assign(imageFetchers, fetchers))

function sticker(id: number, name = `表情${id}.gif`): Sticker {
  return { id, file: { id: 90000 + id, name, size: 4800, mime: 'image/gif' }, width: 240, height: 240, created_at: '2027-01-11T02:20:00.000Z' }
}

function mountPanel(props: Partial<{ stickers: Sticker[]; loaded: boolean; failed: boolean; adding: number; tab: 'emoji' | 'sticker' }> = {}) {
  return track(
    mount(EmojiPanel, {
      props: { stickers: [], loaded: true, failed: false, adding: 0, tab: 'sticker', ...props },
      attachTo: document.body,
    }),
  )
}

describe('表情面板', () => {
  it('表情页：点表情交给输入框插入；切到“收藏”页时要求取列表', async () => {
    const wrapper = mountPanel({ tab: 'emoji', loaded: false })
    await wrapper.get('button[aria-label="👍"]').trigger('click')
    expect(wrapper.emitted('emoji')).toEqual([['👍']])
    expect(wrapper.emitted('needStickers')).toBeUndefined()
    const tabs = wrapper.findAll('.ep-tabs button')
    expect(tabs.map((b) => b.text())).toEqual(['表情', '收藏'])
    await tabs[1]!.trigger('click')
    expect(wrapper.emitted('update:tab')).toEqual([['sticker']])
    await wrapper.setProps({ tab: 'sticker' })
    expect(wrapper.emitted('needStickers')).toHaveLength(1)
  })

  it('打开时就在“收藏”页：马上要求取列表；取的过程中和第一次失败时的提示', async () => {
    const wrapper = mountPanel({ loaded: false })
    expect(wrapper.emitted('needStickers')).toHaveLength(1)
    expect(wrapper.get('.ep-note').text()).toBe('正在取收藏的表情…')
    await wrapper.setProps({ failed: true })
    expect(wrapper.get('.ep-note').text()).toContain('收藏的表情没有取到')
    await wrapper.get('.ep-note button').trigger('click')
    expect(wrapper.emitted('needStickers')).toHaveLength(2)
  })

  it('收藏页：点表情发出；数量和上限；还没有收藏时说明怎么添加', async () => {
    const list = [sticker(1), sticker(2), sticker(3)]
    const wrapper = mountPanel({ stickers: list })
    expect(wrapper.findAll('.ep-tabs button')[1]!.text()).toBe('收藏3')
    expect(wrapper.get('.ep-foot .num').text()).toBe('3 / 300')
    await wrapper.get('button[aria-label="发送收藏的表情 2"]').trigger('click')
    expect(wrapper.emitted('sendSticker')).toEqual([[list[1]]])
    await wrapper.setProps({ stickers: [] })
    expect(wrapper.get('.ep-empty').text()).toContain('还没有收藏的表情')
  })

  it('“+”从本机添加：选的每张图片各发一次，选完清空；正在添加或已满时不能点', async () => {
    const wrapper = mountPanel({ stickers: [sticker(1)] })
    const input = wrapper.get('input[type="file"]')
    expect(input.attributes('accept')).toBe('.gif,.png,.jpg,.jpeg,.webp')
    const a = new File(['a'], '好的.png', { type: 'image/png' })
    const b = new File(['b'], '收到.gif', { type: 'image/gif' })
    Object.defineProperty(input.element, 'files', { value: [a, b], configurable: true })
    await input.trigger('change')
    expect(wrapper.emitted('addSticker')).toEqual([[a], [b]])
    expect((input.element as HTMLInputElement).value).toBe('')

    await wrapper.setProps({ adding: 1 })
    expect(wrapper.get('.stk-add').attributes('disabled')).toBeDefined()
    expect(wrapper.get('.stk-add').attributes('aria-label')).toBe('正在添加表情')
    await wrapper.setProps({ adding: 0, stickers: Array.from({ length: 300 }, (_, i) => sticker(i + 1)) })
    expect(wrapper.get('.stk-add').attributes('disabled')).toBeDefined()
  })

  it('右键菜单：第一个只有“删除”，其他的可以“移到最前”', async () => {
    const wrapper = mountPanel({ stickers: [sticker(1), sticker(2)] })
    await wrapper.get('button[aria-label="发送收藏的表情 1"]').trigger('contextmenu')
    expect(wrapper.findAll('.stk-menu button').map((b) => b.text())).toEqual(['删除'])
    await wrapper.get('.stk-menu button').trigger('click')
    expect(wrapper.emitted('deleteSticker')).toEqual([[1]])
    expect(wrapper.find('.stk-menu').exists()).toBe(false)

    await wrapper.get('button[aria-label="发送收藏的表情 2"]').trigger('contextmenu')
    expect(wrapper.findAll('.stk-menu button').map((b) => b.text())).toEqual(['移到最前', '删除'])
    await wrapper.findAll('.stk-menu button')[0]!.trigger('click')
    expect(wrapper.emitted('moveSticker')).toEqual([[2, 0]])
    expect(wrapper.emitted('sendSticker')).toBeUndefined()
  })

  it('拖动排序：拖到哪个格子就挪到那个位置；别处拖进来的东西不理', async () => {
    const wrapper = mountPanel({ stickers: [sticker(1), sticker(2), sticker(3)] })
    const cells = wrapper.findAll('.stk-cell')
    await cells[0]!.trigger('dragover')
    await cells[0]!.trigger('drop')
    expect(wrapper.emitted('moveSticker')).toBeUndefined()

    await cells[2]!.trigger('dragstart')
    await cells[0]!.trigger('dragover')
    expect(cells[0]!.classes()).toContain('over')
    expect(cells[2]!.classes()).toContain('dragging')
    await cells[0]!.trigger('drop')
    expect(wrapper.emitted('moveSticker')).toEqual([[3, 0]])
    expect(cells[0]!.classes()).not.toContain('over')
  })
})

function stickerVm(over: Partial<MessageVM> = {}): MessageVM {
  return {
    kind: 'message',
    key: 'm1',
    seq: 12,
    mine: false,
    senderId: 21,
    senderKind: 'user',
    senderName: '李娜',
    roleTag: '',
    tag: '',
    time: '10:20',
    text: '[表情]',
    copy: '',
    segments: [],
    summary: '[表情]',
    file: { kind: 'sticker', id: 90211, name: '收到.gif', size: 48213, mime: 'image/gif', width: 240, height: 120 },
    app: undefined,
    from: '李娜',
    record: undefined,
    quote: undefined,
    read: undefined,
    state: undefined,
    error: undefined,
    canQuote: true,
    forward: 'any',
    canRecall: false,
    recallDeadline: undefined, recallWindowMs: 120_000,
    createdAt: Date.parse('2027-01-11T02:20:00.000Z'),
    ...over,
  }
}

function mountRow(vm: MessageVM) {
  return track(
    mount(MessageRow, {
      props: { vm, avatarOf: () => undefined, nameOf: () => undefined, highlight: false, now: vm.createdAt },
      attachTo: document.body,
    }),
  )
}

/** 按 Esc 收起已经打开的菜单（浮层在 body 里，挂着的组件到测试结束才卸载）。 */
async function closeMenus(): Promise<void> {
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
  await flushPromises()
}

function menuItems(): string[] {
  return Array.from(document.querySelectorAll('.im-pop [role="menuitem"]')).map((b) => b.textContent?.trim() ?? '')
}

describe('表情消息', () => {
  it('按原图比例缩进 160 × 160 显示，不带气泡；菜单里有“添加到表情”，没有“复制”', async () => {
    const wrapper = mountRow(stickerVm())
    const box = wrapper.get('.stk-msg')
    expect(box.attributes('style')).toContain('width: 160px')
    expect(box.attributes('style')).toContain('height: 80px')
    expect(wrapper.find('.bub').exists()).toBe(false)
    await wrapper.get('button[aria-label="消息操作"]').trigger('click')
    expect(menuItems()).toContain('添加到表情')
    expect(menuItems()).not.toContain('复制')
    const add = Array.from(document.querySelectorAll<HTMLButtonElement>('.im-pop [role="menuitem"]')).find((b) => b.textContent?.includes('添加到表情'))!
    add.click()
    expect(wrapper.emitted('addSticker')?.[0]?.[0]).toMatchObject({ key: 'm1' })
  })

  it('本人发出中的表情半透明；图片消息也能“添加到表情”，文件消息、没上传的图片不能', async () => {
    const mine = mountRow(stickerVm({ mine: true, state: 'sending' }))
    expect(mine.get('.stk-msg').classes()).toContain('pending')
    // 没发出去的不变淡：要一直留着给人看
    expect(mountRow(stickerVm({ mine: true, state: 'failed' })).get('.stk-msg').classes()).not.toContain('pending')
    await closeMenus()

    const image = mountRow(stickerVm({ file: { kind: 'image', id: 501, name: '机房平面图.png', size: 18865, width: 1200, height: 760 }, text: '[图片]', summary: '[图片]' }))
    await image.get('button[aria-label="消息操作"]').trigger('click')
    expect(menuItems()).toContain('添加到表情')
    await closeMenus()

    const pending = mountRow(stickerVm({ file: { kind: 'image', id: 0, name: '截图.png', size: 1000 } }))
    await pending.get('button[aria-label="消息操作"]').trigger('click')
    expect(menuItems()).not.toContain('添加到表情')
    await closeMenus()

    const file = mountRow(stickerVm({ file: { kind: 'file', id: 502, name: '方案.docx', size: 2000 }, text: '[文件] 方案.docx' }))
    await file.get('button[aria-label="消息操作"]').trigger('click')
    expect(menuItems()).not.toContain('添加到表情')
    expect(menuItems()).not.toContain('复制')
  })
})
