<script setup lang="ts">
/** 从备份恢复的步骤：恢复只能在服务器上执行，这里给出选中的那份备份的命令。 */
import type { MonitorBackup } from '@im/protocol'
import { computed } from 'vue'
import { fileSize, shortTime } from '../../format'
import CommandList from './CommandList.vue'
import { BACKUP_KINDS } from './backups'
import { parseGuide } from './guide'

const props = defineProps<{ guide: string }>()
const backup = defineModel<MonitorBackup>()
const blocks = computed(() => parseGuide(props.guide).filter((b, i) => i > 0 || b.kind !== 'h')) // 第一个标题和弹窗的一样
const commands = computed(() => {
  const b = backup.value
  if (!b?.snapshot_id) return []
  const size = `新增 ${fileSize(b.added_bytes)}${b.verified ? ' · 已校验' : ''}`
  return [{ label: `${shortTime(b.started_at)} 的备份`, note: `${BACKUP_KINDS[b.kind] ?? b.kind} · ${size}`, command: `imctl restore ${b.snapshot_id}` }]
})
</script>

<template>
  <el-dialog
    :model-value="!!backup"
    title="从备份恢复"
    width="640px"
    align-center
    @update:model-value="backup = undefined"
  >
    <CommandList :items="commands" />
    <component
      :is="b.kind === 'h' ? 'h3' : 'p'"
      v-for="(b, i) in blocks"
      :key="i"
      :class="b.kind"
    >
      <component
        :is="p.code ? 'code' : 'span'"
        v-for="(p, k) in b.parts"
        :key="k"
      >
        {{ p.text }}
      </component>
    </component>
    <p class="old">
      恢复过数据以后，这里可能还列着服务器上已经删掉的旧备份；命令提示找不到快照时，换一份更新的。
    </p>
  </el-dialog>
</template>

<style scoped>
h3, p { margin: 12px 0 0; font-size: 14px; line-height: 22px; }
.old { color: var(--ink3); font-size: 13px; line-height: 20px; }
.li { margin-top: 8px; padding-left: 24px; counter-increment: step; position: relative; }
.li::before { content: counter(step) '.'; position: absolute; left: 4px; color: var(--ink3); }
code { padding: 1px 4px; border-radius: 4px; background: var(--gs); font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 13px; }
</style>
