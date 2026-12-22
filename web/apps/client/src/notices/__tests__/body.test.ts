import { describe, expect, it } from 'vitest'
import type { VNode } from 'vue'
import { renderNodes, safeHref } from '../body'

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
