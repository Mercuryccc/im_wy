<script setup lang="ts">
/**
 * 开启公网大模型总开关（原型“确认开启公网大模型”）：要填批准文号、勾选已知晓。
 * 能力路由里以前就开放了公网的，一开启马上生效，所以先列出来；点“确认开启”时再核对一次，变了就不提交。
 */
import { ApiError } from '@im/core'
import type { AIProvider, AIPublicEnableRequest, AIRoute, AISensitiveWords, AISettings } from '@im/protocol'
import { ref, shallowRef } from 'vue'
import { enablePublic, getSettings, getWords, listProviders, listRoutes } from '../../api/ai'
import { fieldErrors } from '../../api/http'
import { same } from '../../api/merge'
import { NoteBar, failResult, okResult, showResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { shortTime } from '../../format'
import { useDepts } from '../org/useDepts'
import EditDialog from './EditDialog.vue'
import { FEATURES } from './providers'
import { changeOf, unsure } from './public'
import { modelsOf, openTo } from './routes'

/** latest、words：刚取到的也给卡片，取消了一样算数；lost：没有收到开启的结果，卡片不能再写“已关闭”。 */
const emit = defineEmits<{ latest: [settings: AISettings]; words: [words: AISensitiveWords]; lost: [] }>()

const store = useDepts()
const dialog = ref<{ show: () => Promise<void> }>()
const base = shallowRef<AISettings>()
const no = ref('')
const known = ref(false)
const noWords = ref(false)
/** 已经开放公网的能力，一项一行。live 一开启就有内容发往公网；idle 还没有能用的公网模型，有了才生效。 */
const opened = ref<{ live: string[]; idle: string[] }>({ live: [], idle: [] })
const error = ref('')
defineExpose({ show: () => dialog.value?.show() })

/**
 * 停用的提供方用不上；“不可用”的过一会儿会再试，算能用。
 * 知识库问答允许公网以后，它的回答可以作为上文随别的能力发出去，不看它自己有没有公网模型：别的能力一生效，它也算马上生效。
 */
function openedOf(routes: AIRoute[], providers: AIProvider[]): typeof opened.value {
  const usable = new Set(providers.filter((p) => p.kind === 'public' && p.enabled).map((p) => p.id))
  const open = routes.filter((r) => r.allow_public && openTo(store, r))
  const ready = (r: AIRoute): boolean => modelsOf(r).some((m) => m && usable.has(m.provider_id))
  const along = (r: AIRoute): boolean => r.feature === 'kb' && !ready(r) && open.some(ready)
  const line = (r: AIRoute): string => `${FEATURES[r.feature]}：${openTo(store, r)}${r.public_scope === 'all' ? '' : '（含下级部门）'}`
  return {
    live: [...open.filter(ready).map(line), ...open.filter(along).map((r) => `${line(r)}。它自己还没有能用的公网模型，但它的回答会随上面的能力一起发往公网`)],
    idle: open.filter((r) => !ready(r) && !along(r)).map(line),
  }
}

type Latest = [AIRoute[], AIProvider[], AISettings, AISensitiveWords, void]
const fetch = (): Promise<Latest> => Promise.all([listRoutes(), listProviders(), getSettings(), getWords(), store.load()])
function take(settings: AISettings, now: typeof opened.value): void {
  base.value = settings
  opened.value = now
  emit('latest', settings)
}
function fill([routes, providers, settings, words]: Latest): void {
  take(settings, openedOf(routes, providers))
  emit('words', words)
  noWords.value = !words.builtin.length && !words.custom.length
  no.value = error.value = ''
  known.value = false
}

/** 没有收到结果时可能已经开启：重新取现在的状态，取不到返回 undefined。 */
async function enable(req: AIPublicEnableRequest, latest: AISettings): Promise<AISettings | undefined> {
  try {
    return { ...latest, public: await enablePublic(req) }
  } catch (e) {
    if (!unsure(e)) throw e
    emit('lost')
    return getSettings().catch(() => undefined)
  }
}

async function save(): Promise<boolean> {
  const approval_no = no.value.trim()
  error.value = approval_no ? '' : '请填写批准文号'
  if (error.value) return false
  const [routes, providers, latest] = await Promise.all([listRoutes(), listProviders(), getSettings()])
  const now = openedOf(routes, providers)
  const { enabled, changed_by, changed_at } = latest.public
  const shut = changed_at !== base.value!.public.changed_at
  // 已经开着的照样提交：接口什么都不做，返回是谁开启的
  if (!enabled && (shut || !same(now, opened.value))) {
    take(latest, now)
    failResult(shut ? `${changed_by?.display_name ?? '别人'} ${shortTime(changed_at)} 关闭了公网大模型，请核对后再开启` : '能力路由或提供方刚被别人改过，已换成最新的，请核对后再开启')
    return false
  }
  const done = await enable({ approval_no, acknowledged: known.value }, latest)
  if (done) emit('latest', done)
  if (!done?.public.enabled) {
    failResult(done ? '没有开启成功，重新取到的状态还是已关闭，请稍后再试' : '没有收到结果，公网大模型可能已经开启，请重新加载后看现在的状态')
    return false
  }
  const state = done.public
  // 已经开着时返回的是别人开启时填的
  if (state.approval_no !== approval_no) showResult('公网大模型已经开着', [`${state.changed_by?.display_name ?? '别人'}已经开启，批准文号是 ${state.approval_no}，你填的没有用上。`, '要换批准文号，先关闭再开启。'])
  else if (now.live.length) okResult('公网大模型已开启')
  else okResult(now.idle.length ? '公网大模型已开启；已开放的能力还没有能用的公网模型，请到“能力路由”里选' : '公网大模型已开启，请到“能力路由”里按能力和部门开放')
  return true
}

function fail(e: unknown): void {
  const missing = e instanceof ApiError && e.code === 'ai_public_confirm_required' ? (e.details.missing as string[]) : []
  noWords.value = missing.includes('sensitive_words')
  error.value = missing.includes('approval_no') ? '请填写批准文号' : fieldErrors(e, { too_long: '最多 64 个字' }).approval_no ?? ''
  if (!noWords.value && !error.value) failResult(e)
}
</script>

<template>
  <EditDialog
    ref="dialog"
    title="确认开启公网大模型"
    ok-text="确认开启"
    :off="!known || noWords || base?.public.enabled"
    :fetch="fetch"
    :fill="fill"
    :save="save"
    :fail="fail"
  >
    <NoteBar
      v-if="base?.public.enabled"
      kind="warn"
    >
      公网大模型已经开着：{{ changeOf(base.public) }}。要换批准文号，先关闭再开启。
    </NoteBar>
    <template v-else>
      <NoteBar
        v-if="noWords"
        kind="bad"
      >
        敏感词表还是空的，不能开启。请先关上这里，在“敏感词”后面点“查看和补充”。
      </NoteBar>
      <NoteBar
        v-else
        kind="warn"
      >
        <template
          v-for="[text, list] in [['这些能力已经开放公网，开启后马上生效：', opened.live], ['这些能力已经开放公网，但还没有能用的公网模型，有了以后马上生效：', opened.idle]] as const"
          :key="text"
        >
          <template v-if="list.length">
            {{ text }}
            <ul>
              <li
                v-for="line in list"
                :key="line"
              >
                {{ line }}
              </li>
            </ul>
          </template>
        </template>
        <template v-if="!opened.live.length && !opened.idle.length">
          开启只是总开关；还要在“能力路由”里按能力和部门逐项开放，内容才会发往公网。
        </template>
      </NoteBar>
      <el-form
        label-position="top"
        @submit.prevent
      >
        <el-form-item
          label="保密部门批准文号"
          :error="error"
        >
          <el-input
            v-model="no"
            maxlength="64"
            placeholder="例如：保密〔2027〕3 号"
            aria-label="保密部门批准文号"
          />
        </el-form-item>
        <el-checkbox v-model="known">
          我已知晓：开启后，被授权能力和部门的提问内容会在脱敏后发往公网服务商。
        </el-checkbox>
      </el-form>
      <p>
        <MenuIcon
          name="info"
          :size="14"
        />该操作会写入操作日志。
      </p>
    </template>
  </EditDialog>
</template>

<style scoped>
ul { margin: 4px 0 0; padding-left: 18px; }
ul:not(:last-child) { margin-bottom: 8px; }
.el-form { margin-top: 16px; }
.el-checkbox { height: auto; align-items: flex-start; white-space: normal; }
.el-checkbox :deep(.el-checkbox__input) { margin-top: 3px; }
.el-checkbox :deep(.el-checkbox__label) { font-size: 13px; line-height: 20px; color: var(--ink); }
p { margin: 12px 0 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
