<script setup lang="ts">
/**
 * 集群与备份（原型 AdminBackup；接口 docs/api/http/monitor.md「集群」「备份」）。只有系统管理员能看。
 * 只看不做：切换、解锁、备份、恢复和升级都在服务器上用 imctl 执行，这里列出命令。
 */
import { computed } from 'vue'
import { getCluster } from '../../api/monitor'
import { AdminCard, AdminPage, NoteBar } from '../../components/common'
import { usePolling } from '../../usePolling'
import ClusterCard from './ClusterCard.vue'
import CommandList from './CommandList.vue'
import NodeNotice from './NodeNotice.vue'

const { data: cluster, failed, load } = usePolling(getCluster, 30_000)
const commands = computed(() => cluster.value?.commands ?? [])
/** 等待解锁、正在同步的服务器；上报过期了的不说，那是以前的情况。 */
const notices = computed(() => (!cluster.value || cluster.value.stale ? [] : cluster.value.nodes.filter((n) => n.status === 'locked' || n.status === 'syncing')))
</script>

<template>
  <AdminPage
    title="集群与备份"
    desc="两台服务器主备运行，主机故障 2 分钟内由备机接管。这里查看集群状态和备份记录，操作在服务器上做。"
  >
    <NoteBar
      v-if="failed"
      kind="warn"
    >
      集群状态没有取到。过一会儿会自动再取。
      <template #extra>
        <el-button
          size="small"
          @click="load"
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
      </div>
      <div class="col">
        <NodeNotice
          v-for="n in notices"
          :key="n.name"
          :cluster="cluster!"
          :node="n"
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
