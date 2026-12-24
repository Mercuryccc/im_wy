<script setup lang="ts">
/** 签名密钥（原型 AdminDirSync）：新的马上用来签名，旧的保留 24 小时供接入系统验签。 */
import type { SSOKeys } from '@im/protocol'
import { computed, ref } from 'vue'
import { rotateKeys } from '../../api/open'
import { AdminCard, confirmDanger, failResult, okResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { shortTime } from '../../format'
import FootNote from './FootNote.vue'

const props = defineProps<{ keys: SSOKeys }>()
const emit = defineEmits<{ changed: [keys: SSOKeys]; stale: [] }>()

const lines = computed(() => {
  const { current, previous } = props.keys
  return [
    { label: '当前密钥', text: current.kid, code: true },
    { label: '算法', text: current.alg, code: true },
    { label: '创建时间', text: shortTime(current.created_at) },
    previous ? { label: '旧密钥', text: previous.kid, code: true, sub: `${shortTime(previous.expires_at)} 停用` } : { label: '旧密钥', text: '无' },
  ]
})

const busy = ref(false)
async function rotate(): Promise<void> {
  const old = props.keys.previous
  const detail = [
    '新密钥立即用来签名，现在的密钥保留 24 小时供接入系统验签。会自动取公钥的系统不用改；把公钥写死在配置里的，要在 24 小时内更新。',
    ...(old ? [`上次换下来的 ${old.kid} 本来到 ${shortTime(old.expires_at)} 停用，会立即删除：还在用它验签的系统马上就登录不了。`] : []),
  ]
  if (!(await confirmDanger('生成新的签名密钥？', { title: '轮换密钥', detail, confirmText: '轮换密钥' }))) return
  busy.value = true
  try {
    emit('changed', await rotateKeys())
    okResult('已生成新密钥，旧密钥保留 24 小时供验签')
  } catch (e) {
    failResult(e)
    emit('stale')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AdminCard
    class="keys"
    title="签名密钥"
    sub="用于签发登录令牌（id_token）"
  >
    <template #head>
      <el-button
        size="small"
        :loading="busy"
        @click="rotate"
      >
        <MenuIcon
          name="refresh"
          :size="14"
        />轮换密钥
      </el-button>
    </template>
    <dl>
      <template
        v-for="l in lines"
        :key="l.label"
      >
        <dt>{{ l.label }}</dt>
        <dd><span :class="{ code: l.code }">{{ l.text }}</span><small v-if="l.sub">{{ l.sub }}</small></dd>
      </template>
    </dl>
    <template #foot>
      <FootNote>密钥用主密钥加密保存；轮换后旧密钥保留 24 小时，供接入系统验签。</FootNote>
    </template>
  </AdminCard>
</template>

<style scoped>
dl { margin: 0; padding: 20px; display: grid; grid-template-columns: 68px minmax(0, 1fr); gap: 14px 16px; font-size: 14px; line-height: 22px; }
dt { font-size: 13px; color: var(--ink3); }
dd { margin: 0; color: var(--ink); overflow-wrap: anywhere; }
.code { font-family: 'Cascadia Mono', Consolas, monospace; font-size: 13px; }
small { margin-left: 12px; font-size: 12px; color: var(--ink3); }
</style>
