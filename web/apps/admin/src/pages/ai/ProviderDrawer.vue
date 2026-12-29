<script setup lang="ts">
/** 添加、编辑模型提供方。打开时、保存前、确认以后都取最新的，只提交改过的项（见 api/merge.ts）。 */
import type { AIProvider, AIProviderCreateRequest } from '@im/protocol'
import { ref, shallowRef } from 'vue'
import { createProvider, listProviders, updateProvider } from '../../api/ai'
import { changedByOthers, merge, type Merged } from '../../api/merge'
import { SegButtons, UnitInput, failResult, okResult } from '../../components/common'
import SettingRow from '../org/SettingRow.vue'
import { FIELD_NAMES, GONE, KINDS, bodyOf, confirmSwitch, draftOf, missing, saveErrors, tidy, usedBy, type Draft, type Problems } from './providers'

/** used：没有保存成功，因为去掉的模型还有能力在用。 */
const emit = defineEmits<{ saved: []; used: [] }>()

const visible = ref(false)
const loading = ref(false)
const saving = ref(false)
/** 正在编辑的那一个；添加时没有。 */
const base = shallowRef<AIProvider>()
const draft = ref(draftOf())
const key = ref('')
const clearKey = ref(false)
const errors = ref<Problems>({})

/** 每打开、关上一次加一：晚到的结果对不上就不要了。 */
let opened = 0
/** 先用列表里的打开，再换成最新的：列表可能是很久以前取的。 */
async function show(p?: AIProvider): Promise<void> {
  const seq = ++opened
  fill(p)
  forgetKey()
  errors.value = {}
  visible.value = true
  loading.value = !!p
  if (!p) return
  try {
    const latest = (await listProviders()).find((r) => r.id === p.id)
    if (seq !== opened) return
    if (latest) fill(latest)
    else gone()
  } catch (e) {
    if (seq !== opened) return
    visible.value = false
    failResult(e)
  } finally {
    if (seq === opened) loading.value = false
  }
}
defineExpose({ show })

function fill(p?: AIProvider): void {
  base.value = p
  draft.value = draftOf(p)
}
function gone(): void {
  failResult(GONE)
  visible.value = false
  emit('saved')
}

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

/** 填的新密钥；勾了清除是空字符串，没有要改的是 undefined。 */
const newKey = (): string | undefined => (clearKey.value ? '' : key.value.trim() || undefined)

/**
 * 换成最新的，自己改过的留着。别人改了同一项时说明一下，不能接着提交，返回 undefined；strict 时别人改了什么都不能提交。
 * 密钥是配着原来的地址填的，别人改过就清掉重填，免得配到别人刚换的地址上。
 */
async function sync(old: AIProvider, mine: Draft, strict: boolean): Promise<Merged<Draft> | undefined> {
  const latest = (await listProviders()).find((p) => p.id === old.id)
  if (!latest) return void gone()
  const merged = merge(draftOf(old), mine, draftOf(latest))
  base.value = latest
  draft.value = merged.next
  if (!merged.clash.length && !(strict && latest.updated_at !== old.updated_at)) return merged
  const lost = newKey() !== undefined
  if (lost) forgetKey()
  failResult(changedByOthers('这个提供方', merged, (k) => FIELD_NAMES[k]) + (lost ? '。密钥没有保存，请核对接口地址后重新填写' : ''))
}

async function update(old: AIProvider, d: Draft): Promise<boolean> {
  let merged = await sync(old, d, newKey() !== undefined)
  const enabled = merged?.patch?.enabled
  if (merged && enabled !== undefined) merged = (await confirmSwitch(merged.next, enabled)) ? await sync(base.value!, merged.next, true) : undefined
  if (!merged) return false
  const api_key = newKey()
  if (!merged.patch && api_key === undefined) return true
  await updateProvider(old.id, { ...bodyOf(merged.patch ?? {}), ...(api_key !== undefined && { api_key }) })
  okResult(`“${merged.next.name}”已保存`)
  return true
}

/** 双击的第二下不算（见按钮）：第一下可能刚说了“别人改过，请核对”，紧跟着就提交等于没有核对。 */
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
    if (usedBy(e)) emit('used')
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
    @close="opened++"
    @closed="forgetKey"
  >
    <el-form
      v-loading="loading"
      label-position="top"
      require-asterisk-position="right"
      :inert="loading || saving || undefined"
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
        class="long"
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
        :disabled="loading"
        @click="(e: MouseEvent) => e.detail > 1 || save()"
      >
        {{ base ? '保存' : '添加' }}
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
.help { width: 100%; margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
/* 说明长的会折行：让它占位置，不压住下面的 */
.long :deep(.el-form-item__error) { position: static; width: 100%; }
.two { display: grid; grid-template-columns: 1fr 1fr; gap: 16px; }
.sw { padding-right: 0; padding-left: 0; }
</style>
