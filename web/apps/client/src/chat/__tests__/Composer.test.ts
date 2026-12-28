import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { h } from 'vue'
import type { ConvMember, TextContent } from '@im/protocol'
import type { MessageVM } from '../rows'
import type { TextSpan } from '../../ai/writing'
import Composer from '../Composer.vue'
import { clearDrafts } from '../drafts'
import { member, track } from '../../test/support'

interface ComposerProps {
  convId: number
  members: ConvMember[]
  nameOf: (id: number) => string | undefined
  avatarOf: (userId: number) => number | undefined
  canMentionAll: boolean
  ai?: { problem?: string; mayUsePublic?: boolean }
  writing?: { problem?: string }
  quote: MessageVM | null
  sendKey: 'enter' | 'ctrl-enter'
}

const names: Record<number, string> = { 9: '王强', 21: '李娜', 31: '刘洋' }

function mountComposer(props: Partial<ComposerProps> = {}) {
  return track(
    mount(Composer, {
      props: { convId: 1, members: [member(21, '李娜'), member(31, '刘洋'), member(9, '王强')], nameOf: (id) => names[id], avatarOf: () => undefined, canMentionAll: false, quote: null, sendKey: 'enter', ...props },
      attachTo: document.body,
    }),
  )
}

function textarea(wrapper: ReturnType<typeof mountComposer>): HTMLTextAreaElement {
  return wrapper.get('textarea').element as HTMLTextAreaElement
}

function sent(wrapper: ReturnType<typeof mountComposer>): Array<[string, { mentions: number[]; mentionAll: boolean; mentionAi: boolean }]> {
  return (wrapper.emitted('send') ?? []) as Array<[string, { mentions: number[]; mentionAll: boolean; mentionAi: boolean }]>
}

const reedit = (wrapper: ReturnType<typeof mountComposer>, content: TextContent) => (wrapper.vm as unknown as { reedit: (c: TextContent) => string | undefined }).reedit(content)

/** 候选项的文字：人员项是“头像首字 姓名”，“所有人”项带一句说明。 */
function options(wrapper: ReturnType<typeof mountComposer>): string[] {
  return wrapper.findAll('.at-panel [role="option"]').map((o) => o.text().replace(/\s+/g, ' ').trim())
}

/** 输入法组字时按下的回车（isComposing 为只读属性，只能这样造）。 */
function composingEnter(el: HTMLTextAreaElement): KeyboardEvent {
  const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
  Object.defineProperty(event, 'isComposing', { value: true })
  el.dispatchEvent(event)
  return event
}

beforeEach(clearDrafts)

describe('AI 写作', () => {
  type Panel = { keyboard: boolean; selected?: TextSpan; draft: string; apply: (mode: 'replace' | 'insert', result: string, target?: TextSpan) => string | undefined; close: () => void }
  function open(value: string, from: number, to: number) {
    let panel: Panel | undefined
    const w = track(
      mount(Composer, {
        props: { convId: 1, members: [], nameOf: () => undefined, avatarOf: () => undefined, canMentionAll: false, quote: null, sendKey: 'enter', writing: {} },
        slots: { writing: (p: Panel) => ((panel = p), h('i', { class: 'panel' })) },
        attachTo: document.body,
      }),
    )
    const ta = w.get('textarea')
    const el = ta.element as HTMLTextAreaElement
    const select = async (a: number, b: number) => {
      el.setSelectionRange(a, b)
      await ta.trigger('select')
    }
    const start = async () => {
      await ta.setValue(value)
      await select(from, to)
      await ta.trigger('keydown', { key: 'j', ctrlKey: true })
    }
    return { w, ta, el, select, start, panel: () => panel! }
  }

  it('Ctrl + J 打开，拿到选中的文字；替换只换那一段，不发送，放进去后关掉', async () => {
    const c = open('各位，周六发布。谢谢', 3, 8)
    await c.start()
    expect(c.panel()).toMatchObject({ keyboard: true, selected: { start: 3, text: '周六发布。' }, draft: '各位，周六发布。谢谢' })
    expect(c.panel().apply('replace', '本周六发布。', c.panel().selected)).toBeUndefined()
    await flushPromises()
    expect([c.el.value, c.el.selectionStart, c.w.find('.panel').exists(), c.w.emitted('send')]).toEqual(['各位，本周六发布。谢谢', 9, false, undefined])
  })

  it('插入放在那段后面；没有选中的插在最后；超过字数不放，原文不动', async () => {
    const c = open('第一句。第二句', 0, 4)
    await c.start()
    expect(c.panel().apply('insert', '好'.repeat(5000), c.panel().selected)).toContain('超过 5000 字')
    expect(c.el.value).toBe('第一句。第二句')
    c.panel().apply('insert', '改好的', c.panel().selected)
    await flushPromises()
    expect(c.el.value).toBe('第一句。 改好的第二句')
    await c.ta.trigger('keydown', { key: 'j', ctrlKey: true })
    c.panel().apply('insert', '收到')
    await flushPromises()
    expect(c.el.value).toBe('第一句。 改好的第二句 收到')
  })

  it('选区空了仍留着原来的；那段文字改掉了就不能替换；Esc、发送后关掉', async () => {
    const c = open('第一句。第二句', 0, 4)
    await c.start()
    const target = c.panel().selected
    await c.select(7, 7)
    expect(c.panel().selected).toEqual(target)
    await c.ta.setValue('全改了')
    expect([c.panel().selected, c.panel().apply('replace', '新的', target)]).toEqual([undefined, '原来的文字已经改过，不能替换；可以点“插入”'])
    await c.ta.trigger('keydown', { key: 'Escape' })
    expect(c.w.find('.panel').exists()).toBe(false)
    await c.w.get('.aiw').trigger('click')
    expect(c.w.find('.panel').exists()).toBe(true)
    await c.ta.trigger('keydown', { key: 'Enter' })
    expect([c.w.find('.panel').exists(), c.w.emitted('send')?.length]).toEqual([false, 1])
  })

  it('整份草稿后来接着写了：不能替换，插入放在最后；没改过的整份换掉', async () => {
    const c = open('好的', 0, 0)
    await c.start()
    const all = { start: 0, text: '好的', all: true }
    await c.ta.setValue('好的，我下午去看看')
    expect(c.panel().apply('replace', '收到。', all)).toBe('原来的文字已经改过，不能替换；可以点“插入”')
    c.panel().apply('insert', '收到。', all)
    await flushPromises()
    expect(c.el.value).toBe('好的，我下午去看看 收到。')
    await c.start()
    c.panel().apply('replace', '收到。', all)
    await flushPromises()
    expect(c.el.value).toBe('收到。')
  })

  it('同样的文字不止一处：位置没变时换选中的那处，前面改过就不猜', async () => {
    const c = open('甲：请确认\n乙：请确认', 8, 11)
    await c.start()
    const target = c.panel().selected
    expect(target).toMatchObject({ start: 8, text: '请确认' })
    await c.ta.setValue('大家好\n甲：请确认\n乙：请确认')
    expect(c.panel().apply('replace', '请回复', target)).toContain('不能替换')
    expect(c.el.value).toBe('大家好\n甲：请确认\n乙：请确认')
    c.panel().apply('insert', '请回复', target)
    await flushPromises()
    expect(c.el.value).toBe('大家好\n甲：请确认\n乙：请确认 请回复')
    await c.start()
    c.panel().apply('replace', '请回复', target)
    await flushPromises()
    expect(c.el.value).toBe('甲：请确认\n乙：请回复')
  })

  it('选中时不止一处，那处自己改掉、删掉，或前面换了等长的一行：别处剩下的同样文字不能当成它', async () => {
    const cases: Array<[string, number, string]> = [
      ['王工：请确认\n李工：请确认', 11, '王工：请确认\n李工：请尽快回复'],
      ['王工：请确认\n李工：请确认', 11, '王工：请确认'],
      ['周一：请确认\n周二：请确认\n周三：请确认', 11, '周二：请确认\n周三：请确认'],
      ['周一：请确认\n周二：请确认', 4, '周日：请确认\n周一：请确认\n周二：请确认'],
    ]
    for (const [before, at, after] of cases) {
      const start = before.indexOf('请确认', at - 4)
      const c = open(before, start, start + 3)
      await c.start()
      const target = c.panel().selected
      await c.ta.setValue(after)
      expect(c.panel().apply('replace', '新的', target)).toContain('不能替换')
      c.panel().apply('insert', '新的', target)
      await flushPromises()
      expect(c.el.value).toBe(`${after} 新的`)
    }
  })

  it('选中时只有一处，后来前面加了同样的一行：分不清，不替换；只剩一处的照样找得到', async () => {
    const c = open('王工：请确认巡检时间', 3, 10)
    await c.start()
    const target = c.panel().selected
    await c.ta.setValue('李工：请确认巡检时间\n王工：请确认巡检时间')
    expect(c.panel().apply('replace', '新的', target)).toContain('不能替换')
    await c.ta.setValue('大家好\n王工：请确认巡检时间')
    c.panel().apply('replace', '新的', target)
    await flushPromises()
    expect(c.el.value).toBe('大家好\n王工：新的')
  })

  it('选中整行带着行尾换行、行首空格：只换文字，后面仍另起一行', async () => {
    const c = open('  一、发布\n二、值守', 0, 7)
    await c.start()
    expect(c.panel().selected).toMatchObject({ start: 2, text: '一、发布' })
    c.panel().apply('replace', '一、周六发布', c.panel().selected)
    await flushPromises()
    expect(c.el.value).toBe('  一、周六发布\n二、值守')
  })

  it('面板没开时提示怎么用，开着时不提示', async () => {
    const c = open('第一句', 0, 3)
    expect(c.w.get('.hint').text()).toBe('选中文字后点“AI 写作”，或按 Ctrl J')
    await c.start()
    expect(c.w.find('.hint').exists()).toBe(false)
  })

  it('用不了时写明原因，没有按钮，快捷键也打不开', async () => {
    const w = mountComposer({ writing: { problem: '恢复连接后可用' } })
    expect([w.find('.aiw').exists(), w.get('.hint').text()]).toEqual([false, 'AI 写作 · 恢复连接后可用'])
    await w.get('textarea').trigger('keydown', { key: 'j', ctrlKey: true })
    expect(w.find('.hint kbd').exists()).toBe(false)
  })
})

describe('输入区', () => {
  it('Enter 发送：发出 send 并清空；空白不发送；Shift+Enter 换行不发送', async () => {
    const wrapper = mountComposer()
    const ta = wrapper.get('textarea')
    expect(ta.attributes('placeholder')).toBe('输入消息，Enter 发送，Shift + Enter 换行，@ 提及成员')
    expect(mountComposer({ members: [] }).get('textarea').attributes('placeholder')).toBe('输入消息，Enter 发送，Shift + Enter 换行') // 单聊没有可提及的人
    await ta.setValue('   ')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper)).toHaveLength(0)

    await ta.setValue('第一行')
    const shift = new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true, cancelable: true })
    ta.element.dispatchEvent(shift)
    expect(shift.defaultPrevented).toBe(false)
    expect(sent(wrapper)).toHaveLength(0)

    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper)).toEqual([['第一行', { mentions: [], mentionAll: false, mentionAi: false }]])
    await flushPromises()
    expect(textarea(wrapper).value).toBe('')
  })

  it('Ctrl+Enter 发送时 Enter 只换行，Ctrl+Enter 或 ⌘+Enter 才发送', async () => {
    const wrapper = mountComposer({ sendKey: 'ctrl-enter' })
    const ta = wrapper.get('textarea')
    expect(ta.attributes('placeholder')).toContain('Ctrl + Enter 发送，Enter 换行')
    await ta.setValue('hello')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper)).toHaveLength(0)
    await ta.trigger('keydown', { key: 'Enter', ctrlKey: true })
    expect(sent(wrapper)).toEqual([['hello', { mentions: [], mentionAll: false, mentionAi: false }]])

    await ta.setValue('mac')
    await ta.trigger('keydown', { key: 'Enter', metaKey: true })
    expect(sent(wrapper)).toHaveLength(2)
  })

  it('输入法组字过程中的回车是确认候选词，不发送', async () => {
    const wrapper = mountComposer()
    const ta = wrapper.get('textarea')
    await ta.setValue('nihao')
    const event = composingEnter(textarea(wrapper))
    expect(event.defaultPrevented).toBe(false)
    expect(sent(wrapper)).toHaveLength(0)
    expect(textarea(wrapper).value).toBe('nihao')
  })

  it('输入 @ 弹出成员选择，选中后插入“@姓名 ”并记下被 @ 的人', async () => {
    const wrapper = mountComposer()
    const ta = wrapper.get('textarea')
    await ta.setValue('@')
    const first = wrapper.findAll('.at-panel [role="option"]')[0]!
    expect(options(wrapper)).toEqual(['李 李娜', '刘 刘洋', '王 王强'])
    expect(first.attributes('aria-selected')).toBe('true')

    await ta.trigger('keydown', { key: 'ArrowDown' })
    await ta.trigger('keydown', { key: 'Enter' })
    expect(textarea(wrapper).value).toBe('@刘洋 ')

    await ta.setValue('@刘洋 看一下这个')
    expect(wrapper.find('.at-panel').exists()).toBe(false)
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper)).toEqual([['@刘洋 看一下这个', { mentions: [31], mentionAll: false, mentionAi: false }]])

    // 名字过滤：只输入名字的一部分
    await ta.setValue('@李')
    expect(options(wrapper)).toEqual(['李 李娜'])
  })

  it('被 @ 的文字删掉后，发送时不再带这个人', async () => {
    const wrapper = mountComposer()
    const ta = wrapper.get('textarea')
    await ta.setValue('@李')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(textarea(wrapper).value).toBe('@李娜 ')
    await ta.setValue('李娜 你看')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper)).toEqual([['李娜 你看', { mentions: [], mentionAll: false, mentionAi: false }]])
  })

  it('@AI 助手：排在成员后面；删掉文字就不带了；用不了时只写原因', async () => {
    const wrapper = mountComposer({ ai: {} })
    const ta = wrapper.get('textarea')
    await ta.setValue('@')
    expect(options(wrapper)).toEqual(['李 李娜', '刘 刘洋', '王 王强', 'AI 助手 向 AI 提问'])
    await ta.setValue('@ai')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(textarea(wrapper).value).toBe('@AI 助手 ')
    await ta.setValue('@AI 助手 哪天发布')
    await ta.trigger('keydown', { key: 'Enter' })
    await ta.setValue('AI 助手 哪天发布')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(wrapper).map(([, o]) => o.mentionAi)).toEqual([true, false])
    await wrapper.setProps({ ai: { problem: '恢复连接后可用' } })
    await ta.setValue('@')
    expect([options(wrapper).length, wrapper.get('.at-off').text()]).toEqual([3, 'AI 助手恢复连接后可用'])
  })

  it('@AI 助手：重新编辑的照样算提问；换到没有 AI 助手的会话就不带；可能用公网模型时提示', async () => {
    const wrapper = mountComposer({ ai: { mayUsePublic: true } })
    const edit = async () => {
      reedit(wrapper, { text: '@AI 助手 发布窗口是哪天' })
      await flushPromises()
    }
    await edit()
    expect(wrapper.get('.ai-pub').text()).toBe('@AI 助手的内容会脱敏后发给第三方模型')
    await wrapper.get('.btn-p').trigger('click')
    await edit()
    await wrapper.setProps({ ai: undefined })
    expect(wrapper.find('.ai-pub').exists()).toBe(false)
    await wrapper.get('.btn-p').trigger('click')
    expect(wrapper.emitted('send')!.map((e) => (e[1] as { mentionAi: boolean }).mentionAi)).toEqual([true, false])
  })

  it('重新编辑：@ 的人和所有人照样提醒；文字删掉的、不在群里的不带；不能 @所有人 的不带', async () => {
    const first = { text: '@所有人 @李娜 @刘洋 @张伟 九点开会', mentions: [21, 31, 17], mention_all: true }
    for (const [canMentionAll, text, want] of [
      [true, first.text, { mentions: [21, 31], mentionAll: true }],
      [true, '@李娜 十点开会', { mentions: [21], mentionAll: false }],
      [false, first.text, { mentions: [21, 31], mentionAll: false }],
    ] as const) {
      const wrapper = mountComposer({ canMentionAll })
      expect(reedit(wrapper, first)).toBeUndefined()
      await wrapper.get('textarea').setValue(text)
      await wrapper.get('.btn-p').trigger('click')
      expect(sent(wrapper)).toEqual([[text, { ...want, mentionAi: false }]])
    }
  })

  it('重新编辑时正在写的留着，接在后面，两段里的 @ 都算；放不下时不动', async () => {
    const wrapper = mountComposer()
    reedit(wrapper, { text: '@李娜 看一下', mentions: [21] })
    expect(reedit(wrapper, { text: '@刘洋 也看一下', mentions: [31] })).toBeUndefined()
    await flushPromises()
    expect(textarea(wrapper).value).toBe('@李娜 看一下\n@刘洋 也看一下')
    expect(reedit(wrapper, { text: '字'.repeat(4990) })).toContain('超过 5000 字')
    await wrapper.get('.btn-p').trigger('click')
    expect(sent(wrapper)).toEqual([['@李娜 看一下\n@刘洋 也看一下', { mentions: [21, 31], mentionAll: false, mentionAi: false }]])
  })

  it('连点两次重新编辑只放一份，前面写着别的也一样；只是末尾的字相同的照常接上', async () => {
    const wrapper = mountComposer()
    const edit = async (text: string) => {
      reedit(wrapper, { text, mentions: [21] })
      await flushPromises()
      return textarea(wrapper).value
    }
    expect([await edit('@李娜 九点开会'), await edit('@李娜 九点开会')]).toEqual(['@李娜 九点开会', '@李娜 九点开会'])
    await wrapper.get('textarea').setValue('另一段')
    expect([await edit('@李娜 九点开会'), await edit('@李娜 九点开会')]).toEqual(['另一段\n@李娜 九点开会', '另一段\n@李娜 九点开会'])
    await wrapper.get('.btn-p').trigger('click')
    expect(sent(wrapper)[0]![1].mentions).toEqual([21])
    await wrapper.get('textarea').setValue('你好')
    expect(await edit('好')).toBe('你好\n好')
  })

  it('写着的时候 @ 的人退群、本人不再是群管理员：发出时不带；名单还没取到时照旧带', async () => {
    const wrapper = mountComposer({ canMentionAll: true })
    const text = '@所有人 @李娜 @刘洋 看一下'
    const out = async (props: Partial<ComposerProps>) => {
      reedit(wrapper, { text, mentions: [21, 31], mention_all: true })
      await wrapper.setProps(props)
      await wrapper.get('.btn-p').trigger('click')
      return sent(wrapper).at(-1)
    }
    expect(await out({ members: [] })).toEqual([text, { mentions: [21, 31], mentionAll: true, mentionAi: false }])
    expect(await out({ members: [member(31, '刘洋')], canMentionAll: false })).toEqual([text, { mentions: [31], mentionAll: false, mentionAi: false }])
  })

  it('“所有人”只有群主和群管理员能选', async () => {
    const admin = mountComposer({ canMentionAll: true })
    const ta = admin.get('textarea')
    await ta.setValue('@')
    expect(options(admin)).toEqual(['所有人 群主和群管理员可用', '李 李娜', '刘 刘洋', '王 王强'])
    await ta.trigger('keydown', { key: 'Enter' })
    expect(textarea(admin).value).toBe('@所有人 ')
    await ta.setValue('@所有人 开会')
    await ta.trigger('keydown', { key: 'Enter' })
    expect(sent(admin)).toEqual([['@所有人 开会', { mentions: [], mentionAll: true, mentionAi: false }]])
    admin.unmount()

    const memberView = mountComposer()
    await memberView.get('textarea').setValue('@所')
    expect(memberView.find('.at-panel').exists()).toBe(false)
  })

  it('单聊没有可 @ 的成员：输入 @ 不弹选择', async () => {
    const wrapper = mountComposer({ members: [] })
    await wrapper.get('textarea').setValue('@')
    expect(wrapper.find('.at-panel').exists()).toBe(false)
  })

  it('引用回复显示引用条，取消后抛出 cancelQuote', async () => {
    const quote = { kind: 'message', key: 'm1', senderName: '李娜', text: '明天上午十点评审' } as MessageVM
    const wrapper = mountComposer({ quote })
    expect(wrapper.get('.qbar').text()).toContain('回复 李娜：明天上午十点评审')
    await wrapper.get('[aria-label="取消引用"]').trigger('click')
    expect(wrapper.emitted('cancelQuote')).toHaveLength(1)
  })

  it('点“发送文件”选文件：发出 files，选完清空以便再选同一个文件', async () => {
    const wrapper = mountComposer()
    const input = wrapper.get('input[type="file"]')
    const file = new File(['x'], '巡检记录.xlsx')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
    expect(wrapper.emitted('files')).toEqual([[[file]]])
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('桌面端点“发送文件”：发出 pickNative，由聊天区打开系统对话框，不弹网页的选文件框', async () => {
    const wrapper = mountComposer()
    await wrapper.setProps({ nativePick: true })
    const click = vi.spyOn(wrapper.get('input[type="file"]').element as HTMLInputElement, 'click')
    await wrapper.get('button[aria-label="发送文件"]').trigger('click')
    expect(wrapper.emitted('pickNative')).toHaveLength(1)
    expect(click).not.toHaveBeenCalled()
  })

  it('点“截图”：发出 capture，由聊天区开始截图', async () => {
    const wrapper = mountComposer()
    await wrapper.get('button[aria-label="截图"]').trigger('click')
    expect(wrapper.emitted('capture')).toHaveLength(1)
    expect(wrapper.emitted('pending')).toBeUndefined()
  })

  it('点“聊天记录”：发出 history，由聊天区打开会话内搜索', async () => {
    const wrapper = mountComposer()
    await wrapper.get('button[aria-label="聊天记录"]').trigger('click')
    expect(wrapper.emitted('history')).toHaveLength(1)
    expect(wrapper.emitted('pending')).toBeUndefined()
  })

  it('粘贴：只有文件时交给聊天区确认；剪贴板里有文字时照常粘贴文字', async () => {
    const wrapper = mountComposer()
    const ta = textarea(wrapper)
    const shot = new File(['png'], 'image.png', { type: 'image/png' })
    const paste = (text: string) => {
      const event = new Event('paste', { bubbles: true, cancelable: true })
      Object.defineProperty(event, 'clipboardData', { value: { files: [shot], getData: (type: string) => (type === 'text/plain' ? text : '') } })
      ta.dispatchEvent(event)
      return event
    }
    expect(paste('').defaultPrevented).toBe(true)
    expect(wrapper.emitted('pasteFiles')).toEqual([[[shot]]])
    expect(paste('表格里复制的文字').defaultPrevented).toBe(false)
    expect(wrapper.emitted('pasteFiles')).toHaveLength(1)
  })

  it('传输列表展开时“发送文件”按下，旁边提示可以拖放和单个文件上限', async () => {
    const wrapper = mountComposer()
    expect(wrapper.find('.dh').exists()).toBe(false)
    await wrapper.setProps({ filesOn: true, maxFileText: '2 GB' })
    expect(wrapper.get('button[aria-label="发送文件"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('.dh').text()).toBe('可直接把文件拖到这里 · 单个文件最大 2 GB')
  })
})
