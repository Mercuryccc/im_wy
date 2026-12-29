import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import NoticeEditor from '../NoticeEditor.vue'
import type { Drafted, Picked } from '../body'
import { track } from '../../test/support'

/** jsdom 没有 execCommand：只按这里用得到的样子改 DOM，照浏览器改完发一次 input。 */
const ran: string[] = []
function exec(cmd: string, _: boolean, value = ''): boolean {
  ran.push(cmd)
  if (cmd !== 'insertHTML' && cmd !== 'insertText') return true
  const range = document.getSelection()!.getRangeAt(0)
  range.deleteContents()
  const holder = document.createElement('template')
  if (cmd === 'insertHTML') holder.innerHTML = value
  else holder.content.append(value)
  const at = range.startContainer
  if (cmd === 'insertHTML' && at.nodeName === 'P' && !at.textContent) (at as Element).replaceWith(holder.content)
  else range.insertNode(holder.content)
  document.querySelector('.ed')!.dispatchEvent(new Event('input', { bubbles: true }))
  return true
}

beforeEach(() => {
  ran.length = 0
  Object.assign(document, { execCommand: exec, queryCommandState: () => false })
})
afterEach(() => vi.restoreAllMocks())

function open(html = '') {
  const w = track(mount(NoticeEditor, { props: { modelValue: html, placeholder: '' }, attachTo: document.body }))
  const ed = w.get('.ed').element as HTMLElement
  const input = () => ed.dispatchEvent(new Event('input', { bubbles: true }))
  const pick = (from: Node, start: number, to: Node, end: number) => {
    const range = document.createRange()
    range.setStart(from, start)
    range.setEnd(to, end)
    const sel = document.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)
    document.dispatchEvent(new Event('selectionchange'))
    return w.emitted<[Picked | undefined]>('pick')!.at(-1)![0]!
  }
  return {
    ed,
    input,
    pick,
    vm: w.vm as unknown as { insertDraft: (text: string, apart?: boolean) => void; replacePicked: (target: Picked, text: string) => string | undefined },
    body: () => w.emitted<[string]>('update:modelValue')!.at(-1)![0],
    drafted: () => w.emitted<[Drafted | undefined]>('drafted')!.at(-1)![0],
    marked: () => ed.querySelectorAll('.aiins').length,
  }
}

it('没有内容时的提示：一有字就收起，删空了再出来', async () => {
  const w = track(mount(NoticeEditor, { props: { 'modelValue': '', 'onUpdate:modelValue': (v: string) => void w.setProps({ modelValue: v }), 'placeholder': '写正文' }, attachTo: document.body }))
  const ed = w.get('.ed').element
  const seen: boolean[] = []
  for (const html of ['<p>一</p>', '<p><br></p>']) {
    ed.innerHTML = html
    ed.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    seen.push(w.text().includes('写正文'))
  }
  expect(seen).toEqual([false, true])
})

describe('放进 AI 起草的内容', () => {
  it('光标在底色外面的空段落里，接着写的字是自己的，换稿时留着；没写的空段落不算进正文', async () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    expect([e.body(), e.drafted()]).toEqual(['<p>一、甲</p>', { source: '一、甲', edited: false }])
    const line = document.getSelection()!.anchorNode as HTMLElement
    expect([line.nodeName, line.closest('.aiins'), line.previousElementSibling!.className]).toEqual(['P', null, 'aiins'])
    line.textContent = '综合办公室'
    e.input()
    expect(e.drafted()).toEqual({ source: '一、甲', edited: false })
    e.vm.insertDraft('一、乙')
    expect(e.body()).toBe('<p>一、乙</p><p>综合办公室</p>')
  })

  it('底色里的自己改过：能认出来；另外插入时前一稿连同改过的都留着，两稿都有底色；撤销后又能换掉前一稿', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    e.ed.querySelector('.aiins')!.prepend(Object.assign(document.createElement('p'), { textContent: '各部门：' }))
    e.input()
    expect(e.drafted()).toEqual({ source: '一、甲', edited: true })
    e.vm.insertDraft('一、乙', true)
    expect([e.body(), e.marked(), e.drafted()]).toEqual(['<p>各部门：</p><p>一、甲</p><p>一、乙</p>', 2, { source: '一、乙', edited: false }])
    e.ed.querySelectorAll('.aiins')[1]!.remove()
    e.input()
    expect([e.marked(), e.drafted()]).toEqual([1, { source: '一、甲', edited: true }])
    e.vm.insertDraft('一、丙')
    expect([e.body(), e.drafted()?.source]).toEqual(['<p>一、丙</p>', '一、丙'])
  })

  it('删光了：底色和提示都去掉，自己接着写也不算；还能再放进来', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    const box = e.ed.querySelector('.aiins')!
    box.innerHTML = '<p><br></p>'
    e.input()
    expect([e.drafted(), e.marked()]).toEqual([undefined, 0])
    e.vm.insertDraft('一、甲')
    expect([e.body(), e.marked()]).toEqual(['<p>一、甲</p>', 1])
    e.ed.querySelector('.aiins')!.innerHTML = ''
    e.input()
    e.ed.querySelector('[data-ai]')!.innerHTML = '<p>自己写的</p>'
    e.input()
    expect([e.drafted(), e.marked()]).toEqual([undefined, 0])
  })
})

describe('换稿、改写和撤销', () => {
  it('前一稿开头是列表：退出列表那一步仍算前一稿，换完才算新的', () => {
    const e = open()
    e.vm.insertDraft('交值班表')
    e.ed.querySelector('.aiins')!.innerHTML = '<ol><li>交值班表</li></ol>'
    e.input()
    const seen: Array<string | undefined> = []
    Object.assign(document, {
      execCommand: (cmd: string, _: boolean, value?: string) => {
        if (cmd !== 'outdent') return exec(cmd, _, value)
        e.ed.querySelector('.aiins')!.innerHTML = '<p>交值班表</p>'
        e.input()
        seen.push(e.drafted()?.source)
        return true
      },
    })
    e.vm.insertDraft('第二稿')
    expect([seen, e.drafted()?.source]).toEqual([['交值班表'], '第二稿'])
    e.ed.querySelector('.aiins')!.innerHTML = '<p>交值班表</p>' // 撤销一次
    e.input()
    expect(e.drafted()?.source).toBe('交值班表')
  })

  it('选中底色里的全部文字打字、粘贴：不算起草内容；只改一部分的仍算，撤销回来又算', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    const box = e.ed.querySelector('.aiins')!
    const all = () => e.pick(box, 0, box, box.childNodes.length)
    const type = (text: string) => {
      e.ed.dispatchEvent(new InputEvent('beforeinput', { inputType: 'insertText', data: text, bubbles: true }))
      box.innerHTML = `<p>${text}</p>`
      e.input()
    }
    const words = box.firstChild!.firstChild!
    e.pick(words, 2, words, 3)
    type('一、乙')
    expect(e.drafted()).toEqual({ source: '一、甲', edited: true })
    all()
    type('我自己写的')
    expect([e.drafted(), e.marked()]).toEqual([undefined, 0])
    box.innerHTML = '<p>一、乙</p>'
    e.input()
    expect([e.drafted(), e.marked()]).toEqual([{ source: '一、甲', edited: true }, 1])
    all()
    const paste = Object.assign(new Event('paste', { bubbles: true, cancelable: true }), { clipboardData: { getData: (type: string) => (type === 'text/plain' ? '自己写的通知' : ''), files: [] } })
    e.ed.dispatchEvent(paste)
    expect([e.body(), e.drafted(), e.marked()]).toEqual(['<p>自己写的通知</p>', undefined, 0])
  })

  it('选中全部再粘贴图片、文件：什么也没放进去，仍是起草内容', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    const box = e.ed.querySelector('.aiins')!
    e.pick(box, 0, box, box.childNodes.length)
    e.ed.dispatchEvent(Object.assign(new Event('paste', { bubbles: true, cancelable: true }), { clipboardData: { getData: () => '', files: [{}] } }))
    box.innerHTML = '<p>一、甲。</p>'
    e.input()
    expect([e.drafted(), e.marked()]).toEqual([{ source: '一、甲', edited: true }, 1])
  })

  it('换成自己写的以后又插入一稿，撤销两次回到第一稿：底色回来', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    const box = e.ed.querySelector('.aiins')!
    const set = (html: string) => {
      box.innerHTML = html
      e.input()
    }
    set('')
    set('<p>我自己写的</p>')
    e.vm.insertDraft('一、乙')
    expect([e.body(), e.marked()]).toEqual(['<p>我自己写的</p><p>一、乙</p>', 1])
    e.ed.querySelector('.aiins')!.remove()
    set('<p>一、甲</p>')
    expect([e.drafted(), e.marked()]).toEqual([{ source: '一、甲', edited: false }, 1])
  })

  describe('退格', () => {
    const start = (source: string) => {
      const e = open()
      e.vm.insertDraft(source)
      const box = e.ed.querySelector('.aiins')!
      const caret = (offset: number) => {
        document.getSelection()!.collapse(box.firstElementChild!.firstChild ?? box.firstElementChild, offset)
        document.dispatchEvent(new Event('selectionchange'))
      }
      /** 浏览器改完一次以后的样子；光标留在改的地方。 */
      const to = (inputType: string, text: string) => {
        const fire = (type: string) => e.ed.dispatchEvent(Object.assign(new Event(type, { bubbles: true }), { inputType }))
        // 撤销、重做不一定有 beforeinput
        if (!inputType.startsWith('history')) fire('beforeinput')
        box.innerHTML = `<p>${text || '<br>'}</p>`
        document.getSelection()!.collapse(box.firstElementChild!.firstChild, text.length)
        fire('input')
        document.dispatchEvent(new Event('selectionchange'))
      }
      caret(source.length)
      return { ...e, caret, back: (...texts: string[]) => texts.forEach((t) => to('deleteContentBackward', t)), to, state: () => [e.drafted()?.source, e.marked()] }
    }
    const yes = ['一二三四', 1]
    const no = [undefined, 0]

    it('删两个字、换光标再逐字删光：撤销一次、两次、重做，都仍是起草内容', () => {
      const e = start('一二三四')
      e.back('一二三', '一二')
      e.caret(0)
      e.caret(2)
      e.back('一', '')
      expect(e.state()).toEqual(no)
      e.to('historyUndo', '一二')
      expect(e.state()).toEqual(yes)
      e.to('historyUndo', '一二三四')
      expect(e.state()).toEqual(yes)
      e.to('historyRedo', '一二')
      expect(e.state()).toEqual(yes)
      e.to('historyRedo', '')
      expect(e.state()).toEqual(no)
    })

    it('加过字、撤销一次，再逐字删光、撤销：仍是起草内容', () => {
      const e = start('一二三四')
      e.to('insertText', '一二三四五')
      e.caret(0)
      e.caret(5)
      e.to('insertText', '一二三四五六')
      e.to('historyUndo', '一二三四五')
      e.back('一二三四', '一二三', '一二', '一', '')
      e.to('historyUndo', '一二三四五')
      expect(e.state()).toEqual(yes)
    })

    it('分两处删字、撤销、重做以后接着逐字删光：撤销仍是起草内容', () => {
      const e = start('一二三四')
      e.back('一二三')
      e.caret(0)
      e.caret(3)
      e.back('一二')
      e.to('historyUndo', '一二三')
      e.to('historyRedo', '一二')
      e.back('一', '')
      e.to('historyUndo', '一二')
      expect(e.state()).toEqual(yes)
    })

    it('Ctrl+退格每次都是一步：逐词删光后撤销一次，仍是起草内容', () => {
      const e = start('一二三四')
      for (const t of ['一二', '']) e.to('deleteWordBackward', t)
      e.to('historyUndo', '一二')
      expect(e.state()).toEqual(yes)
    })

    it('逐字删光后自己写，第一个字正好相同：不算起草内容，再插一稿时留着', () => {
      const e = start('一二三四')
      e.back('一二三', '一二', '一', '')
      for (const t of ['一', '一、我自己写的']) e.to('insertText', t)
      expect(e.state()).toEqual(no)
      e.vm.insertDraft('一、乙')
      expect(e.body()).toBe('<p>一、我自己写的</p><p>一、乙</p>')
    })
  })

  it('有两稿时换稿换后面那一稿', () => {
    const e = open()
    e.vm.insertDraft('一、甲')
    e.vm.insertDraft('一、乙', true)
    e.vm.insertDraft('一、丙')
    expect([e.body(), e.marked()]).toEqual(['<p>一、甲</p><p>一、丙</p>', 2])
  })
})

describe('换掉选中的文字', () => {
  it('选中的带加粗、链接：不沿用格式，一条命令换掉，撤销一次就回到原样；没有格式的直接换', async () => {
    const e = open('<p><b>一、安排</b>：报名单</p><p>第二段</p>')
    await flushPromises()
    const [first, second] = Array.from(e.ed.children) as [Element, Element]
    const bold = e.pick(first.firstChild!.firstChild!, 0, second, 0) // 三击：终点在下一段开头
    expect([bold.text, bold.styled]).toEqual(['一、安排：报名单', true])
    ran.length = 0
    e.vm.replacePicked(bold, '新的')
    expect(ran).toEqual(['insertHTML'])
    expect(e.ed.lastElementChild!.textContent).toBe('第二段')
    const plain = e.pick(second.firstChild!, 0, second.firstChild!, 3)
    ran.length = 0
    e.vm.replacePicked(plain, '新的')
    expect([plain.styled, ran]).toEqual([false, ['insertText']])
  })

  it('列表里的：一行的也是一条命令；多行的只去掉真有的格式，再打字', async () => {
    const e = open('<ol><li><b>交表</b></li><li>见<a href="http://a.b">附件</a></li></ol>')
    await flushPromises()
    const [a, b] = Array.from<Element>(e.ed.querySelectorAll('li')) as [Element, Element]
    const link = b.lastChild!.firstChild!
    const picked = [e.pick(link, 0, link, 2), e.pick(a.firstChild!.firstChild!, 0, a.firstChild!.firstChild!, 2)]
    ran.length = 0
    e.vm.replacePicked(picked[0]!, '制度')
    expect(ran).toEqual(['unlink', 'insertText'])
    ran.length = 0
    e.vm.replacePicked(picked[1]!, '交值班表')
    expect(ran).toEqual(['insertHTML'])
    const other = open('<ol><li><b>交表</b></li></ol>')
    await flushPromises()
    const bold = other.ed.querySelector('b')!.firstChild!
    const target = other.pick(bold, 0, bold, 2)
    ran.length = 0
    other.vm.replacePicked(target, '交表\n值班')
    expect(ran).toEqual(['removeFormat', 'insertText'])
    // 结果里的尖括号按文字放进去
    for (const html of ['<ol><li><b>交表</b></li></ol>', '<p><b>交表</b></p>']) {
      const w = open(html)
      await flushPromises()
      const word = w.ed.querySelector('b')!.firstChild!
      w.vm.replacePicked(w.pick(word, 0, word, 2), '<i>A&B</i>')
      expect([w.ed.textContent, w.ed.querySelector('i')]).toEqual(['<i>A&B</i>', null])
    }
  })

  it('分几条命令换掉的：撤销一次就回到原样，重做一次就换好；更早的一步一步退，不多退', async () => {
    const [plain, linked, from] = ['见附件', '见<a href="http://a.b/">附件</a>', '见<a href="http://a.b/"><b>附件</b></a>'].map((x) => `<ol><li>${x}</li></ol>`) as [string, string, string]
    const e = open(from)
    await flushPromises()
    const past = ['<ol><li></li></ol>', plain, linked]
    const later: string[] = []
    const input = (inputType: string) => e.ed.dispatchEvent(new InputEvent('input', { bubbles: true, inputType }))
    const travel = (back: string[], ahead: string[], type: string) => {
      const html = back.pop()
      if (html === undefined) return false
      ahead.push(e.ed.innerHTML)
      e.ed.innerHTML = html
      input(type)
      return true
    }
    document.execCommand = (cmd, _, value = '') => {
      if (cmd === 'undo') return travel(past, later, 'historyUndo')
      if (cmd === 'redo') return travel(later, past, 'historyRedo')
      past.push(e.ed.innerHTML)
      if (cmd === 'insertText') e.ed.querySelector('li')!.textContent = `见${value}`
      else for (const el of Array.from(e.ed.querySelectorAll(cmd === 'unlink' ? 'a' : 'b'))) el.replaceWith(...Array.from(el.childNodes))
      input(cmd)
      return true
    }
    const press = async (cmd: string) => {
      document.execCommand(cmd)
      // 每退一步排一个定时器，先排的先到：数到没有新的一步为止，机器忙时也不会等早了
      for (let seen = -1; seen !== past.length; ) {
        seen = past.length
        await new Promise((done) => setTimeout(done))
      }
      return e.ed.innerHTML
    }
    const word = e.ed.querySelector('b')!.firstChild!
    e.vm.replacePicked(e.pick(word, 0, word, 2), '制度')
    const done = '<ol><li>见制度</li></ol>'
    expect([past.length, e.ed.innerHTML]).toEqual([6, done])
    expect([await press('undo'), e.body()]).toEqual([from, from])
    expect(await press('redo')).toBe(done)
    // 去掉链接和加粗那一步的正文，和加上它们以前的一样：真的退到那里就停下，打的字还在
    expect([await press('undo'), await press('undo'), await press('undo')]).toEqual([from, linked, plain])
    expect([await press('redo'), await press('redo'), await press('redo')]).toEqual([linked, from, done])
    const edit = (html: string) => {
      past.push(e.ed.innerHTML)
      later.length = 0
      e.ed.innerHTML = html
      input('insertText')
    }
    // 自己改成了和中间一步一样的，接着改，再撤销：停在那里
    edit(plain)
    edit('<ol><li>见附件一</li></ol>')
    expect([await press('undo'), await press('undo')]).toEqual([plain, done])
    // 另外放进来又撤掉的一稿留下的空段落不算
    for (const list of [past, later]) list.forEach((html, i) => (list[i] = `${html}<p><br></p>`))
    e.ed.innerHTML += '<p><br></p>'
    input('historyUndo')
    expect(await press('undo')).toBe(`${from}<p><br></p>`)
    // 撤销以后另外改过，润色的那几步就没有了：碰上一样的正文也一步一步来
    const bold = '<ol><li>见<b>附件</b></li></ol>'
    edit(bold)
    edit(plain)
    edit(done)
    expect([await press('undo'), await press('undo'), await press('undo')]).toEqual([plain, bold, `${from}<p><br></p>`])
    expect([await press('redo'), await press('redo'), await press('redo')]).toEqual([bold, plain, done])
  })

  it('跨着列表、小标题、表格的说明格式不保留；在一个里面选的不用', async () => {
    const e = open('<p>如下</p><ol><li>交表</li><li>畅通</li></ol><h2>标题</h2><table><tbody><tr><td>甲</td><td>乙</td></tr></tbody></table><p>完</p>')
    await flushPromises()
    const [p, ol, h2, table, end] = Array.from(e.ed.children) as [Element, Element, Element, Element, Element]
    const text = (el: Element) => el.firstChild!
    const [a, b] = Array.from(ol.children) as [Element, Element]
    const [c, d] = Array.from<Element>(table.querySelectorAll('td')) as [Element, Element]
    const styled = (from: Element, to: Element) => e.pick(text(from), 0, text(to), 1).styled
    expect([styled(p, b), styled(b, h2), styled(h2, end), styled(c, d)]).toEqual([true, true, true, true])
    expect([styled(a, b), styled(a, a), styled(h2, h2), styled(c, c)]).toEqual([false, false, false, false])
  })
})
