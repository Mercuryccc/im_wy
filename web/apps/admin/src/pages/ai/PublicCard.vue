<script setup lang="ts">
/** 公网大模型（原型 AdminAIModels 左下）：总开关的状态、脱敏规则、敏感词表和出网代理。 */
import type { AIProvider, AISensitiveWords, AISettings } from '@im/protocol'
import { computed, onMounted, ref, shallowRef } from 'vue'
import { getSettings, getWords } from '../../api/ai'
import { AdminCard, StatusTag, failResult } from '../../components/common'
import FootNote from '../open/FootNote.vue'
import ProxyDialog from './ProxyDialog.vue'
import WordsDialog from './WordsDialog.vue'
import { changeOf, stateOf } from './public'

const props = defineProps<{ providers: AIProvider[] }>()
/** 清空出网代理时，提供方的设置也跟着变。 */
const emit = defineEmits<{ change: [] }>()

const settings = shallowRef<AISettings>()
const words = shallowRef<AISensitiveWords>()
const loading = ref(false)
const wordsDialog = ref<InstanceType<typeof WordsDialog>>()
const proxyDialog = ref<InstanceType<typeof ProxyDialog>>()

async function load(): Promise<void> {
  loading.value = true
  try {
    ;[settings.value, words.value] = await Promise.all([getSettings(), getWords()])
  } catch (e) {
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

const proxied = computed(() => props.providers.filter((p) => p.use_proxy).map((p) => p.name).join('、'))
function saved(latest: AISettings): void {
  settings.value = latest
  emit('change')
}
</script>

<template>
  <AdminCard
    class="public"
    title="公网大模型"
    padded
  >
    <template
      v-if="settings"
      #head
    >
      <StatusTag v-bind="stateOf(settings.public)" />
    </template>
    <div
      v-if="!settings || !words"
      v-loading="loading"
      class="empty"
    >
      <template v-if="!loading">
        公网大模型的设置没有取到
        <el-button @click="load">
          重新加载
        </el-button>
      </template>
    </div>
    <template v-else>
      <p>开启前须取得保密部门书面批准。开启后仍要在“能力路由”里按能力和部门逐项开放；发送前自动脱敏，命中敏感词的内容不会发往公网，发出的内容全文留存，后台不能查看。</p>
      <dl>
        <dt>脱敏规则</dt>
        <dd>
          <span
            v-for="r in settings.redaction_rules"
            :key="r.kind"
            class="tag"
          >{{ r.name }}</span>
        </dd>
        <dt>敏感词</dt>
        <dd>
          <span
            v-if="words.builtin.length + words.custom.length"
            class="num"
          >内置 {{ words.builtin.length }} 个，补充 {{ words.custom.length }} 个</span>
          <span
            v-else
            class="warn"
          >还没有敏感词，不能开启公网大模型</span>
          <el-button
            link
            type="primary"
            size="small"
            @click="wordsDialog?.show()"
          >
            查看和补充
          </el-button>
        </dd>
        <dt>出网代理</dt>
        <dd>
          <code v-if="settings.proxy_url">{{ settings.proxy_url }}</code>
          <span>{{ settings.proxy_url ? (proxied ? `${proxied}经它访问` : '还没有提供方用它') : '不用，直接连公网' }}</span>
          <el-button
            link
            type="primary"
            size="small"
            aria-label="修改出网代理"
            @click="proxyDialog?.show()"
          >
            修改
          </el-button>
        </dd>
        <template v-if="changeOf(settings.public)">
          <dt>开关记录</dt>
          <dd>{{ changeOf(settings.public) }}</dd>
        </template>
      </dl>
    </template>
    <template
      v-if="settings"
      #foot
    >
      <FootNote>{{ settings.public.enabled ? '关闭后马上停止向公网发送，已开放公网的能力改用内网平台的模型' : '现在所有 AI 请求只用内网平台的模型' }}</FootNote>
    </template>
    <WordsDialog
      ref="wordsDialog"
      @saved="(latest) => (words = latest)"
    />
    <ProxyDialog
      ref="proxyDialog"
      @saved="saved"
    />
  </AdminCard>
</template>

<style scoped>
p { margin: 0; font-size: 14px; line-height: 22px; color: var(--ink2); }
dl { margin: 16px 0 0; display: grid; grid-template-columns: auto minmax(0, 1fr); align-items: baseline; gap: 12px 16px; font-size: 13px; line-height: 20px; }
dt { color: var(--ink3); }
dd { margin: 0; min-width: 0; display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; color: var(--ink2); }
dd .el-button { height: 20px; }
code { font-family: 'Cascadia Mono', Consolas, monospace; overflow-wrap: anywhere; color: var(--ink); }
.tag { height: 18px; margin-right: -4px; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 11px; line-height: 18px; font-weight: 500; }
.num { font-variant-numeric: tabular-nums; }
.warn { color: var(--warn-tx); }
.empty { min-height: 160px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; color: var(--ink3); }
</style>
