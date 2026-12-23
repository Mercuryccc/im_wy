/**
 * 显示 Markdown：应用、机器人消息和 AI 回答共用。支持哪些写法见 @im/core 的 markdown.ts。
 * 内容来自外部系统：逐个节点建元素，不经过 HTML；元素只有 el 里这些，属性只有链接地址和列表的起始编号。
 * 点链接抛出 open 事件，由使用的地方交给 files/links.ts 的 openLink。样式在 markdown.css。
 */
import { computed, defineComponent, h, type VNode, type VNodeArrayChildren } from 'vue'
import { parseMarkdown, type MdBlock, type MdInline } from '@im/core'
import './markdown.css'

function inline(n: MdInline): VNode | string {
  switch (n.t) {
    case 'text':
      return n.text
    case 'br':
      return h('br')
    case 'code':
      return h('code', n.text)
    case 'b':
      return h('strong', n.c.map(inline))
    case 'i':
      return h('em', n.c.map(inline))
    case 'a':
      // 显示的文字可以写成别的网址，桌面端又不显示链接地址：停在上面能看到实际地址
      return h('a', { href: n.href, title: n.href, target: '_blank', rel: 'noopener noreferrer' }, n.c.map(inline))
  }
}

function block(b: MdBlock): VNode {
  switch (b.t) {
    case 'p':
      return h('p', b.c.map(inline))
    case 'h':
      // 页面上已经有 h1、h2，消息里的标题从 h3 开始；大小按写的级别
      return h(`h${Math.min(b.level + 2, 6)}`, { class: `mh${Math.min(b.level, 4)}` }, b.c.map(inline))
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

export function renderMarkdown(text: string): VNodeArrayChildren {
  return parseMarkdown(text).map(block)
}

export default defineComponent({
  name: 'ImMarkdown',
  props: { text: { type: String, required: true } },
  emits: { open: (_e: MouseEvent, _href: string) => true },
  setup(props, { emit }) {
    const blocks = computed(() => parseMarkdown(props.text))
    const onClick = (e: MouseEvent) => {
      const href = (e.target as Element | null)?.closest?.('a')?.getAttribute('href')
      if (href) emit('open', e, href)
    }
    return () => h('div', { class: 'md', onClick, onAuxclick: onClick }, blocks.value.map(block))
  },
})
