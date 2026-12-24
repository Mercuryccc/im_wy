<script setup lang="ts">
/**
 * 集群与备份（原型 AdminBackup；接口 docs/api/http/monitor.md「集群」「备份」）。只有系统管理员能看。
 * 只看不做：切换、解锁、备份、恢复和升级都在服务器上用 imctl 执行，这里列出命令。
 */
import { computed } from 'vue'
import { getCluster, listBackups } from '../../api/monitor'
import { AdminCard, AdminPage, NoteBar } from '../../components/common'
import { usePolling } from '../../usePolling'
import BackupCard from './BackupCard.vue'
import ClusterCard from './ClusterCard.vue'
import CommandList from './CommandList.vue'
import NodeNotice from './NodeNotice.vue'
import PolicyCard from './PolicyCard.vue'

const { data: cluster, failed: noCluster, load: loadCluster } = usePolling(getCluster, 30_000)
const { data: backups, failed: noBackups, load: loadBackups } = usePolling(() => listBackups(), 30_000)
const missing = computed(() => [noCluster.value && '集群状态', noBackups.value && '备份记录'].filter(Boolean).join('和'))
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
      {{ missing }}没有取到。过一会儿会自动再取。
      <template #extra>
        <el-button
          size="small"
          @click="retry"
        >
          重试
        </el-button>
      </template>
    </NoteBar>
    <div class="cols">
      <div class="col">
        <ClusterCard
          v-if="cluster"
          :cluster="cluster"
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
.cols { display: grid; grid-template-columns: minmax(0, 1fr) 520px; align-items: start; gap: 24px; }
.col { min-width: 0; display: flex; flex-direction: column; gap: 24px; }
@media (max-width: 1679px) {
  .cols { grid-template-columns: minmax(0, 1fr) 400px; }
}
</style>
