<script setup lang="ts">
/** 应用详情（原型 AdminApps 右边的卡片）：凭证、停用和启用。 */
import type { OpenApp } from '@im/protocol'
import { ref } from 'vue'
import { switchApp } from '../../api/open'
import { AdminCard, StatusTag, confirmDanger, failResult, okResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { copyText } from '../../copy'
import { shortTime } from '../../format'
import AppIcon from './AppIcon.vue'
import { isOn } from './apps'

const props = defineProps<{ app: OpenApp }>()
/** changed 带上改过的应用；stale 是列表旧了，要重新取。 */
const emit = defineEmits<{ changed: [app: OpenApp]; stale: [] }>()

const busy = ref(false)

async function toggle(): Promise<void> {
  const { id, name } = props.app
  const on = !isOn(props.app)
  if (!on && !(await confirmDanger(`停用后，“${name}”不能再调用开放接口和单点登录，工作台入口对所有人隐藏。`, { title: '停用应用', detail: '配置和凭证保留，可以随时重新启用。该操作会写入操作日志。', confirmText: '停用应用' }))) return
  busy.value = true
  try {
    emit('changed', await switchApp(id, on))
    okResult(on ? `已启用“${name}”，对方要重新换访问令牌` : `已停用“${name}”`)
  } catch (e) {
    failResult(e)
    emit('stale')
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
          <slot name="secret" />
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
    <slot />
    <template #foot>
      <el-button
        :type="isOn(app) ? 'danger' : 'default'"
        :plain="isOn(app)"
        :loading="busy"
        @click="toggle"
      >
        {{ isOn(app) ? '停用应用' : '启用应用' }}
      </el-button>
      <span class="fill" />
      <slot name="save" />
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
