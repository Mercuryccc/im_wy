<script setup lang="ts">
/** 已登记应用（原型 AdminApps 的“应用”页签）：左边列表，点一行在右边看详情。 */
import type { OpenApp, OpenAppCreateResponse } from '@im/protocol'
import { computed, onMounted, ref, watch } from 'vue'
import { listApps } from '../../api/open'
import { AdminCard, AdminTable, StatusTag, confirmDanger, failResult, type ColumnDef } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { shortTime } from '../../format'
import { guardPasswords } from '../org/leave'
import type { DeptStore } from '../org/useDepts'
import AppIcon from './AppIcon.vue'
import AppPanel from './AppPanel.vue'
import { isOn, tagsOf } from './apps'
import CreateDrawer from './CreateDrawer.vue'
import SecretDialog from './SecretDialog.vue'

defineProps<{ store: DeptStore }>()
const emit = defineEmits<{ listed: [apps: OpenApp[]] }>()

const apps = ref<OpenApp[]>([])
const loading = ref(false)
const loaded = ref(false)
const failed = ref(false)
const currentId = ref(0)
const current = computed(() => apps.value.find((a) => a.id === currentId.value))
const summary = computed(() => (loaded.value ? `${apps.value.length} 个，${apps.value.filter(isOn).length} 个启用` : ''))

const columns: ColumnDef[] = [
  { prop: 'name', label: '应用', minWidth: 220, slot: true },
  { prop: 'scopes', label: '能力', minWidth: 248, slot: true, tooltip: false },
  { prop: 'status', label: '状态', width: 112, slot: true, tooltip: false },
  { prop: 'last_called_at', label: '最近调用', width: 136, slot: true },
]

async function load(): Promise<void> {
  loading.value = true
  failed.value = false
  try {
    apps.value = await listApps()
    loaded.value = true
    if (!current.value) currentId.value = apps.value[0]?.id ?? 0
  } catch (e) {
    failed.value = true
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)
watch(apps, (list) => emit('listed', list))

const panel = ref<InstanceType<typeof AppPanel>>()
/** 换一个应用看：正在改的还没有保存时先问；正在保存时不换。 */
async function pick(app: OpenApp): Promise<void> {
  if (app.id === currentId.value || panel.value?.saving || panel.value?.rotating) return
  if (panel.value?.dirty && !(await confirmDanger(`“${current.value?.name}”的修改还没有保存，换到“${app.name}”？`, { title: '还没有保存', detail: '换过去以后，刚才的修改就没有了。', confirmText: '不保存' }))) return
  currentId.value = app.id
}

const drawer = ref<InstanceType<typeof CreateDrawer>>()
const secrets = ref<InstanceType<typeof SecretDialog>>()
guardPasswords(() => !!(drawer.value?.saving || panel.value?.rotating || secrets.value?.visible), '应用凭证', '要再轮换一次凭证才行')

const ONCE = '新 Secret 只显示这一次，关闭后不能再查看。'
const rowsOf = (app: OpenApp, value: string): Array<{ label: string; value: string }> => [{ label: 'AppID', value: app.app_id }, { label: 'Secret', value }]
function created({ app, app_secret }: OpenAppCreateResponse): void {
  secrets.value?.show(`“${app.name}”已登记`, `${ONCE}请立即保存，经内部渠道交给对接方。`, rowsOf(app, app_secret))
  apps.value = [app, ...apps.value]
  if (!panel.value?.dirty) currentId.value = app.id
}
const rotated = (app: OpenApp, value: string): void => secrets.value?.show(`“${app.name}”的新凭证`, `${ONCE}旧凭证 24 小时后失效，请通知${app.contact || '对接方'}尽快更换。`, rowsOf(app, value))
/** 正在换凭证时不打开登记：两份只显示一次的凭证会互相盖掉。 */
defineExpose({ create: () => void (panel.value?.rotating || drawer.value?.show()) })

const replace = (app: OpenApp): void => void (apps.value = apps.value.map((a) => (a.id === app.id ? app : a)))
/** 上传图标途中可能停用过：只换图标，别的照列表里现在的。 */
const setIcon = (id: number, icon_url?: string): void => void (apps.value = apps.value.map((a) => (a.id === id ? { ...a, icon_url } : a)))
</script>

<template>
  <div class="cols">
    <AdminCard
      class="list"
      title="已登记应用"
      :sub="summary"
    >
      <template #head>
        <span class="tip"><MenuIcon
          name="info"
          :size="14"
        />点一行查看和修改应用的权限</span>
      </template>
      <AdminTable
        :columns="columns"
        :rows="apps"
        :loading="loading"
        :empty-text="failed ? '没有取到应用' : '还没有登记应用'"
        :current-key="currentId"
        @pick="pick"
      >
        <template #cell-name="{ row }">
          <button
            type="button"
            class="who"
            :aria-current="row.id === currentId || undefined"
          >
            <AppIcon
              :name="row.name"
              :url="row.icon_url"
            /><b>{{ row.name }}</b>
          </button>
        </template>
        <template #cell-scopes="{ row }">
          <span class="tags"><StatusTag
            v-for="t in tagsOf(row)"
            :key="t"
            :text="t"
            :dot="false"
          /></span>
        </template>
        <template #cell-status="{ row }">
          <StatusTag
            :kind="isOn(row) ? 'ok' : 'neutral'"
            :text="isOn(row) ? '启用' : '停用'"
          />
        </template>
        <template #cell-last_called_at="{ row }">
          <span class="time">{{ shortTime(row.last_called_at) }}</span>
        </template>
      </AdminTable>
    </AdminCard>
    <AppPanel
      v-if="current"
      ref="panel"
      :key="current.id"
      :app="current"
      :store="store"
      :done="replace"
      :icon="setIcon"
      :stale="load"
      :secret="rotated"
    />
    <CreateDrawer
      ref="drawer"
      :store="store"
      @created="created"
    />
    <SecretDialog ref="secrets" />
  </div>
</template>

<style scoped>
.cols { display: grid; grid-template-columns: minmax(0, 1fr) 600px; gap: 24px; align-items: start; }
.list:only-child { grid-column: 1 / -1; }
.tip { display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.who { max-width: 100%; padding: 0; border: 0; background: none; display: flex; align-items: center; gap: 12px; font: inherit; color: var(--ink); cursor: pointer; }
.who b { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 500; }
.tags { display: flex; flex-wrap: wrap; gap: 6px; }
.time { color: var(--ink2); }
@media (max-width: 1599px) {
  .cols { grid-template-columns: minmax(0, 1fr); }
}
</style>
