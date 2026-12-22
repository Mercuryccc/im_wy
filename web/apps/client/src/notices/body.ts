/**
 * 公告正文的显示：服务端已经按白名单净化过，这里显示前再过滤一次（notices.md「正文」，技术设计「页面安全」）。
 *
 * 不把 HTML 直接放进页面：先用浏览器的解析器解析成一份不会执行脚本、不会加载资源的文档，
 * 再只把白名单里的标签和属性一个个建出来；其余标签去掉、保留文字，脚本和样式连内容一起去掉。
 */
import { h, type VNodeChild } from 'vue'

const TAGS = new Set(
  'p br hr strong b em i u s h2 h3 h4 ul ol li blockquote a table thead tbody tr th td'.split(' '),
)
/** 连里面的内容一起去掉。 */
const DROPPED = new Set('script style template noscript iframe object embed svg math title head'.split(' '))
const EMPTY = new Set(['br', 'hr'])
const MAX_DEPTH = 100

function attrsOf(tag: string, el: Element): Record<string, string | number> {
  const number = (name: string, min: number, max: number) => {
    const value = el.getAttribute(name)
    const n = value ? Number(value) : NaN
    return Number.isInteger(n) && n >= min && n <= max ? { [name]: n } : {}
  }
  if (tag === 'a') {
    const href = safeHref(el.getAttribute('href'))
    return href ? { href, target: '_blank', rel: 'noopener noreferrer' } : {}
  }
  if (tag === 'ol') return number('start', 0, 100_000)
  if (tag === 'th' || tag === 'td') return { ...number('colspan', 2, 100), ...number('rowspan', 2, 1000) }
  return {}
}

/** 链接只允许 http、https 的完整地址。 */
export function safeHref(value: string | null): string | undefined {
  if (!value) return undefined
  try {
    const url = new URL(value.trim())
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : undefined
  } catch {
    return undefined
  }
}

export function renderNodes(nodes: ArrayLike<Node>, depth = 0): VNodeChild[] {
  const out: VNodeChild[] = []
  for (const node of Array.from(nodes)) {
    if (node.nodeType === 3) {
      out.push(node.textContent ?? '')
      continue
    }
    if (node.nodeType !== 1 || depth > MAX_DEPTH) continue
    const tag = node.nodeName.toLowerCase()
    if (DROPPED.has(tag)) continue
    const children = EMPTY.has(tag) ? [] : renderNodes(node.childNodes, depth + 1)
    if (TAGS.has(tag)) out.push(h(tag, attrsOf(tag, node as Element), children))
    else out.push(...children)
  }
  return out
}

export function renderBody(html: string): VNodeChild[] {
  return renderNodes(new DOMParser().parseFromString(html, 'text/html').body.childNodes)
}
