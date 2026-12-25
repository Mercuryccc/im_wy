<script setup lang="ts">
/** 公网敏感词表：内置的只能看，补充的一行一个，写在一行里的自动分开；保存时整份替换。 */
import type { AISensitiveWords } from '@im/protocol'
import { computed, ref, shallowRef } from 'vue'
import { getWords, putWords } from '../../api/ai'
import { fieldErrors } from '../../api/http'
import { changedByOthers } from '../../api/merge'
import { confirmDanger, failResult, okResult } from '../../components/common'
import { shortTime } from '../../format'
import EditDialog from './EditDialog.vue'
import { WORDS_MAX, mergeWords, splitWords, without, wordsProblem } from './public'

/** 刚取到的、刚保存的词表：取消了也给卡片，免得两处不一样。 */
const emit = defineEmits<{ latest: [words: AISensitiveWords] }>()

const REASONS = { too_many: `最多 ${WORDS_MAX} 个`, too_long: '有的词太长', empty: '有一行只有看不见的字符，请删掉', public_enabled: '公网大模型开着，不能清空词表；要清空先关闭公网' }
const dialog = ref<{ show: () => Promise<void> }>()
const base = shallowRef<AISensitiveWords>()
const text = ref('')
const error = ref('')
const mine = computed(() => splitWords(text.value))
defineExpose({ show: () => dialog.value?.show() })

function fill(latest: AISensitiveWords, custom = latest.custom): void {
  base.value = latest
  text.value = custom.join('\n')
  error.value = ''
  emit('latest', latest)
}

/** 删掉的词以后就不拦了，先确认；确认框开着时别人改过，换成最新的再核对。 */
async function confirmed(removed: string[], latest: AISensitiveWords): Promise<boolean> {
  if (!removed.length) return true
  const some = removed.slice(0, 5).map((w) => `“${w}”`).join('')
  const asked = confirmDanger(`删除 ${removed.length} 个敏感词？`, {
    title: '修改公网敏感词',
    detail: [removed.length > 5 ? `${some}等` : some, '保存以后，含有这些词的内容可以发往公网模型；公网大模型开着时马上生效。'],
    confirmText: '保存',
  })
  if (!(await asked)) return false
  const now = await getWords()
  if (now.updated_at === latest.updated_at) return true
  fill(now, mergeWords(base.value!.custom, mine.value, now.custom))
  failResult(changedByOthers('公网敏感词', { patch: {}, clash: [] }, String))
  return false
}

async function save(): Promise<boolean> {
  error.value = wordsProblem(mine.value)
  if (error.value) return false
  let latest = await getWords()
  const next = mergeWords(base.value!.custom, mine.value, latest.custom)
  const removed = without(latest.custom, next)
  if (removed.length || next.length > latest.custom.length) {
    // 只是分成了几个、改短了的，含有它的内容照样拦，不用确认
    if (!(await confirmed(removed.filter((w) => !next.some((n) => w.includes(n))), latest))) return false
    latest = await putWords(next)
    okResult(`公网敏感词已保存，补充的有 ${latest.custom.length} 个`)
  }
  emit('latest', latest)
  return true
}
function fail(e: unknown): void {
  error.value = fieldErrors(e, REASONS).custom ?? ''
  if (!error.value) failResult(e)
}
</script>

<template>
  <EditDialog
    ref="dialog"
    title="公网敏感词"
    :fetch="getWords"
    :fill="(latest) => fill(latest)"
    :save="save"
    :fail="fail"
  >
    <p>内容里有其中任何一个词，就不发往公网模型，改用内网平台的模型；没有内网模型时拒绝处理。不分大小写、全角半角。只管 AI，不拦聊天消息。</p>
    <h3>内置的词<small>{{ base?.builtin.length ? `${base.builtin.length} 个，不能改` : '由保密部门提供，现在是空的' }}</small></h3>
    <div
      v-if="base?.builtin.length"
      class="words"
    >
      <span
        v-for="w in base.builtin"
        :key="w"
      >{{ w }}</span>
    </div>
    <h3>补充的词<small>{{ mine.length }} 个，最多 {{ WORDS_MAX }} 个</small></h3>
    <p class="tip how">
      一行一个，用逗号、顿号、分号隔开的也会分成几个；“1,000”这样数字中间的逗号不分。词两边的引号会去掉。
    </p>
    <el-input
      v-model="text"
      type="textarea"
      :rows="10"
      resize="none"
      placeholder="每个不超过 32 个字"
      aria-label="补充的词"
    />
    <p
      v-if="error"
      class="bad"
      role="alert"
    >
      {{ error }}
    </p>
    <p class="tip">
      请在开启公网以前设好：后加的词，管不到以前按含有它的内容写好的 AI 回答。<template v-if="base?.updated_at">
        上次修改：{{ base.updated_by?.display_name }} {{ shortTime(base.updated_at) }}。
      </template>
    </p>
  </EditDialog>
</template>

<style scoped>
p { margin: 0; font-size: 13px; line-height: 20px; }
h3 { margin: 16px 0 8px; display: flex; align-items: baseline; gap: 8px; font-size: 14px; line-height: 22px; font-weight: 500; color: var(--ink); }
small, .tip { font-size: 12px; line-height: 18px; font-weight: 400; color: var(--ink3); }
.words { max-height: 96px; overflow: auto; display: flex; flex-wrap: wrap; gap: 6px; }
.words span { padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 12px; line-height: 20px; }
.bad { margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--bad-tx); }
.tip { margin-top: 8px; }
.how { margin: 0 0 8px; }
</style>
