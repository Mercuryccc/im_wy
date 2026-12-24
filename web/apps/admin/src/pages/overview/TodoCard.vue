<script setup lang="ts">
/** 待处理（原型 AdminOverview）：没有的不列。客户端升级没有“通知”接口，只能去看是哪几台。 */
import type { MonitorTodos } from '@im/protocol'
import { computed } from 'vue'
import { AdminCard } from '../../components/common'
import { num } from './kpis'
import RowList, { type Row } from './RowList.vue'

const props = defineProps<{ todos: MonitorTodos }>()
const emit = defineEmits<{ dead: [] }>()

const list = computed<(Row & { count: number; action: string; href?: string })[]>(() => {
  const t = props.todos
  return [
    { key: 'regs', icon: 'users' as const, name: '注册审核', note: '自助注册的账号审核通过后才能登录', count: t.pending_registrations, action: '去审核', href: '#/org/users' },
    { key: 'dead', icon: 'warn' as const, name: '失败的后台任务', note: '重试用完仍然失败，需要重新投递或者放弃', count: t.dead_tasks, action: '去处理' },
    { key: 'locked', icon: 'lock' as const, name: '已锁定账号', note: '连续输错密码被锁定，到时自动解锁', count: t.locked_users, action: '查看', href: '#/org/devices' },
    { key: 'old', icon: 'screen' as const, name: '客户端版本较旧的终端', note: '重新打开客户端时会提示更新', count: t.outdated_devices, action: '查看', href: '#/org/devices' },
  ].filter((r) => r.count > 0)
})
</script>

<template>
  <AdminCard
    title="待处理"
    :sub="list.length ? `${list.length} 项` : ''"
  >
    <p
      v-if="!list.length"
      class="empty"
    >
      现在没有要处理的
    </p>
    <RowList
      v-else
      v-slot="{ index }"
      :rows="list"
    >
      <span class="count">{{ num(list[index]!.count) }}</span>
      <el-button
        v-if="list[index]!.href"
        tag="a"
        :href="list[index]!.href"
      >
        {{ list[index]!.action }}
      </el-button>
      <el-button
        v-else
        @click="emit('dead')"
      >
        {{ list[index]!.action }}
      </el-button>
    </RowList>
  </AdminCard>
</template>

<style scoped>
.empty { margin: 0; padding: 32px 20px; font-size: 13px; line-height: 20px; color: var(--ink3); text-align: center; }
a.el-button { text-decoration: none; }
.count { flex: none; min-width: 18px; height: 18px; padding: 0 5px; box-sizing: border-box; border-radius: 9px; background: var(--mut); color: var(--mut-tx); font-size: 11px; font-weight: 500; line-height: 18px; text-align: center; font-variant-numeric: tabular-nums; }
</style>
