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
/** 一张表格算上跨列、跨行后最多多少列，和服务端 server/internal/notice/body.go 一致。 */
const MAX_COLUMNS = 100

/** 一行里的单元格；嵌套的表另算。 */
function cellsOf(node: Node, out: Element[] = []): Element[] {
  for (const child of Array.from(node.childNodes)) {
    const tag = child.nodeName.toLowerCase()
    if (tag === 'td' || tag === 'th') out.push(child as Element)
    else if (tag !== 'table' && !DROPPED.has(tag)) cellsOf(child, out)
  }
  return out
}

/** 一张表里的各行，按组分开：每个 thead、tbody 各是一组，直接放在表里、连着的行是一组（tfoot 的标签会去掉，里面的行也算）。 */
function rowGroups(node: Node, out: Element[][] = [[]]): Element[][] {
  for (const child of Array.from(node.childNodes)) {
    const tag = child.nodeName.toLowerCase()
    if (tag === 'tr') out.at(-1)!.push(child as Element)
    else if (tag === 'thead' || tag === 'tbody') {
      out.push([])
      rowGroups(child, out).push([])
    } else if (tag !== 'table' && !DROPPED.has(tag)) rowGroups(child, out)
  }
  return out
}

/**
 * 这张表的跨列、跨行能不能留：按 HTML 的占位规则逐行算每格落在第几列，跨行只算到本组的最后一行，哪一组超过 MAX_COLUMNS 列就不留。
 * 只限单个单元格不够：上面各行跨下来的会把后面的往右挤，列数越来越多，浏览器排版很久。
 */
function spansFit(table: Node): boolean {
  return rowGroups(table).every(groupFits)
}

function groupFits(rows: Element[]): boolean {
  /** 每一列还被上面的单元格占着几行。 */
  const held: number[] = []
  for (const [r, row] of rows.entries()) {
    let col = 0
    for (const cell of cellsOf(row)) {
      const { colspan = 1, rowspan = 1 } = attrsOf('td', cell)
      while (held[col]) col += 1
      if (col + Number(colspan) > MAX_COLUMNS) return false
      for (const end = col + Number(colspan); col < end; col += 1) held[col] = Math.max(held[col] ?? 0, Math.min(Number(rowspan), rows.length - r))
    }
    for (let c = 0; c < held.length; c++) if (held[c]) held[c]! -= 1
  }
  return true
}

/** spans：单元格所在的表格能不能留跨列、跨行。 */
function attrsOf(tag: string, el: Element, spans = true): Record<string, string | number> {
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
  if (spans && (tag === 'th' || tag === 'td')) return { ...number('colspan', 2, 100), ...number('rowspan', 2, 1000) }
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

export function renderNodes(nodes: ArrayLike<Node>, depth = 0, spans = true): VNodeChild[] {
  const out: VNodeChild[] = []
  for (const node of Array.from(nodes)) {
    if (node.nodeType === 3) {
      out.push(node.textContent ?? '')
      continue
    }
    if (node.nodeType !== 1 || depth > MAX_DEPTH) continue
    const tag = node.nodeName.toLowerCase()
    if (DROPPED.has(tag)) continue
    const children = EMPTY.has(tag) ? [] : renderNodes(node.childNodes, depth + 1, tag === 'table' ? spansFit(node) : spans)
    if (TAGS.has(tag)) out.push(h(tag, attrsOf(tag, node as Element, spans), children))
    else out.push(...children)
  }
  return out
}

export function renderBody(html: string): VNodeChild[] {
  return renderNodes(new DOMParser().parseFromString(html, 'text/html').body.childNodes)
}

// ---- 编辑框和粘贴的内容整理成同一份白名单里的 HTML ----

/** 白名单里没有、但有对应写法的标签；直接去掉会让前后两段连在一起。 */
const RENAMED: Record<string, string> = { h1: 'h2', h5: 'h4', h6: 'h4', div: 'p', strike: 's', del: 's' }
const BLOCKS = new Set('p div h1 h2 h3 h4 h5 h6 ul ol li blockquote table thead tbody tr th td hr'.split(' '))

export const escapeText = (s: string): string => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
const escapeAttr = (s: string): string => escapeText(s).replace(/"/g, '&quot;')

export function nodesToHtml(nodes: ArrayLike<Node>, depth = 0, spans = true): string {
  let out = ''
  for (const node of Array.from(nodes)) {
    if (node.nodeType === 3) out += escapeText(node.textContent ?? '')
    if (node.nodeType !== 1 || depth > MAX_DEPTH) continue
    const name = node.nodeName.toLowerCase()
    if (DROPPED.has(name)) continue
    // 里面还有段落、列表的 div 和 p 只是容器（编辑框里把一段变成列表时，浏览器会把列表留在 p 里）
    const holder = (name === 'div' || name === 'p') && Array.from(node.childNodes).some((c) => BLOCKS.has(c.nodeName.toLowerCase()))
    const tag = holder ? '' : (RENAMED[name] ?? name)
    const inner = EMPTY.has(tag) ? '' : nodesToHtml(node.childNodes, depth + 1, tag === 'table' ? spansFit(node) : spans)
    if (!TAGS.has(tag)) {
      out += inner
      continue
    }
    const attrs = attrsOf(tag, node as Element, spans)
    if (tag === 'a' && !attrs.href) {
      out += inner
      continue
    }
    const text = Object.entries(attrs)
      .filter(([key]) => key !== 'target' && key !== 'rel') // 服务端统一加
      .map(([key, value]) => ` ${key}="${escapeAttr(String(value))}"`)
      .join('')
    out += EMPTY.has(tag) ? `<${tag}>` : `<${tag}${text}>${inner}</${tag}>`
  }
  return out
}

/** 粘贴进来的 HTML（例如 Word）：只留白名单里的格式。 */
export function cleanHtml(html: string): string {
  return nodesToHtml(new DOMParser().parseFromString(html, 'text/html').body.childNodes)
}

/** 纯文本：一行一段。 */
export function textToHtml(text: string): string {
  return text
    .replace(/\r\n?/g, '\n')
    .replace(/\n+$/, '')
    .split('\n')
    .map((line) => `<p>${escapeText(line) || '<br>'}</p>`)
    .join('')
}

/** AI 起草的结果（纯文本）：空行分段，每段一个段落，段里的换行照留。 */
export function draftToHtml(text: string): string {
  return text
    .replace(/\r\n?/g, '\n')
    .trim()
    .split(/\n\s*\n/)
    .map((p) => `<p>${escapeText(p).replace(/\n/g, '<br>')}</p>`)
    .join('')
}

/** 正文里那一稿起草内容：source 是放进来时的原文，edited 是放进来以后自己又改过。 */
export interface Drafted {
  source: string
  edited: boolean
}

/**
 * 认出底色框里现在是哪一稿，按框里的 HTML 认，撤销、重做以后也认得。留着前一稿另外插入时有几个框，各记各的。
 * 框里删光了就不算起草内容了，之后再写的是自己的；撤销回来才又算。
 */
export function draftTracker() {
  /** 段落删空时会补一个占位的换行，比长短时不算它。 */
  const size = (html: string) => html.replace(/<br>(?=<\/)/g, '').length
  /** 没有值的是换成了自己写的。 */
  const known = new Map<string, Drafted | undefined>()
  const boxes = new WeakMap<object, { last: string; now?: Drafted; shrinking: boolean }>()
  const only = {}
  const stateOf = (box: object) => {
    const state = boxes.get(box) ?? { last: '', shrinking: false }
    boxes.set(box, state)
    return state
  }
  return {
    /** 刚放进来一稿。 */
    put(html: string, source: string, box: object = only): Drafted {
      const s = stateOf(box)
      if (s.now) known.set(s.last, s.now)
      const now = { source, edited: false }
      known.set(html, now)
      boxes.set(box, { last: html, now, shrinking: false })
      return now
    },
    /** 框里的内容变了。 */
    see(html: string, box: object = only): Drafted | undefined {
      const s = stateOf(box)
      if (html === s.last) return s.now
      const [was, shorter] = [s.now, size(html) < size(s.last)]
      s.now = known.has(html) ? known.get(html) : was && hasText(html) ? { source: was.source, edited: true } : undefined
      // 撤销回到起草内容：离开的是自己写的，重做时要认得
      if (!was && s.now && hasText(s.last)) known.set(s.last, undefined)
      // 按住退格删光是一步撤销，直接回到开始删的时候，所以只在开始变短时记。途中的不记：最后剩一个字的，会和自己写的第一个字认混
      if (was && !s.shrinking && (!s.now || shorter)) known.set(s.last, was)
      s.shrinking = shorter
      s.last = html
      return s.now
    },
    /** 接下来的改动另算一步撤销：换了光标、撤销过、换了一种改法。 */
    moved(box: object = only): void {
      stateOf(box).shrinking = false
    },
  }
}

/** 编辑框里选中的一段。 */
export interface Picked {
  text: string
  /** 带格式，或跨着列表、小标题、表格：换成纯文本后就没有了。 */
  styled: boolean
  range: Range
  /** 选中时 range 里的文字，用来认有没有改过。 */
  raw: string
}

/** 正文里有没有文字。 */
export function hasText(html: string): boolean {
  return html.replace(/<[^>]*>|&nbsp;|\s/g, '') !== ''
}
