/**
 * Markdown 解析：应用、机器人消息和 AI 回答共用（docs/api/messages.md「markdown」的白名单）。
 *
 * - 支持：标题、粗体、斜体、引用、列表、行内代码、代码块、链接（含直接写的网址）、分隔线。其余写法（表格、图片、HTML、删除线……）按原文字显示。
 * - 只产出下面几种节点，不产出 HTML；界面逐个建成元素（client 的 components/ImMarkdown.ts），所以不需要过滤 HTML。
 * - 和 CommonMark 不同的地方：换行就是换行（企业微信、钉钉的消息这样写）；** 挨着中文标点也算粗体；列表缩进 2 格就算下一级；
 *   文件名里的 *（a*.log）不算斜体；``` 后面不像语言名的文字当代码的第一行，不丢掉。
 * - 内容来自外部系统，处理时间要和长度成正比：不用会反复回退的正则，嵌套层数有上限。
 */
export type MdInline =
  | { t: 'text'; text: string }
  | { t: 'br' }
  | { t: 'code'; text: string }
  | { t: 'b' | 'i'; c: MdInline[] }
  | { t: 'a'; href: string; c: MdInline[] }

export type MdBlock =
  | { t: 'p'; c: MdInline[] }
  | { t: 'h'; level: number; c: MdInline[] }
  | { t: 'quote'; c: MdBlock[] }
  /** start：有序列表从几开始；无序列表没有。 */
  | { t: 'list'; start?: number; items: MdBlock[][] }
  | { t: 'code'; text: string }
  | { t: 'hr' }

/** 引用、列表最多套几层；再深的按文字显示。 */
const MAX_DEPTH = 8
/** 同时没配上对的 *、[ 最多记几个，再多就不管最早的；也就限制了行内的嵌套层数。 */
const MAX_OPEN = 20

/** 链接只允许 http、https 的完整地址；不行时为 undefined。 */
export function webHref(value: string): string | undefined {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : undefined
  } catch {
    return undefined
  }
}

// ---- 行内 ----

/** 没有特殊含义的一段。 */
const PLAIN = /[^\\\n`<h![\]*_]+/y
/** 遇到 [ 也结束，后面可能是另一个 [文字](地址)。 */
const BARE_URL = /https?:\/\/[^\s<>"'`*|[\]，。；：！？、（）【】《》“”]+/y
const ANGLE_URL = /<(https?:\/\/[^\s<>]{1,2048})>/y
/** ] 后面的 (地址 "说明")；地址里可以有一层括号，写成 \( \) 的不算括号。 */
const DEST = /\([ \t]*<?((?:\\[\\()]|\\(?![\\()])|[^\s<>()\\]|\((?:\\[\\()]|\\(?![\\()])|[^\s<>()\\]){0,500}\)){1,2048})>?(?:[ \t]+(?:"[^"\n]{0,200}"|'[^'\n]{0,200}'))?[ \t]*\)/y
const ESCAPABLE = /[!-/:-@[-`{-~]/
/** 末尾单出来的 \，后面的标点归它管。 */
const LONE_ESCAPE = /[^\\](?:\\\\)*\\$/
const ESCAPES = /\\([!-/:-@[-`{-~])/g
const WORD = /[\p{L}\p{N}_]/u
/** * 后面是这些时多半是文件名、路径或 count(*)，不是强调的开头。 */
const AFTER_WILDCARD = /[./),;:=?&|\\-]/

const blank = (c: string | undefined): boolean => c === undefined || /\s/.test(c)

function match(re: RegExp, src: string, at: number): RegExpExecArray | null {
  re.lastIndex = at
  return re.exec(src)
}

/**
 * 去掉网址末尾的标点（tail）；右括号只在比左括号多时才去掉，如“（见 https://a.cn/x_(1)）”里的地址。
 * escapes：反斜杠是转义（只有 markdown 是），末尾单出来的一个属于后面的标点，也去掉，再接着看它前面的。
 */
export function trimUrl(url: string, tail: string, escapes = false): string {
  let extra = 0
  for (const c of url) extra += c === ')' ? 1 : c === '(' ? -1 : 0
  let end = url.length
  for (; end > 0; end -= 1) {
    const c = url[end - 1]!
    if (c === ')' && extra > 0) extra -= 1
    else if (escapes && c === '\\') {
      let n = 1
      while (url[end - 1 - n] === '\\') n += 1
      if (n % 2 === 0) break
    } else if (!tail.includes(c)) break
  }
  return url.slice(0, end)
}

type TextNode = Extract<MdInline, { t: 'text' }>
/** 还没配上对的 * 或 _：at 是占位文字在 out 里的位置。 */
interface Mark {
  ch: string
  n: number
  at: number
  node: TextNode
}
interface Bracket {
  at: number
  from: number
  image: boolean
  /** 里面已经有链接：链接不能套链接。 */
  used: boolean
}

export function parseInline(src: string): MdInline[] {
  const out: MdInline[] = []
  const marks: Mark[] = []
  const brackets: Bracket[] = []
  /** 往后已经找不到这么长的一串反引号了。 */
  const unclosed = new Set<number>()
  let text = ''
  const flush = () => {
    if (text) out.push({ t: 'text', text })
    text = ''
  }
  const push = (node: MdInline) => {
    flush()
    out.push(node)
  }
  const dropFrom = (list: Array<{ at: number }>, at: number) => {
    while (list.length && list[list.length - 1]!.at >= at) list.pop()
  }

  let i = 0
  while (i < src.length) {
    const plain = match(PLAIN, src, i)
    if (plain) {
      text += plain[0]
      i += plain[0].length
      continue
    }
    const c = src[i]!
    const next = src[i + 1]
    if (c === '\\' && next && ESCAPABLE.test(next)) {
      text += next
      i += 2
    } else if (c === '\n') {
      text = text.trimEnd()
      push({ t: 'br' })
      i += 1
      while (src[i] === ' ' || src[i] === '\t') i += 1
    } else if (c === '`') {
      const n = runLength(src, i)
      const end = unclosed.has(n) ? -1 : closingTicks(src, i + n, n)
      if (end < 0) {
        unclosed.add(n)
        text += '`'.repeat(n)
        i += n
      } else {
        const code = src.slice(i + n, end).replace(/\n/g, ' ')
        push({ t: 'code', text: code.length > 2 && code[0] === ' ' && code.endsWith(' ') && /[^ ]/.test(code) ? code.slice(1, -1) : code })
        i = end + n
      }
    } else if (c === 'h' || c === '<') {
      const m = match(c === 'h' ? BARE_URL : ANGLE_URL, src, i)
      let url = m ? (m[1] ?? m[0]) : ''
      // 句末标点、用来配对的 _ 不算网址的一部分
      if (c === 'h') url = trimUrl(url, marks.some((k) => k.ch === '_') ? '.,;:!?_' : '.,;:!?', true)
      const plain = url.replace(ESCAPES, '$1')
      // <网址\> 里的 > 是普通文字，不是结尾
      const href = plain && !(c === '<' && LONE_ESCAPE.test(url)) ? webHref(plain) : undefined
      if (href) {
        push({ t: 'a', href, c: [{ t: 'text', text: plain }] })
        i += c === 'h' ? url.length : m![0].length
      } else {
        // 不合法的网址整段当文字，不从里面下一个 h 再认一遍：一长串这样的网址，处理时间也只和长度成正比
        text += c === 'h' && url ? plain : c
        i += c === 'h' && url ? url.length : 1
      }
    } else if (c === '[' || (c === '!' && next === '[')) {
      const mark = c === '[' ? '[' : '!['
      flush()
      if (brackets.length === MAX_OPEN) brackets.shift()
      brackets.push({ at: out.length, from: i, image: c === '!', used: false })
      out.push({ t: 'text', text: mark })
      i += mark.length
    } else if (c === ']') {
      const open = brackets.pop()
      const dest = open && match(DEST, src, i + 1)
      if (!open || !dest) {
        text += c
        i += 1
        continue
      }
      const end = i + 1 + dest[0].length
      const href = webHref(dest[1]!.replace(ESCAPES, '$1'))
      if (open.image) {
        // 图片不显示，照原样写出来
        text = ''
        out.length = open.at
        dropFrom(marks, open.at)
        out.push({ t: 'text', text: src.slice(open.from, end) })
      } else if (href && !open.used) {
        flush()
        const inner = out.splice(open.at).slice(1)
        dropFrom(marks, open.at)
        for (const b of brackets) if (!b.image) b.used = true
        out.push({ t: 'a', href, c: inner.length ? unlink(inner) : [{ t: 'text', text: href }] })
      } else text += src.slice(i, end).replace(ESCAPES, '$1')
      i = end
    } else if (c === '*' || c === '_') {
      let n = runLength(src, i)
      const [prev, after] = [src[i - 1], src[i + n]]
      i += n
      if (n > 3) {
        text += c.repeat(n)
        continue
      }
      // _ 夹在词中间（snake_case）时不算
      // **.NET** 这样的照样算；** 只有紧跟在字母、数字或 / 后面（src/**/*.ts）才当成路径
      const wildcard = c === '*' && AFTER_WILDCARD.test(after ?? '') && (n === 1 || /[\w/]/.test(prev ?? ''))
      const canOpen = !blank(after) && !wildcard && !(c === '_' && prev && WORD.test(prev))
      // 两边都是 / 的 ** 是路径，也不算结尾：粗体里的 src/**/*.ts
      const inPath = c === '*' && n === 2 && prev === '/' && after === '/'
      const canClose = !blank(prev) && !inPath && !(c === '_' && after && WORD.test(after))
      while (n > 0 && canClose) {
        // 长度加起来是 3 的倍数的不配（都是 3 个的除外），接着往前找：粗体里的 a*.log 不拆开外面的 **
        let k = marks.length - 1
        while (k >= 0 && !(marks[k]!.ch === c && ((marks[k]!.n + n) % 3 !== 0 || (marks[k]!.n === 3 && n === 3)))) k -= 1
        if (k < 0) break
        const open = marks[k]!
        flush()
        marks.length = k + 1
        dropFrom(brackets, open.at)
        const use = Math.min(2, n, open.n)
        out.push({ t: use === 2 ? 'b' : 'i', c: out.splice(open.at + 1) })
        open.n -= use
        n -= use
        open.node.text = c.repeat(open.n)
        if (!open.n) marks.pop()
      }
      if (!n) continue
      if (canOpen) {
        const node: TextNode = { t: 'text', text: c.repeat(n) }
        flush()
        if (marks.length === MAX_OPEN) marks.shift()
        marks.push({ ch: c, n, at: out.length, node })
        out.push(node)
      } else text += c.repeat(n)
    } else {
      text += c
      i += 1
    }
  }
  flush()
  return tidy(out)
}

function runLength(src: string, at: number): number {
  let end = at
  while (src[end] === src[at]) end += 1
  return end - at
}

/** 从 at 往后找正好 n 个的一串反引号。 */
function closingTicks(src: string, at: number, n: number): number {
  for (let i = src.indexOf('`', at); i >= 0; ) {
    const len = runLength(src, i)
    if (len === n) return i
    i = src.indexOf('`', i + len)
  }
  return -1
}

/** 链接文字里直接写的网址不再单独成链接。 */
function unlink(list: MdInline[]): MdInline[] {
  return list.flatMap((n) => (n.t === 'a' ? n.c : n.t === 'b' || n.t === 'i' ? [{ ...n, c: unlink(n.c) }] : [n]))
}

/** 合并相邻的文字，去掉空的。 */
function tidy(list: MdInline[]): MdInline[] {
  const out: MdInline[] = []
  for (const n of list) {
    const last = out[out.length - 1]
    if (n.t !== 'text') out.push('c' in n ? { ...n, c: tidy(n.c) } : n)
    else if (last?.t === 'text') last.text += n.text
    else if (n.text) out.push({ ...n })
  }
  return out
}

// ---- 分块 ----

const RULE = /^([-*_])(?:[ \t]*\1){2,}$/
const HEADING = /^(#{1,6})[ \t]+([^]*)$/
/** ``` 后面的语言名，如 sh、c++、js {1,3} title="a"、{.sh}；{"a":1} 这样的是内容。 */
const LANG = /^(?:[a-z][\w+#.-]*|\{[.#\d][^{}":]*\})(?:[ \t]+(?:\{[^{}]*\}|[\w-]+=(?:"[^"]*"|[^\s"]\S*)))*$/i
const ITEM = /^([-*+]|\d{1,9}[.)])(?:[ \t]+|$)/

/** 代码块的开头：mark 是那串反引号或 ~，info 是同一行后面的文字。 */
function fenceOf(s: string): { mark: string; info: string } | undefined {
  if (s[0] !== '`' && s[0] !== '~') return undefined
  const n = runLength(s, 0)
  return n < 3 || s.includes('`', s[0] === '`' ? n : 0) ? undefined : { mark: s.slice(0, n), info: s.slice(n).trim() }
}

/** 行首缩进几格；制表符补到 4 的倍数。 */
function indentOf(line: string): number {
  let n = 0
  for (const c of line) {
    if (c === ' ') n += 1
    else if (c === '\t') n += 4 - (n % 4)
    else break
  }
  return n
}

/** 去掉行首最多 n 格缩进。 */
function dedent(line: string, n: number): string {
  let i = 0
  for (let col = 0; col < n && (line[i] === ' ' || line[i] === '\t'); i += 1) col += line[i] === '\t' ? 4 - (col % 4) : 1
  return line.slice(i)
}

/** 列表项的种类：- * + . )，换了就是另一个列表。 */
function itemOf(s: string): { mark: string; kind: string } | undefined {
  const m = RULE.test(s) ? null : ITEM.exec(s)
  return m ? { mark: m[0], kind: m[1]!.slice(-1) } : undefined
}

/** 这一行不接在上一段后面，另起一块。有序列表只有从 1 开始才能打断段落（“2026. 1 月”这样的不算）。 */
function interrupts(s: string): boolean {
  return s.startsWith('>') || !!fenceOf(s) || RULE.test(s) || HEADING.test(s) || /^(?:[-*+]|1[.)])[ \t]+\S/.test(s)
}

export function parseMarkdown(text: string): MdBlock[] {
  return blocksOf(text.replace(/\r\n?/g, '\n').split('\n'), 0)
}

function blocksOf(lines: string[], depth: number): MdBlock[] {
  const out: MdBlock[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]!
    const s = line.trim()
    if (!s) {
      i += 1
      continue
    }
    const fence = fenceOf(s)
    if (fence) {
      // 没写结束的一直到末尾：AI 的回答边收边显示时就是这样
      const { mark, info } = fence
      const [indent, body] = [indentOf(line), [] as string[]]
      // 不像语言名：没换行就写内容了（```ERROR 1045: …），当代码的第一行；这样写的结尾也常常不换行
      const glued = info !== '' && !LANG.test(info)
      const last = (text: string) => glued && text.endsWith(mark) && body.push(text.slice(0, -mark.length)) > 0
      let closed = last(info)
      if (glued && !closed) body.push(info)
      for (i += 1; i < lines.length && !closed; i += 1) {
        const t = lines[i]!.trim()
        closed = (t.length >= mark.length && t[0] === mark[0] && runLength(t, 0) === t.length) || last(dedent(lines[i]!, indent).trimEnd())
        if (!closed) body.push(dedent(lines[i]!, indent))
      }
      out.push({ t: 'code', text: body.join('\n') })
      continue
    }
    if (RULE.test(s)) {
      out.push({ t: 'hr' })
      i += 1
      continue
    }
    const heading = HEADING.exec(s)
    if (heading) {
      out.push({ t: 'h', level: heading[1]!.length, c: parseInline(headingText(heading[2]!)) })
      i += 1
      continue
    }
    if (depth < MAX_DEPTH && s.startsWith('>')) {
      const body: string[] = []
      for (; i < lines.length; i += 1) {
        const t = lines[i]!.trimStart()
        if (!t.startsWith('>')) break
        body.push(t.slice(t[1] === ' ' ? 2 : 1))
      }
      out.push({ t: 'quote', c: blocksOf(body, depth + 1) })
      continue
    }
    const item = depth < MAX_DEPTH ? itemOf(s) : undefined
    if (item) {
      const list = readList(lines, i, item.kind)
      i = list.end
      const start = Number.parseInt(item.mark, 10)
      out.push({ t: 'list', ...(Number.isNaN(start) ? {} : { start }), items: list.items.map((l) => blocksOf(l, depth + 1)) })
      continue
    }
    const para = [s]
    for (i += 1; i < lines.length; i += 1) {
      const t = lines[i]!.trim()
      if (!t || interrupts(t)) break
      para.push(t)
    }
    out.push({ t: 'p', c: parseInline(para.join('\n')) })
  }
  return out
}

/** 标题末尾成对写的 # 不显示。 */
function headingText(s: string): string {
  let end = s.length
  while (s[end - 1] === '#') end -= 1
  return end < s.length && (end === 0 || blank(s[end - 1])) ? s.slice(0, end).trimEnd() : s
}

function readList(lines: string[], from: number, kind: string): { items: string[][]; end: number } {
  const base = indentOf(lines[from]!)
  const items: string[][] = []
  let i = from
  while (i < lines.length) {
    let j = i
    while (j < lines.length && !lines[j]!.trim()) j += 1
    if (j === lines.length) break
    const line = lines[j]!
    const indent = indentOf(line)
    const item = indent < base + 2 ? itemOf(line.trim()) : undefined
    if (item?.kind === kind) {
      items.push([line.trim().slice(item.mark.length)])
    } else if (indent >= base + 2) {
      const current = items[items.length - 1]!
      for (; i < j; i += 1) current.push(lines[i]!)
      current.push(dedent(line, base + 2))
    } else break
    i = j + 1
  }
  return { items, end: i }
}
