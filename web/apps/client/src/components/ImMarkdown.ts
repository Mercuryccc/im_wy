/**
 * 显示 Markdown：应用、机器人消息和 AI 回答共用。支持哪些写法见 @im/core 的 markdown.ts。
 * 内容来自外部系统：逐个节点建元素，不经过 HTML；元素只有 el 里这些，属性只有链接地址和列表的起始编号。
 * 知识库回答里的 [1] 是出处编号，只有 cites 里有的才显示成编号，点了抛出 cite 事件；其他的照原样写。
 * 点链接抛出 open 事件，由使用的地方交给 files/links.ts 的 openLink。样式在 markdown.css。
 * linkable 说哪些地址能点，不传时都能点；不能点的把文字和完整地址都写出来。AI 的回答只有本服务器的文件库、公告地址能点。
 */
import { computed, defineComponent, h, type PropType, type VNode, type VNodeArrayChildren } from 'vue'
import { parseMarkdown, webHref, type MdBlock, type MdInline } from '@im/core'
import './markdown.css'

type Inline = (n: MdInline) => VNode | string | Array<VNode | string>
type Linkable = (href: string) => boolean

const plainOf = (list: MdInline[]): string => list.map((n) => ('c' in n ? plainOf(n.c) : 'text' in n ? n.text : ' ')).join('')

function citing(text: string, cites: readonly number[]): Array<VNode | string> {
  return text.split(/\[(\d{1,3})\]/).flatMap((part, i): Array<VNode | string> => {
    if (i % 2 === 0) return part ? [part] : []
    return cites.includes(Number(part)) ? [h('button', { type: 'button', class: 'cno num', 'data-cite': part, 'aria-label': `出处 ${part}` }, part)] : [`[${part}]`]
  })
}

const inlineOf = (cites: readonly number[], linkable?: Linkable): Inline => function inline(n): ReturnType<Inline> {
  switch (n.t) {
    case 'text':
      return cites.length ? citing(n.text, cites) : n.text
    case 'br':
      return h('br')
    case 'code':
      return h('code', n.text)
    case 'b':
      return h('strong', n.c.flatMap(inline))
    case 'i':
      return h('em', n.c.flatMap(inline))
    case 'a':
      // 文字本身就是这个地址的，不重复写
      if (linkable && !linkable(n.href)) return [...n.c.flatMap(inline), webHref(plainOf(n.c)) === n.href ? '' : `（${n.href}）`]
      // 显示的文字可以写成别的网址，桌面端又不显示链接地址：停在上面能看到实际地址
      return h('a', { href: n.href, title: n.href, target: '_blank', rel: 'noopener noreferrer' }, n.c.flatMap(inline))
  }
}

const blockOf = (inline: Inline) => function block(b: MdBlock): VNode {
  switch (b.t) {
    case 'p':
      return h('p', b.c.flatMap(inline))
    case 'h':
      // 页面上已经有 h1、h2，消息里的标题从 h3 开始；大小按写的级别
      return h(`h${Math.min(b.level + 2, 6)}`, { class: `mh${Math.min(b.level, 4)}` }, b.c.flatMap(inline))
    case 'quote':
      return h('blockquote', b.c.map(block))
    case 'list':
      return h(b.start === undefined ? 'ul' : 'ol', b.start === undefined || b.start === 1 ? null : { start: b.start }, b.items.map((x) => h('li', x.map(block))))
    case 'code':
      return h('pre', { tabindex: 0 }, h('code', b.text))
    case 'hr':
      return h('hr')
  }
}

export function renderMarkdown(text: string, cites: readonly number[] = [], linkable?: Linkable): VNodeArrayChildren {
  return parseMarkdown(text).map(blockOf(inlineOf(cites, linkable)))
}

export default defineComponent({
  name: 'ImMarkdown',
  props: { text: { type: String, required: true }, cites: { type: Array as PropType<number[]>, default: () => [] }, linkable: { type: Function as PropType<Linkable>, default: undefined } },
  emits: { open: (_e: MouseEvent, _href: string) => true, cite: (_no: number) => true },
  setup(props, { emit }) {
    const blocks = computed(() => parseMarkdown(props.text))
    const onClick = (e: MouseEvent) => {
      const no = (e.target as Element | null)?.closest?.('[data-cite]')?.getAttribute('data-cite')
      if (no) return void (e.type === 'click' && emit('cite', Number(no)))
      const href = (e.target as Element | null)?.closest?.('a')?.getAttribute('href')
      if (href) emit('open', e, href)
    }
    return () => h('div', { class: 'md', onClick, onAuxclick: onClick }, blocks.value.map(blockOf(inlineOf(props.cites, props.linkable))))
  },
})
