<script setup lang="ts">
/** 添加、编辑模型提供方。保存前再取一次最新的，只提交改过的项（见 api/merge.ts）。 */
import type { AIProvider, AIProviderCreateRequest } from '@im/protocol'
import { ref, shallowRef } from 'vue'
import { createProvider, listProviders, updateProvider } from '../../api/ai'
import { changedByOthers, merge } from '../../api/merge'
import { SegButtons, UnitInput, failResult, okResult } from '../../components/common'
import SettingRow from '../org/SettingRow.vue'
import { FIELD_NAMES, KINDS, bodyOf, confirmSwitch, draftOf, missing, saveErrors, tidy, type Draft, type Problems } from './providers'

const emit = defineEmits<{ saved: [] }>()

const visible = ref(false)
const saving = ref(false)
/** 正在编辑的那一个；添加时没有。 */
const base = shallowRef<AIProvider>()
const draft = ref(draftOf())
const key = ref('')
const clearKey = ref(false)
const errors = ref<Problems>({})

function show(p?: AIProvider): void {
  base.value = p
  draft.value = draftOf(p)
  forgetKey()
  errors.value = {}
  visible.value = true
}
defineExpose({ show })

function forgetKey(): void {
  key.value = ''
  clearKey.value = false
}
/** 公网的默认不启用。 */
function pickKind(kind: string): void {
  draft.value.kind = kind
  draft.value.enabled = kind !== 'public'
}

async function create(d: Draft): Promise<boolean> {
  if (d.enabled && !(await confirmSwitch(d, true))) return false
  await createProvider({ ...bodyOf(d), ...(key.value.trim() && { api_key: key.value.trim() }) } as AIProviderCreateRequest)
  okResult(`“${d.name}”已添加`)
  return true
}

async function update(old: AIProvider, d: Draft): Promise<boolean> {
  const latest = (await listProviders()).find((p) => p.id === old.id)
  if (!latest) {
    failResult('这个提供方已经被别人删除')
    return true
  }
  const { next, patch, clash } = merge(draftOf(old), d, draftOf(latest))
  base.value = latest
  draft.value = next
  if (clash.length) {
    failResult(changedByOthers('这个提供方', { patch, clash }, (k) => FIELD_NAMES[k]))
    return false
  }
  if (patch?.enabled !== undefined && !(await confirmSwitch(next, patch.enabled))) return false
  const api_key = clearKey.value ? '' : key.value.trim() || undefined
  if (!patch && api_key === undefined) return true
  await updateProvider(old.id, { ...bodyOf(patch ?? {}), ...(api_key !== undefined && { api_key }) })
  okResult(`“${next.name}”已保存`)
  return true
}

async function save(): Promise<void> {
  const d = tidy(draft.value)
  errors.value = missing(d)
  if (Object.keys(errors.value).length) return
  saving.value = true
  try {
    if (!(await (base.value ? update(base.value, d) : create(d)))) return
    visible.value = false
    emit('saved')
  } catch (e) {
    errors.value = saveErrors(e)
    if (!Object.keys(errors.value).length) failResult(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="base ? '编辑提供方' : '添加提供方'"
    :close-on-click-modal="false"
    :before-close="(done: () => void) => saving || done()"
    destroy-on-close
    @closed="forgetKey"
  >
    <el-form
      label-position="top"
      :inert="saving || undefined"
      @submit.prevent
    >
      <el-form-item
        label="名称"
        required
        :error="errors.name"
      >
        <el-input
          v-model="draft.name"
          maxlength="32"
          placeholder="例如：单位大模型平台"
        />
        <span class="help">会显示在用户界面的模型来源里。</span>
      </el-form-item>
      <el-form-item
        label="类型"
        :error="errors.kind"
      >
        <template v-if="base">
          {{ KINDS.find((k) => k.key === draft.kind)?.label }}
        </template>
        <SegButtons
          v-else
          :model-value="draft.kind"
          :options="KINDS"
          label="类型"
          @update:model-value="pickKind"
        />
        <span class="help">{{ draft.kind === 'public' ? '发往公网前先脱敏；公网大模型开启、能力路由开放公网以后才会用到。' : '只能是单位内网的地址，内容不出内网。' }}{{ base ? '类型不能改，要换类型请重新添加。' : '' }}</span>
      </el-form-item>
      <el-form-item
        label="接口地址"
        required
        :error="errors.base_url"
      >
        <el-input
          v-model="draft.base_url"
          placeholder="例如：https://模型平台的地址/v1"
          spellcheck="false"
        />
        <span class="help">OpenAI 兼容接口，/chat/completions 会接在后面。</span>
      </el-form-item>
      <el-form-item
        label="密钥"
        :error="errors.api_key"
      >
        <el-input
          v-model="key"
          type="password"
          autocomplete="new-password"
          maxlength="1024"
          :disabled="clearKey"
          :placeholder="base?.api_key_set ? `已填写 ${base.api_key_masked}，不改就留空` : '不需要密钥的可以不填'"
          aria-label="密钥"
        />
        <el-checkbox
          v-if="base?.api_key_set"
          v-model="clearKey"
          label="清除密钥"
        />
      </el-form-item>
      <el-form-item
        label="可用模型"
        required
        :error="errors.models"
      >
        <el-input
          v-model="draft.models"
          type="textarea"
          :autosize="{ minRows: 3, maxRows: 8 }"
          placeholder="每行一个模型名"
          spellcheck="false"
        />
        <span class="help">照平台上的写法填，区分大小写；测试连接用第一个。</span>
      </el-form-item>
      <div class="two">
        <el-form-item
          label="并发上限"
          :error="errors.max_concurrency"
        >
          <UnitInput
            v-model="draft.max_concurrency"
            :min="1"
            :max="256"
            unit="个"
            label="并发上限"
          />
        </el-form-item>
        <el-form-item
          label="首字超时"
          :error="errors.timeout_s"
        >
          <UnitInput
            v-model="draft.timeout_s"
            :min="5"
            :max="120"
            unit="秒"
            label="首字超时"
          />
        </el-form-item>
      </div>
      <SettingRow
        v-if="draft.kind === 'public'"
        class="sw"
        title="经单位出网代理"
        desc="不经代理的，要在防火墙上放行这个地址。"
        :warn="errors.use_proxy"
      >
        <el-switch
          v-model="draft.use_proxy"
          aria-label="经单位出网代理"
        />
      </SettingRow>
      <SettingRow
        class="sw"
        title="启用"
        desc="停用后，用到它的能力改用其他模型。"
      >
        <el-switch
          v-model="draft.enabled"
          aria-label="启用"
        />
      </SettingRow>
    </el-form>
    <template #footer>
      <el-button
        :disabled="saving"
        @click="visible = false"
      >
        取消
      </el-button>
      <el-button
        type="primary"
        :loading="saving"
        @click="save"
      >
        {{ base ? '保存' : '添加' }}
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
.help { width: 100%; margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.two { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
.sw { padding-right: 0; padding-left: 0; }
</style>
