<script setup lang="ts">
/** 一条操作日志的详情；可以接着查同一个账号或同一个对象的其他记录。 */
import type { AuditLogEntry } from '@im/protocol'
import { computed, ref } from 'vue'
import { exactTime } from '../../format'
import { detailRows } from './detail'
import { ROLES, isPeople } from './logs'

const emit = defineEmits<{ actor: [entry: AuditLogEntry]; target: [entry: AuditLogEntry] }>()
const entry = ref<AuditLogEntry>()
const visible = ref(false)
function show(e: AuditLogEntry): void {
  entry.value = e
  visible.value = true
}
defineExpose({ show })

const more = computed(() => detailRows(entry.value?.detail))
/** 上面几项。sub 是编号、动作名这类对照用的小字：同名的人、改过名的对象靠它区分。 */
const main = computed(() => {
  const e = entry.value
  if (!e) return []
  return [
    { label: '时间', text: exactTime(e.at) },
    { label: '账号', text: e.actor_name, sub: e.actor_id ? `${isPeople(e.actor_role) ? '用户' : '应用'}编号 ${e.actor_id}` : '' },
    { label: '角色', text: ROLES[e.actor_role] ?? e.actor_role },
    { label: '操作', text: e.action_label, sub: e.action },
    { label: '对象', text: e.target_label || (e.target ? '' : '—'), sub: e.target },
    { label: '说明', text: e.summary },
    { label: '来源 IP', text: e.ip || '—' },
    { label: '日志编号', text: String(e.id) },
  ]
})
function go(what: 'actor' | 'target'): void {
  visible.value = false
  if (what === 'actor') emit('actor', entry.value!)
  else emit('target', entry.value!)
}
</script>

<template>
  <el-drawer
    v-model="visible"
    title="日志详情"
  >
    <!-- 换一条日志就整块重建，不沿用上一条的行 -->
    <template
      v-if="entry"
      :key="entry.id"
    >
      <dl>
        <div
          v-for="m in main"
          :key="m.label"
        >
          <dt>{{ m.label }}</dt>
          <dd>{{ m.text }}<small v-if="m.sub">{{ m.sub }}</small></dd>
        </div>
      </dl>
      <h3>详细信息</h3>
      <dl v-if="more.length">
        <div
          v-for="m in more"
          :key="m.key"
        >
          <dt :title="m.key">
            {{ m.label }}
          </dt>
          <dd>{{ m.text }}</dd>
        </div>
      </dl>
      <p v-else>
        这条日志没有更多内容。
      </p>
    </template>
    <template #footer>
      <el-button
        v-if="entry?.target"
        @click="go('target')"
      >
        只看这个对象的记录
      </el-button>
      <el-button @click="go('actor')">
        只看这个账号的操作
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
dl { margin: 0; display: flex; flex-direction: column; gap: 12px; font-size: 14px; line-height: 22px; }
dl > div { display: flex; gap: 16px; }
dt { flex: 0 0 104px; color: var(--ink3); overflow-wrap: anywhere; }
dd { flex: 1; min-width: 0; margin: 0; color: var(--ink); overflow-wrap: anywhere; white-space: pre-wrap; font-variant-numeric: tabular-nums; }
dd small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
h3 { margin: 24px 0 12px; padding-top: 20px; border-top: 1px solid var(--hl); font-size: 14px; line-height: 22px; font-weight: 700; }
p { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
</style>
