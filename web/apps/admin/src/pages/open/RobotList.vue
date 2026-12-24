<script setup lang="ts">
/** 全部群的机器人（原型 AdminApps 的“群机器人”页签）：系统管理员只能停用和启用，添加和修改在群设置里。 */
import type { RobotAdminItem } from '@im/protocol'
import { computed, onMounted, ref, watch } from 'vue'
import { listRobots, switchRobot } from '../../api/open'
import { AdminCard, AdminTable, CursorPagination, StatusTag, confirmDanger, failResult, okResult, useCursorPages, type ColumnDef } from '../../components/common'
import PersonCell from '../org/PersonCell.vue'
import AppIcon from './AppIcon.vue'
import { ROBOT_FORMATS, isOn } from './apps'
import FootNote from './FootNote.vue'

/** 机器人有几个；一页列不完时不知道，是 undefined。 */
const emit = defineEmits<{ count: [n?: number] }>()

const columns: ColumnDef[] = [
  { prop: 'name', label: '机器人', minWidth: 176, slot: true },
  { prop: 'conv', label: '所在群', minWidth: 176, slot: true },
  { prop: 'by', label: '添加人', width: 124, slot: true },
  { prop: 'format', label: '消息格式', width: 136, slot: true },
  { prop: 'today_count', label: '今日推送', width: 96, align: 'right', slot: true },
  { prop: 'status', label: '状态', width: 176, slot: true, tooltip: false },
  { prop: 'ops', label: '操作', width: 176, align: 'right', fixed: 'right', slot: true, tooltip: false },
]
const busy = ref(0)
const { rows, page, hasNext, loading, failed, first, next, prev, update } = useCursorPages<RobotAdminItem>(listRobots)
onMounted(first)

const shown = computed(() => rows.value.map((r) => ({ ...r, id: r.robot.id })))
const total = computed(() => (page.value > 1 || hasNext.value || loading.value || failed.value ? undefined : shown.value.length))
const summary = computed(() => (total.value ? `${total.value} 个，${shown.value.filter((r) => isOn(r.robot)).length} 个启用` : ''))
watch(total, (n) => emit('count', n))

/** 群里自己停用的也能由管理员停用：不用先恢复推送，群里就不能自己启用了。 */
async function toggle({ robot, conv }: RobotAdminItem, on: boolean): Promise<void> {
  const [verb, now] = isOn(robot) ? ['停用', '立即停止推送，群主和群管理员不能自己启用'] : ['禁止启用', '机器人现在已经停用，确认后群主和群管理员不能自己启用']
  if (!on && !(await confirmDanger(`${verb}“${conv.name}”里的“${robot.name}”？`, { title: `${verb}群机器人`, detail: `${now}；配置和推送地址保留，可以随时在这里启用。该操作会写入操作日志。`, confirmText: verb }))) return
  busy.value = robot.id
  try {
    const saved = await switchRobot(robot.id, on)
    update((r) => (r.robot.id === saved.id ? { ...r, robot: saved } : r))
    okResult(on ? `已启用“${robot.name}”` : `已${verb}“${robot.name}”`)
  } catch (e) {
    failResult(e)
    await first()
  } finally {
    busy.value = 0
  }
}
</script>

<template>
  <AdminCard
    class="robots"
    title="群机器人"
    :sub="summary"
  >
    <AdminTable
      :columns="columns"
      :rows="shown"
      :loading="loading"
      :empty-text="failed ? '没有取到群机器人' : '还没有群添加机器人'"
    >
      <template #cell-name="{ row }">
        <span class="named"><AppIcon
          :name="row.robot.name"
          robot
        /><span>{{ row.robot.name }}</span></span>
      </template>
      <template #cell-conv="{ row }">
        <span class="named near"><AppIcon
          :name="row.conv.name"
          :size="20"
        /><span>{{ row.conv.name }}</span></span>
      </template>
      <template #cell-by="{ row }">
        <PersonCell
          class="near"
          :name="row.robot.created_by.display_name"
          :size="20"
        />
      </template>
      <template #cell-format="{ row }">
        <span class="soft">{{ ROBOT_FORMATS[row.robot.format] ?? row.robot.format }}</span>
      </template>
      <template #cell-today_count="{ row }">
        {{ row.today_count || '—' }}
      </template>
      <template #cell-status="{ row }">
        <StatusTag
          :kind="isOn(row.robot) ? 'ok' : 'neutral'"
          :text="isOn(row.robot) ? '启用' : '停用'"
        /><small v-if="!isOn(row.robot)">{{ row.robot.disabled_by_admin ? '管理员停用' : '群里停用' }}</small>
      </template>
      <template #cell-ops="{ row }">
        <el-button
          v-if="!isOn(row.robot) && !row.robot.disabled_by_admin"
          size="small"
          :disabled="!!busy || loading"
          :aria-label="`禁止启用 ${row.robot.name}`"
          @click="toggle(row, false)"
        >
          禁止启用
        </el-button>
        <el-button
          size="small"
          :disabled="!!busy || loading"
          :aria-label="`${isOn(row.robot) ? '停用' : '启用'} ${row.robot.name}`"
          @click="toggle(row, !isOn(row.robot))"
        >
          {{ isOn(row.robot) ? '停用' : '启用' }}
        </el-button>
      </template>
    </AdminTable>
    <template #foot>
      <FootNote>机器人用 Webhook 地址推送，兼容企业微信和钉钉的消息格式；地址只在添加和重置时显示一次，在群设置里重置。</FootNote>
      <CursorPagination
        v-if="page > 1 || hasNext"
        class="pages"
        :page="page"
        :has-next="hasNext"
        :loading="loading"
        @prev="prev"
        @next="next"
      />
    </template>
  </AdminCard>
</template>

<style scoped>
.named { min-width: 0; display: flex; align-items: center; gap: 12px; }
.named > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.near { gap: 8px; }
.near :deep(b) { font-weight: 400; }
.soft { color: var(--ink2); }
small { margin-left: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.robots :deep(td .el-button + .el-button) { margin-left: 8px; }
.pages { flex: 1; }
</style>
