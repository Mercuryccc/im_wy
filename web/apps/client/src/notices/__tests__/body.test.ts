import { describe, expect, it } from 'vitest'
import type { VNode } from 'vue'
import { draftToHtml, draftTracker, hasText, nodesToHtml, renderNodes, safeHref, textToHtml } from '../body'

// 不依赖浏览器环境：用最小的节点结构，结构和 DOM 一样
interface Fake {
  nodeType: number
  nodeName: string
  textContent?: string
  childNodes: Fake[]
  getAttribute: (name: string) => string | null
}
const text = (s: string): Fake => ({ nodeType: 3, nodeName: '#text', textContent: s, childNodes: [], getAttribute: () => null })
const el = (nodeName: string, attrs: Record<string, string> = {}, ...children: Array<Fake | string>): Fake => ({
  nodeType: 1,
  nodeName: nodeName.toUpperCase(),
  childNodes: children.map((c) => (typeof c === 'string' ? text(c) : c)),
  getAttribute: (name) => attrs[name] ?? null,
})

function show(node: unknown): unknown {
  if (typeof node === 'string') return node
  const v = node as VNode
  return [v.type, v.props ?? {}, ...((v.children as unknown[]) ?? []).map(show)]
}
const render = (...nodes: Fake[]) => renderNodes(nodes as unknown as Node[]).map(show)

describe('正文里是哪一稿起草内容', () => {
  const [one, two] = ['<p>一、甲</p>', '<p>一、乙</p>']

  it('自己改过的认得出来；换稿后撤销，认回前一稿，改过的也一样', () => {
    const t = draftTracker()
    expect(t.see('')).toBeUndefined()
    expect(t.put(one, '甲')).toEqual({ source: '甲', edited: false })
    const mine = '<p>各部门：</p>' + one
    expect(t.see(mine)).toEqual({ source: '甲', edited: true })
    expect(t.put(two, '乙')).toEqual({ source: '乙', edited: false })
    expect(t.see(mine)).toEqual({ source: '甲', edited: true }) // 撤销
    expect(t.see(one)).toEqual({ source: '甲', edited: false })
    expect(t.see(two)).toEqual({ source: '乙', edited: false }) // 重做
  })

  it('加粗、改成列表也算改过', () => {
    const t = draftTracker()
    t.put(one, '甲')
    expect(t.see('<p><b>一、甲</b></p>')?.edited).toBe(true)
  })

  it('删光了就不算，之后写的是自己的；撤销回来又算', () => {
    const t = draftTracker()
    t.put(one, '甲')
    t.see(one + '<p>补充</p>')
    expect(t.see('<p><br></p>')).toBeUndefined()
    expect(t.see('<p>自己写的</p>')).toBeUndefined()
    expect(t.see('<p><br></p>')).toBeUndefined()
    expect(t.see(one + '<p>补充</p>')).toEqual({ source: '甲', edited: true })
  })

  it('改过以后逐字删光，一步撤销回来仍算；自己另写的，撤销再重做不算', () => {
    const t = draftTracker()
    t.put(one, '甲')
    const mine = '<p>各部门：一、甲</p>'
    t.see(mine)
    for (const left of ['各部门：一、', '各部门', '各', '<br>']) t.see(`<p>${left}</p>`)
    t.see('<p>自己写的</p>')
    t.see('<p><br></p>')
    expect(t.see('<p>自己写的</p>')).toBeUndefined()
    t.see('<p><br></p>')
    expect(t.see(mine)).toEqual({ source: '甲', edited: true })
  })

  it('换成自己写的，撤销再重做：仍是自己写的', () => {
    const t = draftTracker()
    t.put(one, '甲')
    const own = '<p>我自己写的</p>'
    t.see('') // 全选后打字：先当成删光
    expect(t.see(own)).toBeUndefined()
    expect(t.see(one)).toEqual({ source: '甲', edited: false })
    expect(t.see(own)).toBeUndefined()
    expect(t.see(one)).toEqual({ source: '甲', edited: false })
  })

  it('逐字删光后自己写的第一个字和那一稿相同：不算；换了光标再删光，撤销回来的仍算', () => {
    const t = draftTracker()
    const p = (s: string) => `<p>${s || '<br>'}</p>`
    t.put(p('一、甲'), '一、甲')
    for (const s of ['一、', '一', '']) t.see(p(s))
    expect([t.see(p('一')), t.see(p('一、我自己写的'))]).toEqual([undefined, undefined])
    expect(t.see(p('一、甲'))).toEqual({ source: '一、甲', edited: false })
    t.see(p('一、'))
    t.moved()
    for (const s of ['一', '']) t.see(p(s))
    expect(t.see(p('一、'))).toEqual({ source: '一、甲', edited: true })
  })

  it('几段的稿子逐字删光后，自己写的第一段和它相同，再按回车：不算', () => {
    const t = draftTracker()
    const p = (...s: string[]) => s.map((x) => `<p>${x || '<br>'}</p>`).join('')
    t.put(p('各部门：', '乙'), '甲')
    for (const left of [p('各部门：', ''), p('各部门：'), p('各'), p('')]) t.see(left)
    expect([t.see(p('各部门：')), t.see(p('各部门：', '')), t.see(p('各部门：', '明天停电'))]).toEqual([undefined, undefined, undefined])
    // 段内换行的，删掉换行时占位的一起去掉
    t.put('<p>各部门：<br>乙</p>', '丙')
    for (const left of ['<p>各部门：<br><br></p>', p('各部门：'), p('各'), p('')]) t.see(left)
    expect(t.see(p('各部门：'))).toBeUndefined()
  })

  it('有几个框时各记各的', () => {
    const t = draftTracker()
    const [a, b] = [{}, {}]
    t.put(one, '甲', a)
    t.put(two, '乙', b)
    expect([t.see('', a), t.see(two, b), t.see('<p>自己写的</p>', a), t.see(two + '<p>补充</p>', b)]).toEqual([undefined, { source: '乙', edited: false }, undefined, { source: '乙', edited: true }])
  })
})

describe('公告正文', () => {
  it('白名单里的标签照常显示，样式、类名和事件都去掉', () => {
    expect(render(el('p', { style: 'color:red', class: 'x', onclick: 'alert(1)' }, '假期', el('strong', {}, '三天')))).toEqual([['p', {}, '假期', ['strong', {}, '三天']]])
    expect(render(el('ol', { start: '3' }, el('li', {}, '一')))).toEqual([['ol', { start: 3 }, ['li', {}, '一']]])
    expect(render(el('ol', {}, el('li', {}, '一')))).toEqual([['ol', {}, ['li', {}, '一']]])
    expect(render(el('td', { colspan: '2', rowspan: 'x' }, '班'))).toEqual([['td', { colspan: 2 }, '班']])
  })

  it('不认识的标签去掉、留下文字；图片去掉；脚本和样式连内容去掉', () => {
    expect(render(el('div', {}, '前', el('font', {}, '字')), el('img', { src: 'x', onerror: 'alert(1)' }))).toEqual(['前', '字'])
    expect(render(el('script', {}, 'alert(1)'), el('style', {}, 'p{}'), el('svg', {}, el('a', { href: 'https://a.b' }, 'x')), el('iframe', {}, 'y'))).toEqual([])
  })

  // 样例和服务端 server/internal/notice 的用例一样
  describe('表格的跨列、跨行', () => {
    const cell = (colspan: number, rowspan: number, ...children: Array<Fake | string>) => el('td', { ...(colspan > 1 && { colspan: `${colspan}` }), ...(rowspan > 1 && { rowspan: `${rowspan}` }) }, ...(children.length ? children : ['a']))
    const table = (...rows: Fake[][]) => el('table', {}, el('tbody', {}, ...rows.map((cells) => el('tr', {}, ...cells))))
    const times = <T>(n: number, make: (i: number) => T) => Array.from({ length: n }, (_, i) => make(i))
    /** 留下了多少个跨度；编辑框和粘贴整理出来的要一样。 */
    const spans = (...nodes: Fake[]) => {
      const html = nodesToHtml(nodes as unknown as Node[])
      const count = (html.match(/(col|row)span=/g) ?? []).length
      expect((JSON.stringify(render(...nodes)).match(/"(col|row)span":/g) ?? []).length).toBe(count)
      return count
    }

    it('正常的合并表头、跨 3 行的值班表照原样', () => {
      const duty = el('table', {},
        el('thead', {}, el('tr', {}, cell(1, 2, '日期'), cell(2, 1, '白班'), cell(2, 1, '夜班')), el('tr', {}, ...times(4, () => cell(1, 1)))),
        el('tbody', {}, ...times(9, (i) => el('tr', {}, ...(i % 3 ? [] : [cell(1, 3, '第一组')]), ...times(4, () => cell(1, 1))))))
      expect(spans(duty)).toBe(6)
    })

    it('算上跨下来的，正好 100 列留着，101 列全部去掉；格子和文字都在', () => {
      expect(spans(table([cell(50, 2), cell(50, 1)], [cell(50, 1)]))).toBe(4)
      const over = table([cell(50, 2), cell(50, 1)], [cell(51, 1, '第二行')])
      expect(spans(over)).toBe(0)
      expect(JSON.stringify(render(over)).match(/"td"/g)).toHaveLength(3)
      expect(JSON.stringify(render(over))).toContain('第二行')
    })

    it('跨行只算到最后一行：每行一格 100 × 1000，只有一行时留着，多行时去掉', () => {
      expect(spans(table([cell(100, 1000)]))).toBe(2)
      expect(spans(table(...times(300, () => [cell(100, 1000)])))).toBe(0)
    })

    it('跨行不出所在的 thead、tbody：表头跨下来的不占正文的列，正文自己排得太宽的去掉', () => {
      const parts = (head: Fake[][], body: Fake[][], tag = 'thead') => el('table', {}, ...[[tag, head], ['tbody', body]].map(([name, rows]) => el(name as string, {}, ...(rows as Fake[][]).map((cells) => el('tr', {}, ...cells)))))
      expect(spans(parts([times(100, (c) => cell(1, 100 - c))], times(99, (k) => [cell(k + 1, 1000)])))).toBe(0)
      const wide = [times(60, () => cell(1, 3))]
      const body = times(5, () => times(60, () => cell(1, 1)))
      expect([spans(parts(wide, body)), spans(parts(wide, body, 'tbody'))]).toEqual([60, 60])
      // 表尾的标签会去掉，里面的行直接放在表里，也自成一组；连着的行仍算一组
      expect([spans(parts(wide, body, 'tfoot')), spans(el('table', {}, ...[...wide, ...body].map((cells) => el('tr', {}, ...cells))))]).toEqual([60, 0])
    })

    it('每行 44 格、每格 20 × 50，共 45 行：去掉', () => {
      expect(spans(table(...times(45, () => times(44, () => cell(20, 50)))))).toBe(0)
    })

    it('嵌套的表分开算，互不影响', () => {
      const bad = () => table([cell(100, 2)], [cell(100, 1)])
      expect(spans(table([cell(2, 1, bad())], [cell(1, 1), cell(1, 1)]))).toBe(1)
      expect(spans(table([cell(100, 2, table([cell(3, 1)]))], [cell(100, 1)]))).toBe(1)
      expect(spans(bad(), table([cell(2, 1)]))).toBe(1)
    })
  })

  it('链接只留 http、https', () => {
    expect(render(el('a', { href: 'https://im.example/spaces/3/entries/9', target: '_self' }, '文件'))).toEqual([
      ['a', { href: 'https://im.example/spaces/3/entries/9', target: '_blank', rel: 'noopener noreferrer' }, '文件'],
    ])
    for (const href of ['javascript:alert(1)', ' java\nscript:alert(1)', 'data:text/html,x', '/notices/1', 'file:///c:/x', '']) {
      expect(safeHref(href)).toBeUndefined()
      expect(render(el('a', { href }, '文件'))).toEqual([['a', {}, '文件']])
    }
  })
})

describe('编辑框和粘贴的内容', () => {
  const html = (...nodes: Fake[]) => nodesToHtml(nodes as unknown as Node[])

  it('AI 起草的结果按空行分段；编辑框里的标记不带进正文', () => {
    expect(draftToHtml('\n一、甲<乙\r\n接着\n \n二、丙\n\n\n特此通知。\n')).toBe('<p>一、甲&lt;乙<br>接着</p><p>二、丙</p><p>特此通知。</p>')
    expect(html(el('p', {}, '前'), el('div', { class: 'aiins' }, el('p', {}, '一'), el('p', {}, '二')))).toBe('<p>前</p><p>一</p><p>二</p>')
  })

  it('只留白名单里的标签和属性，文字转义', () => {
    expect(html(el('p', { class: 'MsoNormal', style: 'margin:0' }, el('span', { lang: 'EN-US' }, 'a<b & c'), el('o:p')))).toBe('<p>a&lt;b &amp; c</p>')
    expect(html(el('p', {}, '一', el('br'), '二'), el('ol', { start: '3' }, el('li', {}, '三')))).toBe('<p>一<br>二</p><ol start="3"><li>三</li></ol>')
    expect(html(el('style', {}, 'p{}'), el('img', { src: 'x' }))).toBe('')
  })

  it('没有对应写法的标签换成相近的，不让前后两段连在一起', () => {
    expect(html(el('h1', {}, '标题'), el('div', {}, '一'), el('div', {}, el('div', {}, '二'), el('p', {}, '三')))).toBe('<h2>标题</h2><p>一</p><p>二</p><p>三</p>')
    expect(html(el('p', {}, el('ol', {}, el('li', {}, '一'))))).toBe('<ol><li>一</li></ol>')
  })

  it('链接：地址转义，不是 http、https 的只留文字', () => {
    expect(html(el('a', { href: 'https://a.b/?x=1&y=2', target: '_blank' }, '看'))).toBe('<a href="https://a.b/?x=1&amp;y=2">看</a>')
    expect(html(el('a', { href: 'javascript:alert(1)' }, '看'))).toBe('看')
  })

  it('纯文本一行一段；空白不算正文', () => {
    expect(textToHtml('一\r\n\r\n<二>\n')).toBe('<p>一</p><p><br></p><p>&lt;二&gt;</p>')
    expect(hasText('<p> <br>&nbsp;</p>')).toBe(false)
    expect(hasText('<p>一</p>')).toBe(true)
  })
})
