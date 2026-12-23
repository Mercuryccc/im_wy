<script setup lang="ts">
/** 一项设置（原型的 .srow）：左边名称和说明，右边输入框或开关；warn 是要提醒的后果，换掉说明显示。 */
import MenuIcon from '../../components/MenuIcon.vue'

defineProps<{ title: string; desc: string; warn?: string; fixed?: boolean }>()
</script>

<template>
  <div class="row">
    <div class="text">
      <b>{{ title }}</b>
      <small
        v-if="warn"
        class="warn"
      ><MenuIcon
        name="warn"
        :size="14"
      />{{ warn }}</small>
      <small v-else>{{ desc }}</small>
    </div>
    <span
      v-if="fixed"
      class="fixed"
    ><MenuIcon
      name="lock"
      :size="12"
    />固定规则</span>
    <div
      v-else
      class="ctl"
    >
      <slot />
    </div>
  </div>
</template>

<style scoped>
.row { min-height: 65px; padding: 12px 20px; border-bottom: 1px solid var(--hl); display: flex; flex-wrap: wrap; align-items: center; gap: 8px 24px; }
.row:last-child { border-bottom: 0; }
/* 窄屏时右边放不下就换到下一行 */
.text { flex: 1 1 240px; min-width: 0; display: flex; flex-direction: column; }
b { font-size: 14px; line-height: 22px; font-weight: 500; color: var(--ink); }
small { font-size: 12px; line-height: 18px; color: var(--ink3); }
.warn { display: flex; gap: 6px; color: var(--warn-tx); }
.warn svg { flex: none; margin-top: 2px; }
.fixed { flex: none; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); display: inline-flex; align-items: center; gap: 4px; font-size: 12px; line-height: 18px; color: var(--tg-tx); }
.ctl { flex: none; margin-left: auto; display: flex; align-items: center; gap: 8px; }
.ctl :deep(.unit-input) { width: 120px; }
.ctl :deep(.unit-input .el-input__inner) { text-align: right; }
</style>
