<script setup lang="ts">
/** 备份策略（原型 AdminBackup）：由服务器上的 imctl 配置决定，这里只看。 */
import type { MonitorBackupListResponse } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard } from '../../components/common'
import { fileSize, shortTime } from '../../format'

const props = defineProps<{ backups: MonitorBackupListResponse }>()
const rows = computed(() => {
  const { policy: p, next_run_at: next } = props.backups
  if (!p) return []
  return [
    ['自动备份', p.times.length ? `每天 ${p.times.join('、')}` : '没有设置'],
    ['下一次', next ? shortTime(next) : '—'],
    ['保留', p.keep ? `最近 ${p.keep} 份` : '没有设置'],
    ['备份到', p.target || '—'],
    ['剩余空间', p.target_free_bytes == null ? '不知道' : fileSize(p.target_free_bytes)],
  ]
})
</script>

<template>
  <AdminCard
    title="备份策略"
    padded
  >
    <dl v-if="rows.length">
      <template
        v-for="[k, v] in rows"
        :key="k"
      >
        <dt>{{ k }}</dt>
        <dd>{{ v }}</dd>
      </template>
    </dl>
    <p>{{ rows.length ? '备份含数据库、文件和配置，备份文件同样加密；恢复需要恢复密钥。要改策略，在服务器上改 imctl 的配置。' : '还没有收到备份策略，由主机上的 imctl 和集群状态一起上报。' }}</p>
  </AdminCard>
</template>

<style scoped>
dl { margin: 0 0 12px; display: grid; grid-template-columns: 72px minmax(0, 1fr); gap: 8px 16px; font-size: 14px; line-height: 22px; }
dt { color: var(--ink3); }
dd { margin: 0; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
p { margin: 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
