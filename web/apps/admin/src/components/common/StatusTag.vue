<script setup lang="ts">
/**
 * 状态标签（后台框架交付项）：状态色只表达状态——
 * ok 正常 / warn 待我处理 / bad 失败 / info 进行中 / neutral 其他。
 * 颜色全部来自设计令牌（tokens.css 的 --ok/--warn/--bad/--info 系列）。
 */
const props = withDefaults(defineProps<{ kind?: 'ok' | 'warn' | 'bad' | 'info' | 'neutral'; text: string }>(), {
  kind: 'neutral',
})
</script>

<template>
  <span
    class="status-tag"
    :class="`is-${props.kind}`"
  >{{ text }}</span>
</template>

<style scoped>
.status-tag {
  display: inline-block;
  padding: 2px var(--s2);
  border-radius: var(--r-sm);
  font-size: 12px;
  line-height: 18px;
  border: 1px solid var(--hl);
  color: var(--ink2);
  background: var(--gs);
}
.status-tag.is-ok { background: var(--ok-bg); border-color: var(--ok-ln); color: var(--ok-tx); }
.status-tag.is-warn { background: var(--warn-bg); border-color: var(--warn-ln); color: var(--warn-tx); }
.status-tag.is-bad { background: var(--bad-bg); border-color: var(--bad-ln); color: var(--bad-tx); }
.status-tag.is-info { background: var(--info-bg); border-color: var(--info-ln); color: var(--info-tx); }
</style>
