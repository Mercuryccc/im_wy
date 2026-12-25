<script setup lang="ts">
/** 带单位的整数输入框（原型的 .ipu）：填了范围外的数，离开输入框时改成最近的可用值，清空时改成 cleared，默认是最小值。 */
const value = defineModel<number>({ required: true })
withDefaults(defineProps<{ min: number; max: number; unit: string; label: string; prefix?: string; cleared?: number | 'min' }>(), { prefix: '', cleared: 'min' })
</script>

<template>
  <el-input-number
    v-model="value"
    class="unit-input"
    :min="min"
    :max="max"
    :precision="0"
    :controls="false"
    :value-on-clear="cleared"
    :aria-label="label"
  >
    <template
      v-if="prefix"
      #prefix
    >
      {{ prefix }}
    </template>
    <template #suffix>
      {{ unit }}
    </template>
  </el-input-number>
</template>

<style scoped>
.unit-input { width: 100%; }
.unit-input :deep(.el-input__wrapper) { padding: 1px 12px; }
.unit-input :deep(.el-input__inner) { text-align: left; font-variant-numeric: tabular-nums; }
.unit-input :deep(.el-input__suffix) { margin-left: 6px; }
.unit-input :deep(.el-input__prefix), .unit-input :deep(.el-input__suffix) { font-size: 13px; color: var(--ink3); }
</style>
