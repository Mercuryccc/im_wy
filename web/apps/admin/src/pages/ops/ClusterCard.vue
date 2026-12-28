<script setup lang="ts">
/** 集群状态（原型 AdminBackup 的 .topo）：两台服务器、中间的数据同步、下面的仲裁机。 */
import type { MonitorCluster, MonitorClusterNode } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard, NoteBar, StatusTag } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { shortTime } from '../../format'
import { ROLES, nodeState, quorumState, syncState, uptime, type State } from './nodes'

/** old：cluster 是以前取到的，页面上方已经写明，这里只是不再用颜色表示现在的状态。 */
const props = defineProps<{ cluster: MonitorCluster; old?: boolean }>()

const primary = computed(() => props.cluster.nodes.find((n) => n.role === 'primary'))
const sync = computed<State>(() => (props.cluster.stale ? { ...syncState(props.cluster), kind: 'neutral' } : syncState(props.cluster)))
const quorum = computed(() => quorumState(props.cluster))
const ready = computed<State>(() => {
  if (props.cluster.stale) return { kind: 'neutral', text: '不知道现在能不能切换' }
  return props.cluster.switchover_ready ? { kind: 'ok', text: '可以切换' } : { kind: 'warn', text: '备机没有就绪，不能切换' }
})

/** 服务只在主机上运行，备机上没有容器。 */
function detail(n: MonitorClusterNode): string {
  const { containers_up: up, containers_total: all } = n
  return [
    n.role === 'primary' && all > 0 && (up === all ? `${all} 个服务容器正常` : `${all} 个服务容器里只有 ${up} 个正常`),
    `IPMI ${n.fencing_ready ? '就绪' : '不可用'}`,
    uptime(n),
    n.version && `版本 ${n.version}`,
  ].filter(Boolean).join(' · ')
}
</script>

<template>
  <AdminCard title="集群状态">
    <template
      v-if="cluster.vip"
      #head
    >
      <span class="vip">虚拟 IP <b>{{ cluster.vip }}</b>{{ primary ? ` · 当前在 ${primary.name}` : '' }}</span>
    </template>
    <p
      v-if="!cluster.reported"
      class="empty"
    >
      还没有收到集群状态。装好双机以后，由主机上的 imctl 每分钟上报一次。
    </p>
    <template v-else>
      <div class="body">
        <NoteBar
          v-if="cluster.stale && !old"
          kind="warn"
        >
          超过 3 分钟没有收到集群状态，下面是{{ shortTime(cluster.collected_at) }} 的。请到主机上看 imctl agent 有没有在运行。
        </NoteBar>
        <NoteBar
          v-else-if="!cluster.stale && !cluster.redundant"
          kind="bad"
        >
          现在没有冗余：{{ cluster.issues.join('；') }}。这时主机再出故障，服务会中断。
        </NoteBar>
        <div class="topo">
          <template
            v-for="(n, i) in cluster.nodes"
            :key="n.name"
          >
            <div
              v-if="i === 1"
              class="link"
              :class="[sync.kind, { back: primary === n }]"
            >
              <svg
                width="100%"
                height="14"
                viewBox="0 0 160 14"
                preserveAspectRatio="none"
                aria-hidden="true"
              ><path
                d="M2 7h152M146 2l8 5-8 5"
                fill="none"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
                vector-effect="non-scaling-stroke"
              /></svg>{{ sync.text }}
            </div>
            <div
              class="node"
              :class="nodeState(cluster, n).kind"
            >
              <div class="name">
                <span class="tile"><MenuIcon name="server" /></span><b>{{ n.name }}</b><i v-if="ROLES[n.role]">{{ ROLES[n.role] }}</i>
              </div>
              <span class="addr">{{ n.addr }}</span>
              <StatusTag v-bind="nodeState(cluster, n)" />
              <small>{{ detail(n) }}</small>
            </div>
          </template>
        </div>
        <div
          v-if="cluster.nodes.length === 2"
          class="ties"
          aria-hidden="true"
        >
          <i /><i /><i />
        </div>
        <div class="witness">
          <span class="tile"><MenuIcon name="scale" /></span><b>仲裁机</b><span class="addr">{{ cluster.quorum?.addr }}</span><StatusTag v-bind="quorum" />
          <small>同时连到两台服务器，防止两台同时当主机</small>
        </div>
        <p class="tip">
          <MenuIcon
            name="info"
            :size="16"
          />主机断电或宕机时，仲裁机和备机确认后通过 IPMI 关掉故障机，再由备机接管虚拟 IP；已确认收到的消息不丢。
        </p>
      </div>
      <div class="switch">
        <div>
          <b>计划内主备切换</b>
          <small>维护主机时在服务器上执行 imctl switchover：服务约中断 1–2 分钟，客户端自动重连。只有备机已解锁且同步完成时才能切换。</small>
        </div>
        <StatusTag v-bind="ready" />
      </div>
    </template>
  </AdminCard>
</template>

<style scoped>
.vip { font-size: 13px; line-height: 20px; color: var(--ink2); white-space: nowrap; font-variant-numeric: tabular-nums; }
.vip b { font-weight: 500; color: var(--ink); }
.empty { margin: 0; padding: 48px 20px; font-size: 13px; line-height: 20px; color: var(--ink3); text-align: center; }
.body { padding: 16px 20px 20px; display: flex; flex-direction: column; gap: 16px; }
.topo { display: grid; grid-template-columns: minmax(0, 1fr) minmax(120px, 200px) minmax(0, 1fr); align-items: stretch; }
.node { min-width: 0; padding: 16px; border: 1px solid var(--card-ln); border-radius: var(--r-card); background: var(--th); display: flex; flex-direction: column; align-items: flex-start; gap: 8px; }
.node.warn { border-color: var(--warn-ln); background: var(--warn-bg); }
.node.bad { border-color: var(--bad-ln); background: var(--bad-bg); }
.name { align-self: stretch; display: flex; align-items: center; gap: 8px; }
.name b { font-size: 15px; line-height: 22px; font-weight: 700; }
.name i { flex: none; margin-left: auto; height: 18px; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 11px; font-style: normal; line-height: 18px; }
.tile { flex: none; width: 28px; height: 28px; border-radius: var(--r-ctl-sm); background: var(--card); box-shadow: inset 0 0 0 1px var(--hl); color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; }
.addr { font-size: 13px; line-height: 20px; color: var(--ink2); font-variant-numeric: tabular-nums; }
small { font-size: 12px; line-height: 18px; color: var(--ink3); }
.node.warn small, .node.bad small { color: var(--ink2); }
.link { align-self: center; padding: 0 12px; display: flex; flex-direction: column; align-items: center; gap: 6px; font-size: 12px; line-height: 18px; font-weight: 500; text-align: center; color: var(--ink3); }
.link.ok { color: var(--ok-tx); }
.link.info { color: var(--info-tx); }
.link.warn { color: var(--warn-tx); }
/* 数据总是从主机同步到备机，切换以后箭头反过来 */
.link.back svg { transform: scaleX(-1); }
.link.warn path { stroke-dasharray: 5 4; }
/* 两台服务器到仲裁机的虚线：填在上下两块之间的空里，两边从卡片中间下来，中间一竖接到仲裁机 */
.ties { --ln: 1px dashed var(--ink4); position: relative; height: 36px; margin: -16px 0; display: grid; grid-template-columns: minmax(0, 1fr) minmax(120px, 200px) minmax(0, 1fr); }
.ties i { height: 18px; box-sizing: border-box; border-bottom: var(--ln); }
.ties i:first-child { margin-left: 50%; border-left: var(--ln); }
.ties i:last-child { margin-right: 50%; border-right: var(--ln); }
.ties::after { content: ''; position: absolute; left: 50%; top: 18px; bottom: 0; border-left: var(--ln); }
.witness { align-self: center; max-width: 100%; box-sizing: border-box; padding: 10px 16px; border: 1px solid var(--card-ln); border-radius: var(--r-card); background: var(--th); display: flex; flex-wrap: wrap; align-items: center; gap: 4px 10px; }
.witness b { font-size: 14px; line-height: 22px; font-weight: 500; }
.tip { margin: 0; display: flex; align-items: flex-start; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.tip svg { flex: none; margin-top: 1px; }
.switch { padding: 16px 20px; border-top: 1px solid var(--hl); display: flex; align-items: center; justify-content: space-between; gap: 24px; }
.switch b, .switch small { display: block; }
.switch b { font-size: 14px; line-height: 22px; font-weight: 500; }
/* 窄窗口：中间让出来，主机名不折行 */
@media (max-width: 1439px) {
  .topo, .ties { grid-template-columns: minmax(0, 1fr) 120px minmax(0, 1fr); }
}
</style>
