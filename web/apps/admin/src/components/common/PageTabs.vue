<script setup lang="ts" generic="Key extends string">
/** 页签（原型后台页面的 .tabs）：v-model 是当前页签；count 是后面的数字，todo 表示要处理的（蓝底，为 0 时不显示）。 */
defineProps<{ tabs: Array<{ key: Key; label: string; count?: number; todo?: boolean }>; label?: string }>()
const current = defineModel<Key>({ required: true })
</script>

<template>
  <div
    class="tabs"
    role="tablist"
    :aria-label="label"
  >
    <button
      v-for="t in tabs"
      :key="t.key"
      type="button"
      role="tab"
      :aria-selected="t.key === current"
      @click="current = t.key"
    >
      {{ t.label }}<span
        v-if="t.count !== undefined && (t.count || !t.todo)"
        class="count"
        :class="{ 'is-todo': t.todo }"
      >{{ t.count }}</span>
    </button>
  </div>
</template>

<style scoped>
.tabs { display: flex; gap: 28px; border-bottom: 1px solid var(--hl); }
.tabs button { position: relative; height: 44px; padding: 0; border: 0; background: none; display: inline-flex; align-items: center; gap: 8px; font: inherit; font-size: 14px; color: var(--ink2); white-space: nowrap; cursor: pointer; }
.tabs [aria-selected='true'] { color: var(--ink); font-weight: 500; }
.tabs [aria-selected='true']::after { content: ''; position: absolute; left: 0; right: 0; bottom: -1px; height: 2px; border-radius: 2px; background: var(--link); }
.count { min-width: 18px; height: 18px; padding: 0 5px; border-radius: 9px; background: var(--mut); color: var(--mut-tx); font-size: 11px; font-weight: 500; line-height: 18px; text-align: center; font-variant-numeric: tabular-nums; }
.count.is-todo { background: var(--bl); color: var(--on-bl); }
</style>
