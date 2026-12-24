<script setup lang="ts">
/** 在服务器上执行的命令：只展示，可以复制。 */
import type { MonitorCommandHint } from '@im/protocol'
import { failResult, okResult } from '../../components/common'

defineProps<{ items: MonitorCommandHint[] }>()

async function copy(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    okResult('已复制')
  } catch {
    failResult('剪贴板用不了，请选中命令手动复制')
  }
}
</script>

<template>
  <ul>
    <li
      v-for="c in items"
      :key="c.command"
    >
      <span>{{ c.label }}<small v-if="c.note">{{ c.note }}</small></span>
      <div class="line">
        <code>{{ c.command }}</code>
        <el-button
          size="small"
          :aria-label="`复制 ${c.command}`"
          @click="copy(c.command)"
        >
          复制
        </el-button>
      </div>
    </li>
  </ul>
</template>

<style scoped>
ul { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 12px; }
span { font-size: 13px; line-height: 20px; }
small { margin-left: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.line { margin-top: 4px; padding: 4px 4px 4px 12px; border: 1px solid var(--hl); border-radius: var(--r-ctl); background: var(--th); display: flex; align-items: center; gap: 8px; }
code { flex: 1; min-width: 0; font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 13px; line-height: 20px; overflow-wrap: anywhere; }
</style>
