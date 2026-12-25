<script setup lang="ts">
/**
 * 开启公网大模型总开关（原型“确认开启公网大模型”）：要填批准文号、勾选已知晓。
 * 能力路由里以前就开放了公网的，一开启马上生效，所以先列出来；点“确认开启”时再核对一次，变了就不提交。
 */
import { ApiError } from '@im/core'
import type { AIPublicSwitch, AIRoute, AISensitiveWords } from '@im/protocol'
import { ref } from 'vue'
import { enablePublic, getWords, listRoutes } from '../../api/ai'
import { fieldErrors } from '../../api/http'
import { same } from '../../api/merge'
import { NoteBar, failResult, okResult, showResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { useDepts } from '../org/useDepts'
import EditDialog from './EditDialog.vue'
import { FEATURES } from './providers'
import { openTo } from './routes'

const emit = defineEmits<{ saved: [state: AIPublicSwitch] }>()

const store = useDepts()
const dialog = ref<{ show: () => Promise<void> }>()
const no = ref('')
const known = ref(false)
const noWords = ref(false)
/** 已经开放公网的能力，一项一行。 */
const opened = ref<string[]>([])
const error = ref('')
defineExpose({ show: () => dialog.value?.show() })

const openedOf = (routes: AIRoute[]): string[] =>
  routes.filter((r) => r.allow_public && openTo(store, r)).map((r) => `${FEATURES[r.feature]}：${openTo(store, r)}${r.public_scope === 'all' ? '' : '（含下级部门）'}`)

const fetch = (): Promise<[AIRoute[], AISensitiveWords, void]> => Promise.all([listRoutes(), getWords(), store.load()])
function fill([routes, { builtin, custom }]: [AIRoute[], AISensitiveWords, void]): void {
  opened.value = openedOf(routes)
  noWords.value = !builtin.length && !custom.length
  no.value = error.value = ''
  known.value = false
}

async function save(): Promise<boolean> {
  const approval_no = no.value.trim()
  error.value = approval_no ? '' : '请填写批准文号'
  if (error.value) return false
  const now = openedOf(await listRoutes())
  if (!same(now, opened.value)) {
    opened.value = now
    failResult('能力路由刚被别人改过，开启后马上生效的已换成最新的，请核对后再开启')
    return false
  }
  const state = await enablePublic({ approval_no, acknowledged: known.value })
  emit('saved', state)
  // 已经开着时接口什么都不做，返回的是别人开启时填的
  if (state.approval_no !== approval_no) showResult('公网大模型已经开着', [`${state.changed_by?.display_name ?? '别人'}已经开启，批准文号是 ${state.approval_no}，你填的没有用上。`, '要换批准文号，先关闭再开启。'])
  else okResult(now.length ? '公网大模型已开启' : '公网大模型已开启，请到“能力路由”里按能力和部门开放')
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
    :off="!known || noWords"
    :fetch="fetch"
    :fill="fill"
    :save="save"
    :fail="fail"
  >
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
      <template v-if="opened.length">
        这些能力已经开放公网，开启后马上生效：
        <ul>
          <li
            v-for="line in opened"
            :key="line"
          >
            {{ line }}
          </li>
        </ul>
      </template>
      <template v-else>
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
  </EditDialog>
</template>

<style scoped>
ul { margin: 4px 0 0; padding-left: 18px; }
.el-form { margin-top: 16px; }
.el-checkbox { height: auto; align-items: flex-start; white-space: normal; }
.el-checkbox :deep(.el-checkbox__input) { margin-top: 3px; }
.el-checkbox :deep(.el-checkbox__label) { font-size: 13px; line-height: 20px; color: var(--ink); }
p { margin: 12px 0 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
