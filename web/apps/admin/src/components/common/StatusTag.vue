<script setup lang="ts">
/**
 * 状态标签（后台框架交付项）：状态色只表达状态——
 * ok 正常 / warn 待我处理 / bad 失败 / info 进行中 / neutral 其他。
 * 样子照原型的 .st：22 高、不带边框、前面一个圆点（dot 传 false 去掉）。
 */
const props = withDefaults(defineProps<{ kind?: 'ok' | 'warn' | 'bad' | 'info' | 'neutral'; text: string; dot?: boolean }>(), {
  kind: 'neutral',
  dot: true,
})
</script>

<template>
  <span
    class="status-tag"
    :class="`is-${props.kind}`"
  ><i v-if="props.dot" />{{ props.text }}</span>
</template>

<style scoped>
.status-tag { flex: none; display: inline-flex; align-items: center; gap: 6px; height: 22px; padding: 0 var(--s2); border-radius: var(--r-sm); font-size: 12px; font-weight: 500; line-height: 1; white-space: nowrap; vertical-align: middle; color: var(--neu-tx); background: var(--neu-bg); }
.status-tag i { flex: none; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.status-tag.is-ok { background: var(--ok-bg); color: var(--ok-tx); }
.status-tag.is-warn { background: var(--warn-bg); color: var(--warn-tx); }
.status-tag.is-bad { background: var(--bad-bg); color: var(--bad-tx); }
.status-tag.is-info { background: var(--info-bg); color: var(--info-tx); }
</style>
