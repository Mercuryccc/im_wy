/**
 * 显示 Markdown：应用、机器人消息和 AI 回答共用。支持哪些写法见 @im/core 的 markdown.ts。
 * 内容来自外部系统：逐个节点建元素，不经过 HTML；元素只有 el 里这些，属性只有链接地址和列表的起始编号。
 * 知识库回答里的 [1] 是出处编号，只有 cites 里有的才显示成编号，点了抛出 cite 事件；其他的照原样写。
 * 点链接抛出 open 事件，由使用的地方交给 files/links.ts 的 openLink。样式在 markdown.css。
 */
import { computed, defineComponent, h, type PropType, type VNode, type VNodeArrayChildren } from 'vue'
import { parseMarkdown, type MdBlock, type MdInline } from '@im/core'
import './markdown.css'

type Inline = (n: MdInline) => VNode | string | Array<VNode | string>

function citing(text: string, cites: readonly number[]): Array<VNode | string> {
  return text.split(/\[(\d{1,3})\]/).flatMap((part, i): Array<VNode | string> => {
    if (i % 2 === 0) return part ? [part] : []
    return cites.includes(Number(part)) ? [h('button', { type: 'button', class: 'cno num', 'data-cite': part, 'aria-label': `出处 ${part}` }, part)] : [`[${part}]`]
  })
}

const inlineOf = (cites: readonly number[]): Inline => function inline(n): ReturnType<Inline> {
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

export function renderMarkdown(text: string, cites: readonly number[] = []): VNodeArrayChildren {
  return parseMarkdown(text).map(blockOf(inlineOf(cites)))
}

export default defineComponent({
  name: 'ImMarkdown',
  props: { text: { type: String, required: true }, cites: { type: Array as PropType<number[]>, default: () => [] } },
  emits: { open: (_e: MouseEvent, _href: string) => true, cite: (_no: number) => true },
  setup(props, { emit }) {
    const blocks = computed(() => parseMarkdown(props.text))
    const onClick = (e: MouseEvent) => {
      const no = (e.target as Element | null)?.closest?.('[data-cite]')?.getAttribute('data-cite')
      if (no) return void (e.type === 'click' && emit('cite', Number(no)))
      const href = (e.target as Element | null)?.closest?.('a')?.getAttribute('href')
      if (href) emit('open', e, href)
    }
    return () => h('div', { class: 'md', onClick, onAuxclick: onClick }, blocks.value.map(blockOf(inlineOf(props.cites))))
  },
})
