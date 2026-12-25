<script setup lang="ts">
/**
 * 配额（原型 AdminAIModels 右下）：每人每日 token 上限、超出并发时怎么办、对话带多少轮上下文。
 * AI 设置整份替换：保存前和最新的逐项合并，出网代理用最新的（见 api/merge.ts）。
 */
import type { AISettings, AISettingsUpdateRequest } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { getSettings, putSettings } from '../../api/ai'
import { reasonOf } from '../../api/http'
import { changedByOthers, merge, type Merged } from '../../api/merge'
import { AdminCard, UnitInput, failResult, okResult } from '../../components/common'
import { unsure } from './public'

/** 保存时取到的、保存以后的设置：里面的出网代理和总开关可能比公网卡片上的新。 */
const emit = defineEmits<{ latest: [settings: AISettings] }>()

type Quota = Pick<AISettings, 'daily_token_limit' | 'on_overload' | 'context_rounds'>
const NAMES: Record<keyof Quota, string> = { daily_token_limit: '每人每日 token 上限', on_overload: '超出并发时', context_rounds: '会话上下文保留' }
const OVERLOAD = [{ value: 'queue', label: '排队，并在界面显示排队位置' }, { value: 'fallback', label: '切换到备选模型' }]
const ROUNDS = [20, 10].map((n) => ({ value: n, label: `最近 ${n} 轮，更早的先摘要` }))

/** 打开（或上次保存）时的内容；form 是正在改的。 */
const base = ref<Quota>()
const form = ref<Quota>()
const loading = ref(false)
const dirty = computed(() => !!base.value && !!merge(base.value, form.value!, base.value).patch)
/** 清空的时候先是空的，不能保存；离开输入框时还原成现在生效的数，不能变成最小值（等于停用全单位的 AI）。 */
const lower = computed(() => !!form.value?.daily_token_limit && form.value.daily_token_limit < base.value!.daily_token_limit)

const quotaOf = ({ daily_token_limit, on_overload, context_rounds }: AISettings): Quota => ({ daily_token_limit, on_overload, context_rounds })
function show(latest: AISettings, next = quotaOf(latest)): void {
  base.value = quotaOf(latest)
  form.value = next
}

async function run(work: () => Promise<void>): Promise<void> {
  if (loading.value) return
  loading.value = true
  try {
    await work()
  } catch (e) {
    failResult(reasonOf(e, { out_of_range: '每人每日 token 上限要大于 0', invalid: '有的设置不符合要求，没有保存' }))
  } finally {
    loading.value = false
  }
}
const load = (): Promise<void> => run(async () => show(await getSettings()))
onMounted(load)

/** 没有收到结果时可能已经存好：重新取现在的设置，取不到返回 undefined。 */
async function put(req: AISettingsUpdateRequest): Promise<AISettings | undefined> {
  try {
    return await putSettings(req)
  } catch (e) {
    if (!unsure(e)) throw e
    return getSettings().catch(() => undefined)
  }
}
/** 自己改的（从 from 改成 mine）放到最新的设置上；两边改了同一项的换成最新的、说明一下，返回 undefined。 */
function onto(latest: AISettings, from: Quota, mine: Quota): Merged<Quota> | undefined {
  const merged = merge(from, mine, quotaOf(latest))
  show(latest, merged.next)
  emit('latest', latest)
  if (!merged.clash.length) return merged
  failResult(changedByOthers('配额', merged, (k) => NAMES[k]))
}

const save = (): Promise<void> => run(async () => {
  const latest = await getSettings()
  const mine = onto(latest, base.value!, form.value!)
  if (!mine) return
  const now = mine.patch ? await put({ ...mine.next, proxy_url: latest.proxy_url }) : latest
  if (!now) {
    base.value = form.value = undefined
    return void failResult('没有收到结果，配额可能已经保存，请重新加载后核对')
  }
  const left = onto(now, quotaOf(latest), mine.next)
  if (left?.patch) failResult('没有保存成功，你的修改还在，请再保存一次')
  else if (left) okResult('配额已保存')
})
</script>

<template>
  <AdminCard
    class="quota"
    title="配额"
    sub="上限用完后，当天不能再用 AI"
    padded
  >
    <div
      v-if="!form"
      v-loading="loading"
      class="empty"
    >
      <template v-if="!loading">
        配额没有取到
        <el-button @click="load">
          重新加载
        </el-button>
      </template>
    </div>
    <dl
      v-else
      :inert="loading || undefined"
    >
      <dt>{{ NAMES.daily_token_limit }}</dt>
      <dd>
        <UnitInput
          v-model="form.daily_token_limit"
          class="limit"
          :min="1"
          :max="Number.MAX_SAFE_INTEGER"
          :cleared="base!.daily_token_limit"
          unit="token"
          :label="NAMES.daily_token_limit"
        />
        <small :class="{ warn: lower }">{{ lower ? '保存后马上生效，今天已经用到新上限的人明天 0 点才能再用' : '提问和回答都算，每天 0 点清零' }}</small>
      </dd>
      <dt>{{ NAMES.on_overload }}</dt>
      <dd>
        <el-select
          v-model="form.on_overload"
          :aria-label="NAMES.on_overload"
        >
          <el-option
            v-for="o in OVERLOAD"
            :key="o.value"
            v-bind="o"
          />
        </el-select>
        <small v-if="form.on_overload === 'fallback'">备选也满了时仍然排队</small>
      </dd>
      <dt>{{ NAMES.context_rounds }}</dt>
      <dd>
        <el-select
          v-model="form.context_rounds"
          :aria-label="NAMES.context_rounds"
        >
          <el-option
            v-for="o in ROUNDS"
            :key="o.value"
            v-bind="o"
          />
        </el-select>
      </dd>
    </dl>
    <template
      v-if="form"
      #foot
    >
      <span class="fill" />
      <el-button
        type="primary"
        :loading="loading"
        :disabled="!dirty || !form.daily_token_limit"
        @click="save"
      >
        保存
      </el-button>
    </template>
  </AdminCard>
</template>

<style scoped>
dl { margin: 0; display: grid; grid-template-columns: 144px minmax(0, 1fr); gap: 12px 16px; font-size: 14px; }
dt { color: var(--ink2); font-size: 13px; line-height: 32px; }
dd { margin: 0; min-width: 0; }
.limit { width: 200px; }
small { display: block; margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
small.warn { color: var(--warn-tx); }
.fill { flex: 1; }
.empty { min-height: 160px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; color: var(--ink3); }
</style>
