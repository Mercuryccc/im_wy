<script setup lang="ts">
/**
 * 集群与备份（原型 AdminBackup；接口 docs/api/http/monitor.md「集群」「备份」）。只有系统管理员能看。
 * 只看不做：切换、解锁、备份、恢复和升级都在服务器上用 imctl 执行，这里列出命令。
 */
import { computed } from 'vue'
import { getCluster, listBackups } from '../../api/monitor'
import { AdminCard, AdminPage, NoteBar } from '../../components/common'
import { shortTime } from '../../format'
import { usePolling } from '../../usePolling'
import BackupCard from './BackupCard.vue'
import ClusterCard from './ClusterCard.vue'
import CommandList from './CommandList.vue'
import NodeNotice from './NodeNotice.vue'
import PolicyCard from './PolicyCard.vue'

const { data: got, failed: noCluster, at: clusterAt, load: loadCluster } = usePolling(getCluster, 30_000)
const { data: backups, failed: noBackups, at: backupsAt, load: loadBackups } = usePolling((signal) => listBackups(undefined, signal), 30_000)
const loading = computed(() => (!got.value && !noCluster.value) || (!backups.value && !noBackups.value))
const missing = computed(() => {
  const list = [{ what: '集群状态', at: clusterAt.value, failed: noCluster.value }, { what: '备份记录', at: backupsAt.value, failed: noBackups.value }].filter((x) => x.failed)
  const never = list.filter((x) => !x.at).map((x) => x.what).join('和')
  return [never && `${never}没有取到`, ...list.filter((x) => x.at).map((x) => `最新的${x.what}没有取到，下面是${shortTime(x.at)} 的`)].filter(Boolean).join('；')
})
/** 以前取到的不能当成现在的状态，和上报过期一样不带颜色。 */
const old = computed(() => noCluster.value && !got.value?.stale)
const cluster = computed(() => (got.value && old.value ? { ...got.value, stale: true } : got.value))
const commands = computed(() => [...(cluster.value?.commands ?? []), ...(backups.value?.commands ?? [])])
/** 等待解锁、正在同步的服务器；上报过期了的不说，那是以前的情况。 */
const notices = computed(() => (!cluster.value || cluster.value.stale ? [] : cluster.value.nodes.filter((n) => n.status === 'locked' || n.status === 'syncing')))

function retry(): void {
  if (noCluster.value) void loadCluster()
  if (noBackups.value) void loadBackups()
}
</script>

<template>
  <AdminPage
    title="集群与备份"
    desc="两台服务器主备运行，主机故障 2 分钟内由备机接管。这里查看集群状态和备份记录，操作在服务器上做。"
  >
    <NoteBar
      v-if="missing"
      kind="warn"
    >
      {{ missing }}。过一会儿会自动再取。
      <template #extra>
        <el-button
          size="small"
          @click="retry"
        >
          重试
        </el-button>
      </template>
    </NoteBar>
    <p
      v-if="loading"
      class="wait"
    >
      正在读取…
    </p>
    <div class="cols">
      <div class="col">
        <ClusterCard
          v-if="cluster"
          :cluster="cluster"
          :old="old"
        />
        <BackupCard
          v-if="backups"
          :first="backups"
        />
      </div>
      <div class="col">
        <NodeNotice
          v-for="n in notices"
          :key="n.name"
          :cluster="cluster!"
          :node="n"
        />
        <PolicyCard
          v-if="backups"
          :backups="backups"
        />
        <AdminCard
          v-if="commands.length"
          title="运维命令"
          sub="在服务器上执行，网页上不能操作"
          padded
        >
          <CommandList :items="commands" />
        </AdminCard>
      </div>
    </div>
  </AdminPage>
</template>

<style scoped>
.wait { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
.cols { display: grid; grid-template-columns: minmax(0, 1fr) 520px; align-items: start; gap: 24px; }
.col { min-width: 0; display: flex; flex-direction: column; gap: 24px; }
@media (max-width: 1679px) {
  .cols { grid-template-columns: minmax(0, 1fr) 400px; }
}
</style>
