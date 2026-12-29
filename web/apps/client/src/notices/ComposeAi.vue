<script setup lang="ts">
/**
 * 发布公告右侧的“AI 起草”（原型 NoticeCompose 的 .info.ai）：写要求让 AI 起草，或润色正文里选中的文字。
 * 点了“插入正文”“替换”才进正文，不会自动发布。窗口窄时平时收起，从标题栏打开，盖在发布设置上面。
 */
import { computed, ref } from 'vue'
import { aiModelSource } from '@im/core'
import { useWriting } from '../ai/writing'
import ImIcon from '../components/ImIcon.vue'
import { aiProblem, aiStatus, mayUsePublic, PUBLIC_NOTE, useAiStatus } from '../im/ai'
import type { Drafted, Picked } from './body'

const ASK_MAX = 500
const TEXT_MAX = 5000

const props = defineProps<{
  open: boolean
  /** 正文里选中的文字。 */
  picked?: Picked
  /** 正文里的起草内容是哪一稿；没有时不传。 */
  drafted?: Drafted
  /** 放进正文，换掉前一稿；apart 是留着前一稿，放在它后面。 */
  insert: (text: string, apart?: boolean) => void
  /** 换掉选中的那段；换不了时返回原因。 */
  replace: (target: Picked, text: string) => string | undefined
}>()
const emit = defineEmits<{ close: [] }>()

useAiStatus(false)
const { vm, run, again, stop, discard } = useWriting()

const ask = ref('')
/** 润色针对的那段；起草时没有。 */
const target = ref<Picked>()
/** 第几稿。 */
const count = ref(0)
const refused = ref<string>()

const inserted = computed(() => !target.value && !!vm.value?.ready && props.drafted?.source === vm.value.text)
/** 正文里的前一稿自己改过：换掉以前说明，也可以留着它另外插入。 */
const touched = computed(() => !target.value && !!vm.value?.ready && !inserted.value && !!props.drafted?.edited)

const problem = computed(() => aiProblem('writing'))
const source = computed(() => {
  const model = aiStatus.value?.features.find((f) => f.feature === 'writing')?.model
  return vm.value?.source ?? (model && aiModelSource(model))
})

function draft(): void {
  const instruction = ask.value.trim()
  if (!instruction) return
  if (!run({ scene: 'notice', action: 'draft', instruction })) return
  target.value = refused.value = undefined
  count.value += 1
}

function polish(): void {
  if (!props.picked) return
  if (!run({ scene: 'notice', action: 'polish', text: props.picked.text })) return
  target.value = props.picked
  refused.value = undefined
}

function redo(): void {
  if (!again()) return
  refused.value = undefined
  if (!target.value) count.value += 1
}

function use(): void {
  const text = vm.value!.text
  if (!target.value) {
    props.insert(text)
    return
  }
  refused.value = props.replace(target.value, text)
  if (!refused.value) discard()
}
</script>

<template>
  <aside
    v-if="aiStatus || problem"
    class="info ai"
    :class="{ open }"
    aria-label="AI 起草"
    @keydown.esc="emit('close')"
  >
    <div class="inh">
      <h2>
        <span class="aic"><ImIcon
          name="spark"
          :size="14"
        /></span>AI 起草<span
          v-if="source"
          class="tg am ell"
          :title="source"
        >{{ source }}</span>
      </h2>
      <button
        type="button"
        class="ib sm cls"
        aria-label="收起 AI 起草"
        @click="emit('close')"
      >
        <ImIcon
          name="close"
          :size="16"
        />
      </button>
    </div>
    <div class="ibody">
      <p
        v-if="problem"
        class="ain"
        role="status"
      >
        {{ problem }}
      </p>
      <template v-else>
        <div class="fld">
          <label
            class="fl"
            for="ai-q"
          >告诉 AI 要写什么</label>
          <textarea
            id="ai-q"
            v-model="ask"
            class="ipt ta"
            rows="4"
            :maxlength="ASK_MAX"
            placeholder="例如：列出假期值班要求，语气正式"
            @keydown.ctrl.enter.prevent="draft"
          />
          <button
            v-if="ask.trim()"
            type="button"
            class="btn btn-ai gen"
            @click="draft"
          >
            <ImIcon
              name="spark"
              :size="16"
            />生成
          </button>
        </div>
        <div class="fld">
          <span class="fl">润色正文</span>
          <p class="ain">
            <template v-if="!picked">
              在正文里选中文字后，可以让 AI 润色
            </template>
            <template v-else-if="picked.text.length > TEXT_MAX">
              选中了 {{ picked.text.length }} 字，一次最多润色 {{ TEXT_MAX }} 字
            </template>
            <span
              v-else
              class="pk"
            >已选中 {{ picked.text.length }} 字：{{ picked.text }}</span>
          </p>
          <button
            v-if="picked && picked.text.length <= TEXT_MAX"
            type="button"
            class="btn btn-ai gen"
            @mousedown.prevent
            @click="polish"
          >
            <ImIcon
              name="write-polish"
              :size="16"
            />润色选中的文字
          </button>
        </div>
      </template>
      <div
        v-if="vm"
        class="aib dr"
        aria-live="polite"
        :aria-busy="!!vm.status"
      >
        <div class="aibh">
          <strong>{{ target ? '润色结果' : '起草结果' }}</strong>
          <span
            v-if="!target"
            class="tg am num"
          >第 {{ count }} 稿</span>
          <span class="fx" />
          <span class="dis">由 AI 生成，仅供参考</span>
        </div>
        <p
          v-if="vm.text"
          class="dtx"
        >
          {{ vm.text }}
        </p>
        <p
          v-if="vm.status || vm.problem || refused || vm.stopped"
          class="dis"
          :class="{ 'tx-bad': vm.problem || refused }"
          role="status"
        >
          {{ refused ?? vm.problem ?? vm.status ?? '已停止生成，内容不完整' }}
        </p>
        <p
          v-if="vm.ready && target?.styled"
          class="dis"
        >
          替换后，这段文字原来的加粗、链接、列表、小标题等格式不保留
        </p>
        <p
          v-if="touched"
          class="dis"
          role="status"
        >
          正文里的前一稿你改过，替换会把你改的一起换掉
        </p>
        <div class="dra">
          <span
            v-if="inserted"
            class="dis"
          >已插入正文</span>
          <button
            v-if="touched"
            type="button"
            class="btn btn-sm"
            @mousedown.prevent
            @click="insert(vm.text, true)"
          >
            另外插入
          </button>
          <button
            v-if="vm.ready && !inserted"
            type="button"
            class="btn btn-sm"
            @mousedown.prevent
            @click="use"
          >
            <ImIcon
              name="check"
              :size="14"
            />{{ target ? '替换选中的文字' : drafted ? '替换为这一稿' : '插入正文' }}
          </button>
          <button
            v-if="vm.status"
            type="button"
            class="btn btn-sm"
            @click="stop"
          >
            停止生成
          </button>
          <button
            v-else-if="!problem"
            type="button"
            class="btn btn-sm"
            @click="redo"
          >
            <ImIcon
              name="refresh"
              :size="14"
            />重新生成
          </button>
          <span class="fx" />
          <button
            type="button"
            class="btn btn-sm btn-g"
            @click="discard"
          >
            {{ inserted ? '关闭' : '放弃' }}
          </button>
        </div>
      </div>
      <p class="ain">
        <ImIcon
          name="lock"
          :size="14"
        /><span>起草内容不会自动发布；插入正文后仍可修改。<template v-if="aiStatus">{{ mayUsePublic('writing') ? `${PUBLIC_NOTE}。` : '内容只发给单位内网的模型处理。' }}</template></span>
      </p>
    </div>
  </aside>
</template>

<style scoped>
.ai {
  flex-basis: 400px;
}
.inh h2 {
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}
.inh .aic,
.inh h2 {
  white-space: nowrap;
}
.cls {
  display: none;
}
.ibody {
  overflow-y: auto;
  padding: 20px;
  gap: 16px;
}
.ibody > * {
  flex: none;
}
.fld {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.fl {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink2);
}
.ta {
  min-height: 120px;
  font-size: 13px;
  line-height: 20px;
}
.gen {
  align-self: flex-end;
  min-width: 96px;
}
.dr {
  gap: 12px;
}
.dis {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--am-tx);
}
.dis.tx-bad {
  color: var(--bad-tx);
}
.dtx {
  margin: 0;
  font-size: 13px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.dra {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.dra .btn svg {
  color: var(--am);
}
.fx {
  flex: 1;
}
.ain {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ain svg {
  flex: none;
  margin-top: 2px;
}
.pk {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
  overflow-wrap: anywhere;
}
/* 放不下三栏：盖在发布设置上面，标题栏的按钮还点得到 */
@media (max-width: 1500px) {
  .info.ai {
    display: none;
    position: absolute;
    top: 65px;
    right: 0;
    bottom: 0;
    z-index: 5;
    width: 344px;
    box-shadow: var(--e3);
  }
  .info.ai.open {
    display: flex;
  }
  .cls {
    display: inline-flex;
  }
}
@media (max-width: 1100px) {
  .info.ai {
    top: 0;
  }
}
</style>
