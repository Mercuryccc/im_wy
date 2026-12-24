<script setup lang="ts">
/** 服务器集群（原型 AdminOverview 右边的卡片）：两台服务器、仲裁机和虚拟 IP。只看状态，操作在服务器上做。 */
import type { MonitorCluster } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, StatusTag } from '../../components/common'
import { ROLES, nodeState, quorumState, syncState, uptime, type State } from '../ops/nodes'
import RowList, { type Row } from './RowList.vue'

const props = defineProps<{ cluster: MonitorCluster }>()

const sub = computed(() => {
  const c = props.cluster
  if (!c.reported) return ''
  return c.stale ? '超过 3 分钟没有更新' : c.redundant ? '双机热备 · 仲裁在线' : '没有冗余'
})
const list = computed<(Row & { state: State })[]>(() => {
  const c = props.cluster
  const primary = c.nodes.find((n) => n.role === 'primary')
  return [
    ...c.nodes.map((n) => ({ key: n.name, icon: 'server' as const, name: n.name, tag: ROLES[n.role], note: [n.addr, n.role === 'standby' ? syncState(c).text : uptime(n)].filter(Boolean).join(' · '), state: nodeState(c, n) })),
    { key: '仲裁机', icon: 'scale' as const, name: '仲裁机', note: [c.quorum?.addr, c.quorum?.name].filter(Boolean).join(' · '), state: quorumState(c) },
    { key: '虚拟 IP', icon: 'link' as const, name: '虚拟 IP', note: [c.vip, primary?.name].filter(Boolean).join(' → '), state: { kind: c.stale ? ('neutral' as const) : primary?.status === 'running' ? ('ok' as const) : ('bad' as const), text: primary?.status === 'running' ? '已绑定' : '没有主机' } },
  ]
})
</script>

<template>
  <AdminCard
    title="服务器集群"
    :sub="sub"
  >
    <template #head>
      <router-link
        to="/ops/backup"
        class="more"
      >
        集群与备份
      </router-link>
    </template>
    <p
      v-if="!cluster.reported"
      class="empty"
    >
      还没有收到集群状态。装好双机以后，由主机上的 imctl 每分钟上报一次。
    </p>
    <RowList
      v-else
      v-slot="{ index }"
      :rows="list"
    >
      <StatusTag v-bind="list[index]!.state" />
    </RowList>
  </AdminCard>
</template>

<style scoped>
.empty { margin: 0; padding: 32px 20px; font-size: 13px; line-height: 20px; color: var(--ink3); text-align: center; }
.more { padding: 0 8px; font-size: 13px; line-height: 28px; font-weight: 500; color: var(--link); text-decoration: none; }
</style>
