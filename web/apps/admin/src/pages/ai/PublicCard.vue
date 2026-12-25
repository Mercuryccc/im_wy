<script setup lang="ts">
/** 公网大模型（原型 AdminAIModels 左下）：总开关的状态、脱敏规则、敏感词表和出网代理。 */
import type { AIProvider, AISensitiveWords, AISettings } from '@im/protocol'
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import { disablePublic, getSettings, getWords } from '../../api/ai'
import { same } from '../../api/merge'
import { AdminCard, StatusTag, confirmDanger, failResult, okResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import FootNote from '../open/FootNote.vue'
import EnableDialog from './EnableDialog.vue'
import ProxyDialog from './ProxyDialog.vue'
import WordsDialog from './WordsDialog.vue'
import { changeOf, stateOf, unsure } from './public'

const props = defineProps<{ providers: AIProvider[] }>()
/** 重新取过设置，或者改了总开关、出网代理：提供方和能力路由也要重新取，同一页说的才一样。 */
const emit = defineEmits<{ change: [] }>()

const settings = shallowRef<AISettings>()
const words = shallowRef<AISensitiveWords>()
const loading = ref(false)
const closing = ref(false)
const enableDialog = ref<InstanceType<typeof EnableDialog>>()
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
/** 点“重新加载”：期间公网可能已经开关过，提供方和能力路由也一起重新取。 */
async function reload(): Promise<void> {
  await load()
  if (settings.value) emit('change')
}

const proxied = computed(() => props.providers.filter((p) => p.use_proxy).map((p) => p.name).join('、'))
function adopt(latest: AISettings): void {
  settings.value = latest
  emit('change')
}
/** 同一页的配额取到了更新的设置：总开关、出网代理和卡片上的不一样就换掉。卡片还没有取到时不管。 */
function sync(latest: AISettings): void {
  const was = settings.value
  if (was && !same([was.public, was.proxy_url], [latest.public, latest.proxy_url])) adopt(latest)
}
defineExpose({ sync })
/**
 * 总开关关着时，启用的公网提供方都是“公网已关闭”。和卡片对不上，说明别人刚开关过：重新取，
 * 取到以前不写状态，不能把开着的说成“已关闭”。
 */
watch(() => props.providers, (rows) => {
  const p = rows.find((r) => r.kind === 'public' && r.enabled)
  if (!p || !settings.value || (p.status === 'public_off') !== settings.value.public.enabled) return
  settings.value = undefined
  void load()
})

/**
 * 关闭要尽快生效，确认以后不再核对；别人已经关了的，接口什么都不做。
 * 没有收到结果时重新取现在的状态；连状态也取不到，卡片留着“已开启”和关闭按钮，可以马上再点一次。
 */
async function close(): Promise<void> {
  const asked = confirmDanger('关闭公网大模型？', {
    title: '关闭公网大模型',
    detail: ['马上停止向公网发送；正在用公网模型写的回答会中断，已经写出来的保留。', '已开放公网的能力改用内网平台的模型，没有内网模型的变为不可用。能力路由里的设置还在，下次开启后恢复生效。'],
    confirmText: '关闭',
  })
  if (!(await asked)) return
  closing.value = true
  const was = settings.value!
  try {
    adopt({ ...was, public: await disablePublic() })
    okResult('公网大模型已关闭')
  } catch (e) {
    if (!unsure(e)) return failResult(e)
    const latest = await getSettings().catch(() => undefined)
    if (latest) adopt(latest)
    if (!latest) failResult('没有收到结果，也没有取到现在的状态，请再关闭一次')
    else if (latest.public.enabled) failResult('没有关闭成功，重新取到的状态还是已开启，请再关闭一次')
    else okResult('公网大模型已关闭')
  } finally {
    closing.value = false
  }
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
        <el-button @click="reload">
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
      <el-button
        v-if="settings.public.enabled"
        type="danger"
        plain
        :loading="closing"
        @click="close"
      >
        <MenuIcon
          name="lock"
          :size="14"
        />关闭公网大模型
      </el-button>
      <el-button
        v-else
        @click="enableDialog?.show()"
      >
        <MenuIcon
          name="unlock"
          :size="14"
        />开启公网大模型…
      </el-button>
    </template>
    <EnableDialog
      ref="enableDialog"
      @latest="adopt"
      @words="(latest) => (words = latest)"
      @lost="settings = undefined"
    />
    <WordsDialog
      ref="wordsDialog"
      @latest="(latest) => (words = latest)"
    />
    <ProxyDialog
      ref="proxyDialog"
      @latest="adopt"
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
