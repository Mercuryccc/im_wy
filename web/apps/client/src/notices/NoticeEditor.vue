<script setup lang="ts">
/**
 * 公告正文的编辑框（原型 NoticeCompose）：加粗、斜体、下划线、两种列表、链接，可以粘贴 Word 内容。
 *
 * 用浏览器自带的可编辑区域，没有引入编辑器依赖。进来的内容（草稿、粘贴、拖入）和交出去的内容都按
 * 正文白名单整理（body.ts），界面上看到的就是发布后的样子。图片不在白名单里，请作为附件添加。
 */
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { toast } from '../im/notify'
import { cleanHtml, draftToHtml, draftTracker, escapeText, hasText, nodesToHtml, safeHref, textToHtml, type Drafted, type Picked } from './body'
import './body.css'

const model = defineModel<string>({ required: true })
defineProps<{ placeholder: string }>()
const emit = defineEmits<{
  /** 选中的文字变了；焦点到了别处时不变。 */
  pick: [picked: Picked | undefined]
  /** 正文里 AI 起草的部分是哪一稿；没有时不传。 */
  drafted: [draft: Drafted | undefined]
}>()

const box = ref<HTMLElement>()
const empty = ref(!hasText(model.value))
const on = ref<Record<string, boolean>>({})
const linking = ref(false)
const url = ref('')
const urlInput = ref<HTMLInputElement>()
let saved: Range | undefined
/** 光标最后在哪：点右边的“AI 起草”时焦点已经不在这里。 */
let caret: Range | undefined
const tracker = draftTracker()
/** 刚算出来的正文。 */
let shown = ''
/**
 * 润色分几条命令换掉时的中间几步，连同前后各是什么：撤销、重做不停在这里，不然文字回来了、格式还没回来。
 * 只看正文不够：中间一步常常和加粗、加链接以前一模一样，真的退到那里时不能再多退一步。
 * undone 是已经撤掉的：这时再有新的改动，浏览器就重做不了它们了，跟着删掉。
 */
let midway: { before: string; at: string; after: string; undone?: boolean }[] = []
/** 放起草内容时直接加的空段落，撤销不会去掉，比对时不算。 */
const steady = (html: string) => html.replace(/<p>(<br>)?<\/p>/g, '')
/** 正在放进来的一稿；into 是放进原来的哪个框，没有就是新的一框。 */
let placing: { source: string; into?: HTMLElement; before: HTMLElement[] } | undefined

const FORMATS = [
  { cmd: 'bold', label: '加粗', key: 'Ctrl+B', tag: 'b', text: 'B' },
  { cmd: 'italic', label: '斜体', key: 'Ctrl+I', tag: 'i', text: 'I' },
  { cmd: 'underline', label: '下划线', key: 'Ctrl+U', tag: 'u', text: 'U' },
] as const
const LISTS = [
  { cmd: 'insertUnorderedList', label: '项目符号列表', icon: 'list-ul' },
  { cmd: 'insertOrderedList', label: '编号列表', icon: 'list-ol' },
] as const

/** 上一次输入的种类，和输入后光标在哪：同一处连续按退格（或 Delete）才是一步撤销。 */
let lastInput = ''
let typedAt: { node: Node | null; offset: number } | undefined

/** 接下来的改动另算一步撤销。 */
function nextStep(): void {
  lastInput = ''
  for (const at of draftBoxes()) tracker.moved(at)
}

function run(cmd: string, value?: string): void {
  box.value?.focus()
  nextStep()
  document.execCommand(cmd, false, value)
  changed()
}

function changed(e?: Event): void {
  if (!box.value) return
  const sel = document.getSelection()
  typedAt = sel ? { node: sel.anchorNode, offset: sel.anchorOffset } : undefined
  const boxes = draftBoxes()
  const target = placing && (placing.into ?? boxes.find((b) => !placing!.before.includes(b)))
  let drafted: Drafted | undefined
  for (const at of boxes) {
    const inner = nodesToHtml(at.childNodes)
    const one = at === target ? tracker.put(inner, placing!.source, at) : tracker.see(inner, at)
    at.classList.toggle('aiins', !!one)
    drafted = one ?? drafted
  }
  // 改完马上读 model 还是改之前的，要用刚算出来的判断
  const was = steady(shown)
  const html = shown = contentOf(box.value)
  model.value = html
  empty.value = !hasText(html) && !box.value.querySelector('li, table, hr')
  emit('drafted', drafted)
  const type = (e as InputEvent | undefined)?.inputType
  if (type?.startsWith('history')) {
    nextStep()
    const back = type === 'historyUndo'
    const passing = midway.filter((m) => m.at === steady(html) && (back ? m.after : m.before) === was && !m.undone === back).at(back ? -1 : 0)
    if (passing) {
      passing.undone = back
      // 等浏览器做完这一步再接着走
      setTimeout(() => box.value && shown === html && document.execCommand(back ? 'undo' : 'redo'))
    }
  } else if (steady(html) !== was) midway = midway.filter((m) => !m.undone)
  refreshState()
}

function contentOf(root: HTMLElement): string {
  const nodes = Array.from(root.childNodes)
  // 起草内容后面留给接着写的空段落，没写就不算进正文
  if (draftBoxes().includes(nodes.at(-2) as HTMLElement) && isBlank(nodes.at(-1)!)) nodes.pop()
  return nodesToHtml(nodes)
}

/** 放起草内容的框；data-ai 一直在，底色（.aiins）只在里面还是起草内容时有。留着前一稿另外插入时不止一个，换稿换最后一个。 */
const draftBoxes = () => Array.from(box.value?.querySelectorAll<HTMLElement>('[data-ai]') ?? [])
const draftBox = () => draftBoxes().filter((b) => b.classList.contains('aiins')).at(-1) ?? draftBoxes().at(-1)
const isBlank = (node: Node) => node.nodeName === 'P' && !node.textContent

function blankLine(): HTMLElement {
  const p = document.createElement('p')
  p.append(document.createElement('br'))
  return p
}

/** 工具栏跟着光标显示当前格式。 */
function refreshState(): void {
  const sel = document.getSelection()
  if (!sel?.isCollapsed || sel.anchorNode !== typedAt?.node || sel.anchorOffset !== typedAt.offset) nextStep()
  if (!box.value || !sel?.anchorNode || !box.value.contains(sel.anchorNode)) return
  caret = sel.getRangeAt(0).cloneRange()
  const text = sel.toString().trim()
  const range = text && box.value.contains(caret.commonAncestorContainer) ? tighten(caret) : undefined
  emit('pick', range && { text, range, raw: range.toString(), styled: styled(range) })
  const state = Object.fromEntries([...FORMATS, ...LISTS].map((f) => [f.cmd, document.queryCommandState(f.cmd)]))
  // 链接自带的下划线不算
  const at = sel.anchorNode instanceof Element ? sel.anchorNode : sel.anchorNode.parentElement
  if (at?.closest('a') && !at.closest('u')) state.underline = false
  on.value = state
}

/** 去掉两头的空白和段落边界：三击选中整段时带着下一段的开头，直接换掉两段会连在一起。 */
function tighten(range: Range): Range | undefined {
  const root = range.commonAncestorContainer
  const walker = document.createTreeWalker(root.nodeType === 3 ? root.parentNode! : root, NodeFilter.SHOW_TEXT)
  let out: Range | undefined
  while (walker.nextNode()) {
    const node = walker.currentNode as Text
    if (!range.intersectsNode(node)) continue
    const from = node === range.startContainer ? range.startOffset : 0
    const part = node.data.slice(from, node === range.endContainer ? range.endOffset : undefined)
    if (!part.trim()) continue
    if (!out) {
      out = document.createRange()
      out.setStart(node, from + part.length - part.trimStart().length)
    }
    out.setEnd(node, from + part.trimEnd().length)
  }
  return out
}

const MARKS = 'b, strong, i, em, u, s'
const INLINE = `${MARKS}, a`
/** 只在一个列表项、标题、单元格里，或在同一个列表里选几项时不算：替换后还在。 */
const BLOCK = 'ul, ol, h2, h3, h4, blockquote, table, tr, th, td, hr'

const elementOf = (node: Node) => (node instanceof Element ? node : node.parentElement)

function styled(range: Range): boolean {
  return !!range.cloneContents().querySelector(`${INLINE}, ${BLOCK}`) || !!elementOf(range.commonAncestorContainer)?.closest(INLINE)
}

/** 放进 AI 起草的内容：已经有一稿时换掉它，没有时放在光标所在那一段的后面；apart 是留着前一稿，放在它后面。 */
function insertDraft(text: string, apart = false): void {
  if (!box.value) return
  box.value.focus()
  place(text, apart)
  // 光标放到底色外面，接着写的字是自己的
  const mine = draftBox()
  if (!mine) return
  if (!mine.nextSibling) mine.after(blankLine())
  const range = document.createRange()
  range.setStart(mine.nextSibling!, 0)
  select(range)
  mine.scrollIntoView({ block: 'nearest' })
}

function place(source: string, apart: boolean): void {
  if (!box.value) return
  const html = draftToHtml(source)
  // 只算最后放进去的这一步：前面退出列表时，框里还是前一稿
  const put = (value: string, into?: HTMLElement) => {
    placing = { source, into, before: draftBoxes() }
    run('insertHTML', value)
    placing = undefined
  }
  const range = document.createRange()
  const old = draftBox()
  if (old && !apart && (old.classList.contains('aiins') || !old.textContent)) {
    range.selectNodeContents(old)
    select(range)
    // 开头是列表时先退出来，不然新的一稿会放进列表项里，或留下一个空的编号
    const head = document.createTreeWalker(old, NodeFilter.SHOW_TEXT).nextNode()?.parentElement ?? old.querySelector('li')
    if (head?.closest('li')) {
      document.execCommand('outdent')
      range.selectNodeContents(old)
      select(range)
    }
    return put(html, old)
  }
  let at: Node | null | undefined = apart ? old : caret && box.value.contains(caret.endContainer) ? caret.endContainer : box.value.lastChild
  while (at && at.parentNode !== box.value) at = at.parentNode
  let line = at ?? box.value.lastChild
  // 只有在空的段落里插入，才不会和前后的文字接成一段
  if (!line || !isBlank(line)) {
    const p = blankLine()
    box.value.insertBefore(p, line?.nextSibling ?? null)
    line = p
  }
  range.setStart(line, 0)
  select(range)
  put(`<div class="aiins" data-ai>${html}</div>`)
}

/** 用润色的结果换掉选中的那段；那段已经改过时不换，返回原因。 */
function replacePicked(target: Picked, text: string): string | undefined {
  if (!box.value?.contains(target.range.commonAncestorContainer) || target.range.toString() !== target.raw) return '这段文字已经改过，请重新选中再润色'
  box.value.focus()
  select(target.range)
  const next = text.trim().replace(/\s*\n\s*/g, '\n')
  const at = elementOf(target.range.commonAncestorContainer)
  const part = target.range.cloneContents()
  const has = (what: string) => !!part.querySelector(what) || !!at?.closest(what)
  // 直接打字会沿用开头那个字的加粗、链接，所以有格式的用 insertHTML。一条命令撤销一次就回到原样；
  // 跨着列表、小标题的，或列表里的链接，insertHTML 会放错地方，只好先去掉格式再打字
  if (!has(INLINE)) run('insertText', next)
  else if (!has(BLOCK)) run('insertHTML', textToHtml(next))
  else if (!next.includes('\n') && !part.querySelector(BLOCK) && !at?.closest('a')) run('insertHTML', escapeText(next))
  else {
    const steps = [steady(contentOf(box.value))]
    const [linked, marked] = [has('a'), has(MARKS)]
    const step = (cmd: string, value?: string) => {
      run(cmd, value)
      if (steady(shown) !== steps.at(-1)) steps.push(steady(shown))
    }
    if (linked) step('unlink')
    if (marked) step('removeFormat')
    step('insertText', next)
    for (let i = 1; i < steps.length - 1; i++) midway.push({ before: steps[i - 1]!, at: steps[i]!, after: steps[i + 1]! })
  }
  // 重设一次选区，收住这一步：不然浏览器把接着打的字也并进来，撤销时一起退掉
  const sel = document.getSelection()
  if (sel?.rangeCount) select(sel.getRangeAt(0).cloneRange())
  return undefined
}

/** 要打字、粘贴了，选区盖住了框里的全部文字：和先删光再写一样，新写的是自己的。 */
function leaveDraft(): void {
  const sel = document.getSelection()
  const range = sel?.rangeCount ? sel.getRangeAt(0) : undefined
  if (!range || range.collapsed) return
  for (const at of draftBoxes()) {
    if (!range.intersectsNode(at)) continue
    const [head, tail] = [document.createRange(), document.createRange()]
    head.selectNodeContents(at)
    tail.selectNodeContents(at)
    if (range.compareBoundaryPoints(Range.START_TO_START, head) > 0) head.setEnd(range.startContainer, range.startOffset)
    else head.collapse(true)
    if (range.compareBoundaryPoints(Range.END_TO_END, tail) < 0) tail.setStart(range.endContainer, range.endOffset)
    else tail.collapse(false)
    if (!`${head}${tail}`.trim()) tracker.see('', at)
  }
}

function beforeInput(e: Event): void {
  const type = (e as InputEvent).inputType
  // Ctrl+退格每按一次都另算一步，光标又没有换
  if (type !== lastInput || !/^deleteContent(Backward|Forward)$/.test(type)) nextStep()
  lastInput = type
  if (type.startsWith('insert')) leaveDraft()
}

function insert(data: DataTransfer | null): void {
  if (!data) return
  const html = data.getData('text/html')
  const text = data.getData('text/plain')
  const clean = html ? cleanHtml(html) : ''
  const put = hasText(clean) ? clean : text ? textToHtml(text) : ''
  if (put) {
    leaveDraft()
    run('insertHTML', put)
  } else if (data.files.length) toast('正文里不能放图片和文件，请用下面的“添加附件”', 'warn', 4000)
}

function onDrop(e: DragEvent): void {
  const range = document.caretRangeFromPoint?.(e.clientX, e.clientY)
  if (range) select(range)
  insert(e.dataTransfer)
}

function select(range: Range): void {
  const sel = document.getSelection()
  sel?.removeAllRanges()
  sel?.addRange(range)
}

/** 填链接地址时焦点离开了编辑框，先记下选中的位置。 */
function startLink(): void {
  const sel = document.getSelection()
  if (!box.value) return
  if (!sel?.rangeCount || !box.value.contains(sel.anchorNode)) box.value.focus()
  saved = document.getSelection()?.rangeCount ? document.getSelection()!.getRangeAt(0).cloneRange() : undefined
  const node = saved?.startContainer
  const current = (node instanceof Element ? node : node?.parentElement)?.closest('a')
  url.value = current?.getAttribute('href') ?? ''
  linking.value = true
  void nextTick(() => urlInput.value?.focus())
}

function applyLink(): void {
  const text = url.value.trim()
  const href = safeHref(/^[a-z][a-z0-9+.-]*:/i.test(text) ? text : `http://${text}`)
  if (!text || !href) {
    toast('链接要以 http:// 或 https:// 开头', 'warn')
    return
  }
  linking.value = false
  box.value?.focus()
  if (saved) select(saved)
  if (saved && !saved.collapsed) run('createLink', href)
  else {
    const a = document.createElement('a')
    a.href = href
    a.textContent = text
    run('insertHTML', nodesToHtml([a]))
  }
}

function cancelLink(): void {
  linking.value = false
  box.value?.focus()
  if (saved) select(saved)
}

onMounted(() => {
  if (box.value) box.value.innerHTML = model.value ? cleanHtml(model.value) : '<p><br></p>'
  document.execCommand('defaultParagraphSeparator', false, 'p')
  document.execCommand('styleWithCSS', false, 'false')
  document.addEventListener('selectionchange', refreshState)
})
onBeforeUnmount(() => {
  document.removeEventListener('selectionchange', refreshState)
  emit('pick', undefined)
  emit('drafted', undefined)
})
defineExpose({ insertDraft, replacePicked })
</script>

<template>
  <div class="edw">
    <div
      class="tbr"
      role="toolbar"
      aria-label="正文格式"
    >
      <button
        v-for="f in FORMATS"
        :key="f.cmd"
        type="button"
        class="ib sm tb"
        :aria-label="f.label"
        :aria-pressed="!!on[f.cmd]"
        :title="`${f.label}（${f.key}）`"
        @mousedown.prevent
        @click="run(f.cmd)"
      >
        <component
          :is="f.tag"
          class="gl"
        >
          {{ f.text }}
        </component>
      </button>
      <span
        class="tsep"
        aria-hidden="true"
      />
      <button
        v-for="f in LISTS"
        :key="f.cmd"
        type="button"
        class="ib sm tb"
        :aria-label="f.label"
        :aria-pressed="!!on[f.cmd]"
        :title="f.label"
        @mousedown.prevent
        @click="run(f.cmd)"
      >
        <ImIcon
          :name="f.icon"
          :size="16"
        />
      </button>
      <span
        class="tsep"
        aria-hidden="true"
      />
      <button
        type="button"
        class="ib sm tb"
        aria-label="插入链接"
        title="插入链接"
        :aria-expanded="linking"
        @mousedown.prevent
        @click="linking ? cancelLink() : startLink()"
      >
        <ImIcon
          name="link"
          :size="16"
        />
      </button>
      <span class="fill" />
      <span class="tbh"><ImIcon
        name="info"
        :size="14"
      />支持粘贴 Word 内容</span>
    </div>
    <form
      v-if="linking"
      class="lkb"
      @submit.prevent="applyLink"
    >
      <input
        ref="urlInput"
        v-model="url"
        class="ipt ipt-sm"
        type="text"
        aria-label="链接地址"
        placeholder="http:// 或 https:// 开头的地址"
        @keydown.esc.stop="cancelLink"
      >
      <button
        type="submit"
        class="btn"
      >
        插入
      </button>
      <button
        type="button"
        class="btn btn-t"
        @click="cancelLink"
      >
        取消
      </button>
    </form>
    <div class="edb">
      <p
        v-if="empty"
        class="ph"
        aria-hidden="true"
      >
        {{ placeholder }}
      </p>
      <!-- 内容由浏览器维护，不在模板里写子节点 -->
      <div
        ref="box"
        class="ed abody"
        contenteditable="true"
        role="textbox"
        aria-multiline="true"
        aria-label="正文"
        spellcheck="false"
        @beforeinput="beforeInput"
        @input="changed"
        @paste.prevent="insert($event.clipboardData)"
        @drop.prevent="onDrop"
        @click.prevent
      />
    </div>
  </div>
</template>

<style scoped>
.edw {
  flex: 1;
  min-height: 0;
  border: 1px solid var(--fld-ln);
  border-radius: var(--r-ctl);
  background: var(--fld);
  box-shadow: var(--btn-sh);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.edw:focus-within {
  border-color: var(--link);
  box-shadow: var(--focus);
}
.tbr {
  flex: 0 0 44px;
  padding: 0 12px 0 8px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 2px;
}
.tb {
  width: 32px;
  height: 32px;
}
.tb[aria-pressed='true'],
.tb[aria-expanded='true'] {
  background: var(--bl-bg);
  color: var(--link);
}
.gl {
  font-size: 15px;
  line-height: 1;
  color: inherit;
}
b.gl {
  font-weight: 700;
}
i.gl,
u.gl {
  font-weight: 500;
}
.fill {
  flex: 1;
}
.tsep {
  flex: none;
  width: 1px;
  height: 18px;
  margin: 0 6px;
  background: var(--hl);
}
.tbh {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.lkb {
  flex: none;
  padding: 8px 12px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  gap: 8px;
}
.lkb .ipt {
  flex: 1;
}
.edb {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.ed {
  min-height: 100%;
  padding: 20px 24px;
  outline: none;
}
.ph {
  position: absolute;
  inset: 20px 24px auto;
  margin: 0;
  font-size: 15px;
  line-height: 28px;
  color: var(--ink3);
  pointer-events: none;
}
</style>
