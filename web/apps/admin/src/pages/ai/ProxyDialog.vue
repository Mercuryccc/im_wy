<script setup lang="ts">
/** 单位出网代理。AI 设置整份替换：额度这些用最新的，只换代理地址。 */
import type { AISettings } from '@im/protocol'
import { ref } from 'vue'
import { getSettings, listProviders, putSettings } from '../../api/ai'
import { fieldErrors, reasonOf } from '../../api/http'
import { changedByOthers } from '../../api/merge'
import { confirmDanger, failResult, okResult } from '../../components/common'
import EditDialog from './EditDialog.vue'

/** 刚取到的、刚保存的设置：取消了也给卡片，免得两处不一样。 */
const emit = defineEmits<{ latest: [settings: AISettings] }>()

const REASONS = { 'proxy_url.invalid': '要以 http:// 或 https:// 开头，只写主机和端口，不能带用户名和口令' }
const dialog = ref<{ show: () => Promise<void> }>()
const url = ref('')
const error = ref('')
let base = ''
defineExpose({ show: () => dialog.value?.show() })

function fill(latest: AISettings): void {
  base = url.value = latest.proxy_url
  error.value = ''
  emit('latest', latest)
}

/** 最新的设置；代理地址刚被别人改过的，换成最新的、说明一下，返回 undefined。 */
async function newest(next: string): Promise<AISettings | undefined> {
  const latest = await getSettings()
  if ([base, next].includes(latest.proxy_url)) return latest
  fill(latest)
  failResult(changedByOthers('AI 设置', { clash: ['proxy_url'] }, () => '出网代理'))
}
const usersOf = async (): Promise<string> => (await listProviders()).filter((p) => p.use_proxy).map((p) => `“${p.name}”`).join('')

/** 清空代理：正在用它的提供方会改为直连，防火墙没有放行就连不上，先确认；确认以后再核对一次。 */
async function confirmed(): Promise<boolean> {
  const users = await usersOf()
  if (!users) return true
  const asked = confirmDanger('不再使用出网代理？', { title: '清空出网代理', detail: `${users}改为直接连公网。请先确认防火墙已经按域名放行，主备两台服务器都要。`, confirmText: '清空' })
  if (!(await asked)) return false
  if ((await usersOf()) === users) return true
  failResult('用出网代理的提供方刚变了，请核对后再保存')
  return false
}

async function save(): Promise<boolean> {
  error.value = ''
  const next = url.value.trim()
  let latest = await newest(next)
  if (latest && latest.proxy_url !== next) {
    if (!next && !((await confirmed()) && (latest = await newest(next)))) return false
    const { daily_token_limit, on_overload, context_rounds } = latest
    latest = await putSettings({ daily_token_limit, on_overload, context_rounds, proxy_url: next })
    okResult(next ? '出网代理已保存' : '出网代理已清空')
  }
  if (latest) emit('latest', latest)
  return !!latest
}
function fail(e: unknown): void {
  error.value = fieldErrors(e, REASONS).proxy_url ?? ''
  if (!error.value) failResult(reasonOf(e))
}
</script>

<template>
  <EditDialog
    ref="dialog"
    title="出网代理"
    :fetch="getSettings"
    :fill="fill"
    :save="save"
    :fail="fail"
  >
    <el-form
      label-position="top"
      @submit.prevent
    >
      <el-form-item
        label="代理地址"
        :error="error"
      >
        <el-input
          v-model="url"
          placeholder="例如 http://proxy.example.local:3128，不用就留空"
          aria-label="代理地址"
          clearable
        />
      </el-form-item>
    </el-form>
    <p>只有打开了“经单位出网代理”的公网提供方经它访问，在提供方的“编辑”里设置；其他的直接连公网。</p>
  </EditDialog>
</template>

<style scoped>
p { margin: 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
