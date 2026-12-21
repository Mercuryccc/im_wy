<script setup lang="ts">
/**
 * 错误/状态提示：状态色只表达状态（ok/warn/bad/info），不做装饰。
 * 失败（bad）用 role="alert" 让读屏立即播报。
 */
const props = defineProps<{
  kind: 'ok' | 'warn' | 'bad' | 'info'
  text: string
}>()

const ROLE = {
  ok: 'status',
  warn: 'status',
  bad: 'alert',
  info: 'status',
} as const
</script>

<template>
  <div
    class="im-alert"
    :class="`is-${props.kind}`"
    :role="ROLE[props.kind]"
  >
    {{ text }}
  </div>
</template>

<style scoped>
.im-alert {
  padding: var(--s2) var(--s3);
  border-radius: var(--r-ctl-sm);
  border: 1px solid var(--sheet-ln);
  font-size: 13px;
  line-height: 18px;
}

.im-alert.is-ok {
  background: var(--ok-bg);
  border-color: var(--ok-ln);
  color: var(--ok-tx);
}

.im-alert.is-warn {
  background: var(--warn-bg);
  border-color: var(--warn-ln);
  color: var(--warn-tx);
}

.im-alert.is-bad {
  background: var(--bad-bg);
  border-color: var(--bad-ln);
  color: var(--bad-tx);
}

.im-alert.is-info {
  background: var(--info-bg);
  border-color: var(--info-ln);
  color: var(--info-tx);
}
</style>
