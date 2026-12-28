import { isVNode, type VNode } from 'vue'
import { describe, expect, it } from 'vitest'
import { renderMarkdown } from '../ImMarkdown'

/** 展开成“标签、属性、文字”，看实际会建出哪些元素。 */
function walk(children: unknown, out: VNode[] = [], text: string[] = []): { nodes: VNode[]; text: string } {
  for (const c of Array.isArray(children) ? children : [children]) {
    if (isVNode(c)) {
      out.push(c)
      walk(c.children, out, text)
    } else if (typeof c === 'string') text.push(c)
  }
  return { nodes: out, text: text.join('') }
}

const TAGS = ['p', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 'blockquote', 'ul', 'ol', 'li', 'code', 'pre', 'a', 'hr', 'br']

describe('Markdown 显示', () => {
  it('各种写法对应的元素', () => {
    const { nodes } = walk(renderMarkdown('# a\n###### f\n**b** *c*\n> d\n\n- e\n\n3. f\n\n`g` [h](https://a.cn/)\n---\n```\ni\n```\nj\nk'))
    expect([...new Set(nodes.map((n) => n.type))].sort()).toEqual([...TAGS].filter((t) => t !== 'h4' && t !== 'h5').sort())
    expect(nodes.find((n) => n.type === 'a')!.props).toEqual({ href: 'https://a.cn/', title: 'https://a.cn/', target: '_blank', rel: 'noopener noreferrer' })
    expect(nodes.find((n) => n.type === 'ol')!.props).toEqual({ start: 3 })
  })

  it('出处编号：只有回答里引用了的才成编号，代码里的和别的方括号照原样', () => {
    const { nodes, text } = walk(renderMarkdown('按标准报销。[1][3]\n- **凭票**[2]\n`a[1]` [9]', [1, 3, 2]))
    expect(nodes.filter((n) => n.type === 'button').map((n) => [n.children, n.props!['data-cite'], n.props!['aria-label']])).toEqual([['1', '1', '出处 1'], ['3', '3', '出处 3'], ['2', '2', '出处 2']])
    expect(text).toContain('[9]')
    expect(walk(renderMarkdown('见 [1]')).text).toBe('见 [1]')
  })

  it('只让一部分地址能点时：别的写成文字，并写出完整地址；文字就是地址的不重复', () => {
    const own = (href: string): boolean => href.startsWith('https://im.example/')
    const { nodes, text } = walk(renderMarkdown('[查看**原文**](https://a.cn/x) https://b.cn [https://c.cn](https://d.cn/) [制度](https://im.example/spaces/1/entries/2)[1]', [1], own))
    expect(nodes.filter((n) => n.type === 'a').map((n) => n.props!.href)).toEqual(['https://im.example/spaces/1/entries/2'])
    expect(nodes.filter((n) => n.type === 'strong' || n.type === 'button')).toHaveLength(2)
    expect(text).toBe('查看原文（https://a.cn/x） https://b.cn https://c.cn（https://d.cn/） 制度1')
  })

  it('脚本、事件属性、危险地址都只是文字：没有别的元素和属性，原文字还在', () => {
    const evil = [
      '<script>alert(1)</script>',
      '<img src=x onerror="alert(1)">',
      '<a href="javascript:alert(1)" onclick="alert(1)">点我</a>',
      '[点我](javascript:alert(1))',
      '[点我](  jaVascript:alert(1))',
      '[点我](data:text/html;base64,PHNjcmlwdD4=)',
      '[点我](vbscript:x)',
      '![x](https://a.cn/x.png)',
      '<iframe srcdoc="x"></iframe><svg onload=alert(1)>',
      '<style>body{display:none}</style>',
      '<b onmouseover=alert(1)>粗</b>',
    ]
    for (const raw of [...evil, ...evil.map((s) => `> - **${s}**`)]) {
      const { nodes, text } = walk(renderMarkdown(raw))
      expect(nodes.map((n) => n.type)).not.toContain('a')
      for (const n of nodes) {
        expect(TAGS).toContain(n.type)
        expect(n.props).toBeNull()
      }
      expect(text).toBe(raw.replace(/^> - \*\*|\*\*$/g, ''))
    }
  })

  it('网址里带引号、尖括号：仍是一个属性值，不会多出属性', () => {
    const { nodes } = walk(renderMarkdown('[a](https://a.cn/"onclick="alert(1)) https://b.cn/"onclick="x'))
    for (const n of nodes.filter((x) => x.type === 'a')) expect(Object.keys(n.props!)).toEqual(['href', 'title', 'target', 'rel'])
  })
})
