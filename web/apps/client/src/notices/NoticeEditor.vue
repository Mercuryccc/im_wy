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
import { cleanHtml, draftToHtml, draftTracker, hasText, nodesToHtml, safeHref, textToHtml, type Drafted, type Picked } from './body'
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
/** 正在放进来的一稿。 */
let placing: string | undefined

const FORMATS = [
  { cmd: 'bold', label: '加粗', key: 'Ctrl+B', tag: 'b', text: 'B' },
  { cmd: 'italic', label: '斜体', key: 'Ctrl+I', tag: 'i', text: 'I' },
  { cmd: 'underline', label: '下划线', key: 'Ctrl+U', tag: 'u', text: 'U' },
] as const
const LISTS = [
  { cmd: 'insertUnorderedList', label: '项目符号列表', icon: 'list-ul' },
  { cmd: 'insertOrderedList', label: '编号列表', icon: 'list-ol' },
] as const

function run(cmd: string, value?: string): void {
  box.value?.focus()
  document.execCommand(cmd, false, value)
  changed()
}

function changed(): void {
  if (!box.value) return
  const at = draftBox()
  const inner = at && nodesToHtml(at.childNodes)
  const drafted = placing === undefined ? tracker.see(inner) : tracker.put(inner ?? '', placing)
  at?.classList.toggle('aiins', !!drafted)
  const nodes = Array.from(box.value.childNodes)
  // 起草内容后面留给接着写的空段落，没写就不算进正文
  if (at && nodes.at(-2) === at && isBlank(nodes.at(-1)!)) nodes.pop()
  model.value = nodesToHtml(nodes)
  empty.value = !hasText(model.value) && !box.value.querySelector('li, table, hr')
  emit('drafted', drafted)
  refreshState()
}

/** 放起草内容的框；data-ai 一直在，底色（.aiins）只在里面还是起草内容时有。 */
const draftBox = () => box.value?.querySelector<HTMLElement>('[data-ai]') ?? undefined
const isBlank = (node: Node) => node.nodeName === 'P' && !node.textContent

function blankLine(): HTMLElement {
  const p = document.createElement('p')
  p.append(document.createElement('br'))
  return p
}

/** 工具栏跟着光标显示当前格式。 */
function refreshState(): void {
  const sel = document.getSelection()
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

const INLINE = 'b, strong, i, em, u, s, a'
/** 只在一个列表项、标题、单元格里，或在同一个列表里选几项时不算：替换后还在。 */
const BLOCK = 'ul, ol, h2, h3, h4, blockquote, table, tr, th, td, hr'

function styled(range: Range): boolean {
  const at = range.commonAncestorContainer
  return !!range.cloneContents().querySelector(`${INLINE}, ${BLOCK}`) || !!(at instanceof Element ? at : at.parentElement)?.closest(INLINE)
}

/** 放进 AI 起草的内容：已经有一稿时换掉它，没有时放在光标所在那一段的后面；apart 是留着前一稿，放在它后面。 */
function insertDraft(text: string, apart = false): void {
  if (!box.value) return
  box.value.focus()
  placing = text
  place(draftToHtml(text), apart)
  placing = undefined
  // 光标放到底色外面，接着写的字是自己的
  const mine = draftBox()
  if (!mine) return
  if (!mine.nextSibling) mine.after(blankLine())
  const range = document.createRange()
  range.setStart(mine.nextSibling!, 0)
  select(range)
  mine.scrollIntoView({ block: 'nearest' })
}

function place(html: string, apart: boolean): void {
  if (!box.value) return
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
    return run('insertHTML', html)
  }
  old?.removeAttribute('data-ai')
  old?.classList.remove('aiins')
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
  run('insertHTML', `<div class="aiins" data-ai>${html}</div>`)
}

/** 用润色的结果换掉选中的那段；那段已经改过时不换，返回原因。 */
function replacePicked(target: Picked, text: string): string | undefined {
  if (!box.value?.contains(target.range.commonAncestorContainer) || target.range.toString() !== target.raw) return '这段文字已经改过，请重新选中再润色'
  box.value.focus()
  select(target.range)
  // 直接打字会沿用开头那个字的加粗、链接，先去掉
  if (target.styled) for (const cmd of ['unlink', 'removeFormat']) run(cmd)
  run('insertText', text.replace(/\s*\n\s*/g, '\n'))
  return undefined
}

function insert(data: DataTransfer | null): void {
  if (!data) return
  const html = data.getData('text/html')
  const text = data.getData('text/plain')
  const clean = html ? cleanHtml(html) : ''
  if (hasText(clean)) run('insertHTML', clean)
  else if (text) run('insertHTML', textToHtml(text))
  else if (data.files.length) toast('正文里不能放图片和文件，请用下面的“添加附件”', 'warn', 4000)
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
