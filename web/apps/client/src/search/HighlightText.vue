<script setup lang="ts">
/**
 * 带高亮的文字（原型 Search 的 mark）：命中的小段是浅蓝底蓝字，其余原样。
 * 片段是纯文本，按小段渲染，不解析 HTML（search.md「命中片段与高亮」）。
 */
import type { HighlightPart } from '@im/core'

defineProps<{ parts: HighlightPart[] }>()
</script>

<template>
  <template
    v-for="(part, i) in parts"
    :key="i"
  >
    <mark v-if="part.hit">{{ part.text }}</mark>
    <template v-else>
      {{ part.text }}
    </template>
  </template>
</template>

<style scoped>
mark {
  padding: 0 2px;
  border-radius: 4px;
  background: var(--bl-bg);
  color: var(--link);
  font-weight: 500;
}
/* 自己的深蓝气泡里反过来：白底蓝字 */
.bub.my mark {
  background: var(--on-me);
  color: var(--me);
}
</style>
