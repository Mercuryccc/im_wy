<script setup lang="ts">
/** 预览页右侧的“问这份文件”（原型 FilePreview 的 .ask）：只就这份文件回答，点出处跳到那一页。 */
import { computed, nextTick, ref, watch } from 'vue'
import { aiModelSource } from '@im/core'
import type { AISource } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import ImMarkdown from '../components/ImMarkdown'
import { openLink } from '../files/links'
import { aiProblem, aiStatus, mayUsePublic, PUBLIC_NOTE, useAiStatus } from '../im/ai'
import { toast } from '../im/notify'
import { prefs } from '../im/prefs'
import { jump } from '../preview/state'
import { QUESTION_MAX, useFileAsk } from './file-ask'

const props = defineProps<{ fileId: number }>()
const emit = defineEmits<{ close: [] }>()

useAiStatus(false)
const { ask, again, stop, busy, answers } = useFileAsk(props.fileId)

const text = ref('')
const ta = ref<HTMLTextAreaElement>()
const body = ref<HTMLElement>()
/** 正在看哪个回答的哪个出处。 */
const at = ref('')

const problem = computed(() => aiProblem('kb'))
const source = computed(() => {
  const model = aiStatus.value?.features.find((f) => f.feature === 'kb')?.model
  return model && aiModelSource(model)
})

/** 有出处但都没有页码（纯文本文件）：不写能跳到对应页。 */
const jumps = computed(() => {
  const all = answers.value.flatMap((a) => a.sources)
  return !all.length || all.some((s) => s.page)
})

function send(): void {
  if (!ask(text.value)) return
  text.value = ''
  ta.value?.focus() // 点的“发送”会消失，接着问不用再点输入框
}

function onKeydown(e: KeyboardEvent): void {
  if (e.isComposing || e.keyCode === 229 || e.key !== 'Enter' || e.shiftKey) return
  const ctrl = e.ctrlKey || e.metaKey
  if (prefs.sendKey === 'enter' ? ctrl || e.altKey : !ctrl) return
  e.preventDefault()
  send()
}

function onPaste(e: ClipboardEvent): void {
  const el = ta.value!
  const pasted = e.clipboardData?.getData('text/plain') ?? ''
  if (text.value.length - (el.selectionEnd - el.selectionStart) + pasted.length > QUESTION_MAX) toast(`最多 ${QUESTION_MAX} 字，超出的没有粘贴进来`, 'warn')
}

function go(key: number, s: AISource | undefined): void {
  if (!s?.page) return
  at.value = `${key}-${s.no}`
  jump.value = { page: s.page }
}

watch(text, () =>
  nextTick(() => {
    const el = ta.value
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 110)}px`
  }),
)

// 新问的滚到能看见；往上翻了就不再跟着往下滚，回到底部再跟
let bottom = true
let top = 0
function readScroll(el: HTMLElement): void {
  if (el.scrollTop === top) return // 位置没变：不能因为离底部近，就把“往上翻了”改回去
  const [up, rest] = [el.scrollTop < top, el.scrollHeight - el.scrollTop - el.clientHeight]
  top = el.scrollTop
  if (up && rest > 1) bottom = false // 内容变矮时浏览器自己往上收，仍在最底部
  else if (rest < 40) bottom = true
}
watch(answers, (now, was) => {
  void nextTick(() => {
    const el = body.value
    if (!el) return
    readScroll(el) // 刚翻动、滚动事件还没来的也算
    if (now.length > was.length) bottom = true
    if (!bottom) return
    el.scrollTop = el.scrollHeight
    top = el.scrollTop
  })
})
</script>

<template>
  <aside
    class="info ask"
    aria-label="问这份文件"
  >
    <div class="inh">
      <span
        class="aic"
        aria-hidden="true"
      ><ImIcon
        name="spark"
        :size="14"
      /></span>
      <h2>问这份文件</h2>
      <span
        v-if="source"
        class="tg am ell"
        :title="source"
      >{{ source }}</span>
      <button
        type="button"
        class="ib"
        aria-label="收起问这份文件"
        title="收起"
        @click="emit('close')"
      >
        <ImIcon
          name="collapse"
          :size="20"
        />
      </button>
    </div>
    <div
      ref="body"
      class="ibody"
      @scroll.passive="readScroll($event.currentTarget as HTMLElement)"
    >
      <p
        v-if="!answers.length"
        class="cap"
      >
        问答只在这里显示，收起或关闭预览后不保留。
      </p>
      <template
        v-for="a in answers"
        :key="a.key"
      >
        <div class="q">
          {{ a.question }}
        </div>
        <section
          class="aib ans"
          aria-label="AI 回答"
          :aria-busy="!!a.status"
        >
          <div class="aibh">
            <span
              class="aic"
              aria-hidden="true"
            ><ImIcon
              name="spark"
              :size="14"
            /></span><strong>AI 助手</strong>
          </div>
          <ImMarkdown
            v-if="a.text"
            :text="a.text"
            :cites="a.sources.filter((s) => s.page).map((s) => s.no)"
            @open="openLink"
            @cite="(no) => go(a.key, a.sources.find((s) => s.no === no))"
          />
          <div
            v-if="a.sources.length"
            class="cts"
          >
            <template
              v-for="s in a.sources"
              :key="s.no"
            >
              <button
                v-if="s.page"
                type="button"
                class="btn btn-sm cite"
                :aria-pressed="at === `${a.key}-${s.no}`"
                :title="s.snippet"
                @click="go(a.key, s)"
              >
                <span class="cno num">{{ s.no }}</span><span class="num">第 {{ s.page }} 页</span>
              </button>
              <span
                v-else
                class="cap"
                :title="s.snippet"
              ><span class="cno num">{{ s.no }}</span> 没有页码</span>
            </template>
          </div>
          <p
            v-if="a.problem"
            class="cap tx-bad"
            role="status"
          >
            {{ a.problem }}
          </p>
          <p
            v-else-if="a.status"
            class="cap"
            role="status"
          >
            {{ a.status }}
          </p>
          <span
            v-if="a.text"
            class="cap num"
          >{{ a.caption }}</span>
          <button
            v-if="a.status"
            type="button"
            class="btn btn-sm op"
            @click="stop(a.key)"
          >
            停止生成
          </button>
          <button
            v-else-if="a.retry && !busy && !problem"
            type="button"
            class="btn btn-sm op"
            @click="again(a.key)"
          >
            再问一次
          </button>
        </section>
      </template>
    </div>
    <div class="askf">
      <p
        v-if="problem"
        class="cap"
        role="status"
      >
        {{ problem }}
      </p>
      <template v-else>
        <div class="cbox">
          <label
            class="sr"
            for="file-ask"
          >就这份文件提问</label>
          <textarea
            id="file-ask"
            ref="ta"
            v-model="text"
            rows="1"
            placeholder="就这份文件提问"
            :maxlength="QUESTION_MAX"
            @keydown="onKeydown"
            @paste="onPaste"
          />
          <button
            v-if="!busy"
            type="button"
            class="btn btn-p btn-sm"
            :disabled="!text.trim()"
            @click="send"
          >
            发送
          </button>
          <span
            v-else
            class="cap sd"
          >答完再问下一个</span>
        </div>
        <p class="cap">
          只回答这份文件里的内容{{ jumps ? '，点出处可跳到对应页' : '' }}。<template v-if="mayUsePublic('kb')">
            {{ PUBLIC_NOTE }}。
          </template>
        </p>
      </template>
    </div>
  </aside>
</template>

<style scoped>
.ask {
  flex-basis: 360px;
}
.inh {
  gap: 12px;
  justify-content: flex-start;
}
.inh h2 {
  flex: 1;
  white-space: nowrap;
}
.inh .tg {
  flex: 0 1 auto;
  display: block;
  line-height: 18px;
}
.ibody {
  gap: 16px;
  overflow-y: auto;
}
.q {
  flex: none;
  align-self: flex-end;
  max-width: 280px;
  padding: 8px 14px;
  border-radius: var(--r-bub) 6px var(--r-bub) var(--r-bub);
  background: var(--me);
  color: var(--on-me);
  font-size: 13px;
  line-height: 20px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.ans {
  flex: none;
}
.ans .aibh {
  min-height: 24px;
}
.cts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.cite[aria-pressed='true'] {
  background: var(--am-tile);
  color: var(--am-tx);
  font-weight: 500;
}
.cap {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cap.tx-bad {
  color: var(--bad-tx);
}
.op {
  align-self: flex-start;
}
.askf {
  flex: none;
  padding: 0 16px 16px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.cbox {
  padding: 10px 8px 8px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  box-shadow: var(--cbox-sh);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.cbox > :not(textarea, .sr) {
  align-self: flex-end;
}
.sd {
  padding: 5px 8px;
}
textarea {
  height: 22px;
  padding: 0;
  border: 0;
  resize: none;
  background: none;
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
  outline: none;
  overflow-y: auto;
}
textarea::placeholder {
  color: var(--ink3);
}
</style>
