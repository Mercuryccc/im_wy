<script setup lang="ts">
/** 告警规则：条件是固定的，不能在后台改；打开时取一次。 */
import type { MonitorAlertRuleListResponse } from '@im/protocol'
import { ref, watch } from 'vue'
import { getAlertRules } from '../../api/monitor'
import { AdminTable, StatusTag, failResult, type ColumnDef } from '../../components/common'
import { TONES } from './tones'

const shown = defineModel<boolean>({ required: true })
const data = ref<MonitorAlertRuleListResponse>()
const loading = ref(false)
const columns: ColumnDef[] = [
  { prop: 'label', label: '告警', width: 176 },
  { prop: 'condition', label: '什么时候提醒', minWidth: 320, slot: true, tooltip: false },
  { prop: 'tone', label: '程度', width: 104, slot: true },
]

watch(shown, async (on) => {
  if (!on) return
  loading.value = true
  try {
    data.value = await getAlertRules()
  } catch (e) {
    failResult(e)
  } finally {
    loading.value = false
  }
})
</script>

<template>
  <el-dialog
    v-model="shown"
    title="告警规则"
    width="800px"
    align-center
  >
    <p>服务器每 30 秒检查一次，开始告警和恢复时各发一条消息给系统管理员{{ data?.recipients.length ? `：${data.recipients.map((r) => r.display_name).join('、')}` : '' }}。</p>
    <div class="list">
      <AdminTable
        :columns="columns"
        :rows="data?.items ?? []"
        :loading="loading"
        row-key="kind"
      >
        <template #cell-condition="{ row }">
          <span class="wrap">{{ row.condition }}<template v-if="row.bad_condition">；{{ row.bad_condition }}时改为“异常”</template></span>
        </template>
        <template #cell-tone="{ row }">
          <StatusTag v-bind="TONES[row.tone] ?? { text: row.tone }" />
        </template>
      </AdminTable>
    </div>
  </el-dialog>
</template>

<style scoped>
p { margin: 0 0 12px; font-size: 13px; line-height: 20px; }
.list { max-height: 60vh; overflow: auto; border: 1px solid var(--hl); border-radius: var(--r-ctl); }
.wrap { display: block; padding: 10px 0; white-space: normal; }
</style>
