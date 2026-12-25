<script setup lang="ts">
/** 接入的系统（原型 AdminDirSync 最下面）：能力里有“单点登录”的应用，含停用的。 */
import type { OpenVisibleScope, SSOConnectedApp } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, AdminTable, StatusTag, type ColumnDef } from '../../components/common'
import AppIcon from './AppIcon.vue'
import { isOn } from './apps'
import FootNote from './FootNote.vue'
import MoreLink from './MoreLink.vue'

const props = defineProps<{ apps: SSOConnectedApp[] }>()

const columns: ColumnDef[] = [
  { prop: 'name', label: '系统', minWidth: 200, slot: true },
  { prop: 'protocol', label: '协议', width: 96, slot: true, tooltip: false },
  { prop: 'address', label: 'Client ID / 服务地址', minWidth: 280, slot: true },
  { prop: 'scope', label: '可登录范围', minWidth: 200, slot: true },
  { prop: 'today_logins', label: '今日登录', width: 104, align: 'right' },
  { prop: 'status', label: '状态', width: 112, slot: true, tooltip: false },
]
const rows = computed(() => props.apps.map((a) => ({ ...a, id: a.app.id })))
const scopeOf = (s: OpenVisibleScope): string => (s.all ? '全部人员' : [...(s.depts ?? []).map((d) => d.name), ...(s.users ?? []).map((u) => u.display_name)].join('、') || '—')
</script>

<template>
  <AdminCard
    class="systems"
    title="接入的系统"
    :sub="apps.length ? `${apps.length} 个` : ''"
  >
    <template #head>
      <MoreLink to="/open/apps">
        在“应用与机器人”登记
      </MoreLink>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      empty-text="还没有接入系统"
    >
      <template #cell-name="{ row }">
        <span class="named"><AppIcon
          :name="row.app.name"
          :url="row.icon_url"
        /><span>{{ row.app.name }}</span></span>
      </template>
      <template #cell-protocol="{ row }">
        <StatusTag
          :text="row.protocol.toUpperCase()"
          :dot="false"
        />
      </template>
      <template #cell-address="{ row }">
        <code>{{ row.client_id ?? row.service_url }}</code>
      </template>
      <template #cell-scope="{ row }">
        {{ scopeOf(row.visible_scope) }}
      </template>
      <template #cell-status="{ row }">
        <StatusTag
          :kind="isOn(row) ? 'ok' : 'neutral'"
          :text="isOn(row) ? '启用' : '停用'"
        />
      </template>
    </AdminTable>
    <template #foot>
      <FootNote>在“应用与机器人”里登记应用并勾选“单点登录”后会出现在这里。</FootNote>
    </template>
  </AdminCard>
</template>

<style scoped>
.named { min-width: 0; display: flex; align-items: center; gap: 12px; }
.named > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
code { font-family: 'Cascadia Mono', Consolas, monospace; font-size: 13px; }
</style>
