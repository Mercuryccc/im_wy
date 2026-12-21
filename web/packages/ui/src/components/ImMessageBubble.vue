<script setup lang="ts">
/**
 * 消息气泡：他人用 --bub，自己用 --me（品牌蓝的「自己的气泡」用法）。
 * 业务语义（消息类型、状态、撤回等）由聊天界面（im-web-main）在上层组装。
 */
withDefaults(defineProps<{ own?: boolean; time?: string }>(), {
  own: false,
  time: undefined,
})
</script>

<template>
  <div
    class="im-bubble-row"
    :class="{ 'is-own': own }"
  >
    <div class="im-bubble">
      <slot />
      <span
        v-if="time"
        class="im-bubble-time"
      >{{ time }}</span>
    </div>
  </div>
</template>

<style scoped>
.im-bubble-row {
  display: flex;
  justify-content: flex-start;
}

.im-bubble-row.is-own {
  justify-content: flex-end;
}

.im-bubble {
  max-width: min(560px, 78%);
  padding: var(--s2) var(--s3);
  border-radius: var(--r-bub);
  background: var(--bub);
  color: var(--ink);
  white-space: pre-wrap;
  word-break: break-word;
}

.is-own .im-bubble {
  background: var(--me);
  color: var(--on-me);
}

.im-bubble-time {
  display: block;
  margin-top: var(--s1);
  font-size: 12px;
  line-height: 16px;
  color: var(--ink4);
}

.is-own .im-bubble-time {
  color: var(--on-me);
  opacity: 0.72;
}
</style>
