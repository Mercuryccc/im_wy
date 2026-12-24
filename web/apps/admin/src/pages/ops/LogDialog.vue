<script setup lang="ts">
/** 一次备份的详情和 imctl 日志的最后 100 行，打开时才取。 */
import type { MonitorBackup } from '@im/protocol'
import { ref, watch } from 'vue'
import { getBackup } from '../../api/monitor'
import { NoteBar, failResult } from '../../components/common'
import { fileSize, fullTime, shortTime } from '../../format'
import { BACKUP_KINDS } from './backups'

const backup = defineModel<MonitorBackup>()
const full = ref<MonitorBackup>()
const loading = ref(false)

watch(backup, async (b) => {
  full.value = undefined
  if (!b) return
  loading.value = true
  try {
    const got = await getBackup(b.id)
    if (backup.value === b) full.value = got
  } catch (e) {
    if (backup.value === b) failResult(e)
  } finally {
    if (backup.value === b) loading.value = false
  }
})
</script>

<template>
  <el-dialog
    :model-value="!!backup"
    :title="backup ? `${shortTime(backup.started_at)} 的备份` : '备份'"
    width="800px"
    align-center
    @update:model-value="backup = undefined"
  >
    <div v-loading="loading">
      <p v-if="backup">
        {{ BACKUP_KINDS[backup.kind] ?? backup.kind }} · {{ backup.host }} · {{ backup.finished_at ? `${fullTime(backup.finished_at)} 结束` : '还在进行' }}{{ backup.total_bytes ? ` · 总量 ${fileSize(backup.total_bytes)}` : '' }}{{ backup.snapshot_id ? ` · 快照 ${backup.snapshot_id}` : '' }}
      </p>
      <NoteBar
        v-if="backup?.error"
        kind="bad"
      >
        {{ backup.error }}
      </NoteBar>
      <pre
        tabindex="0"
        aria-label="日志"
      >{{ full ? full.log_tail || '没有日志' : loading ? '正在读取…' : '日志没有取到' }}</pre>
    </div>
  </el-dialog>
</template>

<style scoped>
p { margin: 0 0 12px; font-size: 13px; line-height: 20px; color: var(--ink2); }
pre { max-height: 50vh; margin: 12px 0 0; padding: 12px; border: 1px solid var(--hl); border-radius: var(--r-ctl); background: var(--th); font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 12px; line-height: 18px; white-space: pre-wrap; overflow-wrap: anywhere; overflow-y: auto; }
</style>
