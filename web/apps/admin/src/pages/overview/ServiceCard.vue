<script setup lang="ts">
/** 存储与服务：数据库、缓存、搜索、最近一次备份、证书到期。 */
import type { MonitorOverview } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, StatusTag } from '../../components/common'
import { fileSize, fullTime, shortTime } from '../../format'
import { BACKUP_KINDS, backupState } from '../ops/backups'
import type { State } from '../ops/nodes'
import { dataDisk, diskKind, num } from './kpis'
import RowList, { type Row } from './RowList.vue'
import { duration, uncounted } from './tasks'

const props = defineProps<{ overview: MonitorOverview }>()

const STORES: Record<string, State> = { ok: { kind: 'ok', text: '正常' }, degraded: { kind: 'warn', text: '不稳定' }, down: { kind: 'bad', text: '连不上' } }
const SEARCH: Record<string, State> = { green: { kind: 'ok', text: '正常' }, yellow: { kind: 'warn', text: '注意' }, red: { kind: 'bad', text: '异常' }, unavailable: { kind: 'bad', text: '连不上' } }
const unknown = (text: string): State => ({ kind: 'neutral', text })

const list = computed<(Row & { state: State })[]>(() => {
  const v = props.overview
  const { search, last_backup: backup } = v
  const main = dataDisk(v.host.disks)
  return [
    { key: 'mysql', icon: 'disk' as const, name: '数据库', tag: 'MySQL', note: `数据和索引 ${fileSize(v.mysql.used_bytes)}`, state: STORES[v.mysql.status] ?? unknown(v.mysql.status) },
    { key: 'redis', icon: 'ram' as const, name: '缓存', tag: 'Redis', note: `内存 ${fileSize(v.redis.used_bytes)}${v.redis.max_bytes ? `，上限 ${fileSize(v.redis.max_bytes)}` : ''}`, state: STORES[v.redis.status] ?? unknown(v.redis.status) },
    { key: 'search', icon: 'search' as const, name: '搜索', tag: 'Elasticsearch', note: `索引 ${fileSize(search.index_bytes)} · ${num(search.doc_count)} 条 · ${search.lag_seconds ? `落后 ${duration(search.lag_seconds)}` : uncounted(v) ? '不知道有没有落后' : '没有落后'}`, state: SEARCH[search.health] ?? unknown('没有启用') },
    ...v.host.disks.filter((d) => d !== main).map((d) => ({ key: d.mount, icon: 'disk' as const, name: `磁盘 ${d.mount}`, note: `已用 ${fileSize(d.used_bytes)}，共 ${fileSize(d.total_bytes)}`, state: { kind: diskKind(d.used_percent) ?? ('ok' as const), text: `已用 ${Math.round(d.used_percent)}%` } })),
    { key: 'backup', icon: 'download' as const, name: '最近一次备份', note: backup ? `${shortTime(backup.finished_at)} · ${BACKUP_KINDS[backup.kind] ?? backup.kind} · ${backup.status === 'failed' ? backup.error || '没有说明原因' : `新增 ${fileSize(backup.added_bytes)}`}` : '还没有收到备份记录', state: backup ? backupState(backup) : unknown('没有') },
    ...v.certs.map((c) => ({ key: c.name, icon: 'key' as const, name: c.label, note: `${fullTime(c.not_after).slice(0, 10)} 到期`, state: { kind: c.days_left < 7 ? ('bad' as const) : c.days_left < 30 ? ('warn' as const) : ('ok' as const), text: c.days_left < 0 ? '已经过期' : c.days_left ? `还有 ${c.days_left} 天` : '不到 1 天' } })),
  ]
})
</script>

<template>
  <AdminCard
    title="存储与服务"
    :sub="`服务端 ${overview.version}`"
  >
    <RowList
      v-slot="{ index }"
      :rows="list"
    >
      <StatusTag v-bind="list[index]!.state" />
    </RowList>
  </AdminCard>
</template>
