<script setup lang="ts">
/**
 * 应用详情（原型 AdminApps 右边的卡片）：凭证、可以改的内容、停用和启用。
 * 保存前取最新的，只提交改过的项；别人刚改了同一项时不提交（见 api/merge.ts）。
 */
import type { OpenApp } from '@im/protocol'
import { computed, ref, shallowRef, watch } from 'vue'
import { changedByOthers, merge, type Merged } from '../../api/merge'
import { getApp, rotateSecret, switchApp, updateApp } from '../../api/open'
import { AdminCard, StatusTag, confirmDanger, failResult, okResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { copyText } from '../../copy'
import { shortTime } from '../../format'
import type { DeptStore } from '../org/useDepts'
import AppForm from './AppForm.vue'
import AppIcon from './AppIcon.vue'
import { isOn } from './apps'
import IconField from './IconField.vue'
import { FIELD_NAMES, bodyOf, draftOf, knownDepts, problems, saveErrors, tidy, type Draft, type Problems } from './draft'

/**
 * done 收到改过的应用；stale 是列表旧了，要重新取；secret 收到新的凭证。
 * 用回调不用事件：请求途中换到别的应用时这张卡片已经卸载，事件会被丢掉。
 */
const props = defineProps<{ app: OpenApp; store: DeptStore; done: (app: OpenApp) => void; stale: () => void; secret: (app: OpenApp, value: string) => void }>()

const busy = ref(false)
const saving = ref(false)
/** 打开编辑时的应用：和它比，看自己改了什么、别人改了什么。 */
const base = shallowRef(props.app)
const draft = ref(draftOf(props.app))
const errors = ref<Problems>({})
const compare = (latest: OpenApp): Merged<Draft> => merge(draftOf(base.value), tidy(draft.value), draftOf(latest))
const dirty = computed(() => !!compare(base.value).patch)
/** 正在换凭证：新的只在响应里出现一次，这时不能换到别的应用。 */
const rotating = ref(false)
defineExpose({ dirty, saving, rotating })

/** 换成最新的：没改过的项跟着变，正在改的留着；两边都改了的用最新的并说明。 */
function sync(latest: OpenApp): Merged<Draft> {
  const merged = compare(latest)
  base.value = latest
  draft.value = merged.next
  if (merged.clash.length) failResult(changedByOthers('这个应用', merged, (k) => FIELD_NAMES[k]))
  return merged
}
watch(() => props.app, sync)

async function rotate(): Promise<void> {
  const { id, name, old_secret_expires_at: old } = props.app
  const detail = ['现在的 Secret 24 小时内还能用，之后失效。', ...(old ? [`上次换下来的旧 Secret 本来到 ${shortTime(old)} 失效，会立即失效：还在用它的系统马上就调不通。`] : [])]
  if (!(await confirmDanger(`为“${name}”生成新的 Secret？`, { title: '轮换凭证', detail, confirmText: '轮换凭证' }))) return
  rotating.value = true
  try {
    const { app_secret: value, old_secret_expires_at } = await rotateSecret(id)
    const app = { ...props.app, secret_last4: value.slice(-4), old_secret_expires_at }
    props.secret(app, value)
    props.done(app)
  } catch (e) {
    failResult(e)
    props.stale()
  } finally {
    rotating.value = false
  }
}

async function save(): Promise<void> {
  errors.value = problems(draft.value)
  if (Object.keys(errors.value).length) return
  saving.value = true
  try {
    let app = await getApp(props.app.id)
    const { patch, clash } = sync(app)
    if (!clash.length) {
      if (patch) app = await updateApp(app.id, bodyOf(patch))
      base.value = app
      draft.value = draftOf(app)
      okResult(`已保存“${app.name}”，立即生效`)
    }
    props.done(app)
  } catch (e) {
    errors.value = saveErrors(e)
    if (!Object.keys(errors.value).length) failResult(e)
  } finally {
    saving.value = false
  }
}

async function toggle(): Promise<void> {
  const { id, name } = props.app
  const on = !isOn(props.app)
  if (!on && !(await confirmDanger(`停用后，“${name}”不能再调用开放接口和单点登录，工作台入口对所有人隐藏。`, { title: '停用应用', detail: '配置和凭证保留，可以随时重新启用。该操作会写入操作日志。', confirmText: '停用应用' }))) return
  busy.value = true
  try {
    props.done(await switchApp(id, on))
    okResult(on ? `已启用“${name}”，对方要重新换访问令牌` : `已停用“${name}”`)
  } catch (e) {
    failResult(e)
    props.stale()
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AdminCard class="panel">
    <template #head>
      <div class="title">
        <AppIcon
          :name="app.name"
          :url="app.icon_url"
          :size="44"
        />
        <div class="name">
          <h2>{{ app.name }}</h2>
          <span>登记人 {{ app.created_by.display_name }}<template v-if="app.contact"> · 对接方 {{ app.contact }}</template></span>
        </div>
        <StatusTag
          :kind="isOn(app) ? 'ok' : 'neutral'"
          :text="isOn(app) ? '启用' : '停用'"
        />
      </div>
    </template>
    <div class="part">
      <h3>凭证</h3>
      <dl>
        <dt>AppID</dt>
        <dd>
          <code>{{ app.app_id }}</code>
          <el-button
            text
            class="icon"
            aria-label="复制 AppID"
            @click="copyText(app.app_id, ' AppID ')"
          >
            <MenuIcon
              name="copy"
              :size="14"
            />
          </el-button>
        </dd>
        <dt>Secret</dt>
        <dd>
          <code>••••••••••••{{ app.secret_last4 }}</code>
          <el-button
            size="small"
            :loading="rotating"
            :disabled="saving"
            @click="rotate"
          >
            <MenuIcon
              name="refresh"
              :size="14"
            />轮换凭证
          </el-button>
        </dd>
      </dl>
      <p
        v-if="app.old_secret_expires_at"
        class="old"
      >
        <MenuIcon
          name="info"
          :size="14"
        />旧凭证 {{ shortTime(app.old_secret_expires_at) }} 失效，请提醒对接方尽快更换
      </p>
    </div>
    <!-- 提交的是点“保存”时的内容：保存完之前不能再改 -->
    <AppForm
      v-model="draft"
      :inert="saving || undefined"
      :store="store"
      :errors="errors"
      :known="knownDepts(base)"
    >
      <template #basic>
        <IconField
          :app="app"
          :done="(icon_url) => done({ ...app, icon_url })"
        />
      </template>
    </AppForm>
    <template #foot>
      <el-button
        :type="isOn(app) ? 'danger' : 'default'"
        :plain="isOn(app)"
        :loading="busy"
        :disabled="saving"
        @click="toggle"
      >
        {{ isOn(app) ? '停用应用' : '启用应用' }}
      </el-button>
      <span class="fill" />
      <el-button
        type="primary"
        :loading="saving"
        :disabled="!dirty || busy"
        @click="save"
      >
        保存
      </el-button>
    </template>
  </AdminCard>
</template>

<style scoped>
.panel :deep(.card-head > h2), .panel :deep(.card-fill) { display: none; }
.title { flex: 1; min-width: 0; display: flex; align-items: center; gap: 16px; }
.name { flex: 1; min-width: 0; }
.name > * { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.name h2 { margin: 0; font-size: 18px; line-height: 24px; }
.name span { font-size: 12px; line-height: 18px; color: var(--ink3); }
.part { padding: 12px 20px 16px; }
h3 { margin: 0 0 12px; font-size: 12px; line-height: 20px; font-weight: 500; letter-spacing: .04em; color: var(--ink3); }
dl { margin: 0; display: grid; grid-template-columns: 68px minmax(0, 1fr); gap: 12px 16px; align-items: center; }
dt { font-size: 13px; line-height: 20px; color: var(--ink2); }
dd { margin: 0; min-height: 28px; display: flex; align-items: center; gap: 8px; }
code { font-family: 'Cascadia Mono', Consolas, monospace; font-size: 13px; overflow-wrap: anywhere; }
.icon { width: 28px; height: 28px; padding: 0; }
.old { margin: 12px 0 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.fill { flex: 1; }
</style>
