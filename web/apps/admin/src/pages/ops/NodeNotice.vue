<script setup lang="ts">
/** 一台服务器等待解锁或者正在同步时的说明。解锁口令只在服务器上输入，网页上没有输入框。 */
import type { MonitorCluster, MonitorClusterNode } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, StatusTag } from '../../components/common'
import { shortTime } from '../../format'
import CommandList from './CommandList.vue'
import { nodeState } from './nodes'

const props = defineProps<{ cluster: MonitorCluster; node: MonitorClusterNode }>()
const locked = computed(() => props.node.status === 'locked')
const primary = computed(() => props.cluster.nodes.find((n) => n.role === 'primary' && n.status === 'running'))
const booted = computed(() => (props.node.booted_at ? `${shortTime(props.node.booted_at)} 重启过。` : ''))
</script>

<template>
  <AdminCard
    :title="`${node.name} ${locked ? '等待解锁' : '正在同步'}`"
    role="status"
    padded
  >
    <template #head>
      <StatusTag v-bind="locked && primary ? { kind: 'warn', text: '现在没有备机' } : nodeState(cluster, node)" />
    </template>
    <p v-if="!locked">
      正在同步重启期间的差异数据{{ cluster.drbd?.sync_percent == null ? '' : `，已完成 ${Math.floor(cluster.drbd.sync_percent)}%` }}，完成后自动恢复为热备。
    </p>
    <template v-else>
      <p>{{ booted }}数据盘是加密的，要在 {{ node.name }} 上输入解锁口令，它才会重新加入集群。{{ primary ? `在这之前 ${primary.name} 照常服务，但没有备机。` : '' }}</p>
      <CommandList :items="[{ label: `在 ${node.name} 上执行`, command: 'imctl unlock' }]" />
    </template>
  </AdminCard>
</template>

<style scoped>
p { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink2); }
p + * { margin-top: 12px; }
</style>
