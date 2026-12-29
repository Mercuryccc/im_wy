<script setup lang="ts">
/** 工作台上的一块（原型 .card.lst）：标题、说明、右侧“全部”；读取中和取不到时显示状态，取不到可以重试；降级时重试也取不到，只写恢复后可用。 */
import ImIcon from '../components/ImIcon.vue'
import { connection } from '../im/session'
import type { Card } from './state'

defineProps<{
  title: string
  sub?: string
  /** 右侧链接的文字；没有就不显示。 */
  more?: string
  status: Card<unknown>['status']
}>()
defineEmits<{ more: []; retry: [] }>()
</script>

<template>
  <section
    class="card lst"
    :aria-label="title"
  >
    <div class="ch">
      <h2>{{ title }}</h2>
      <small
        v-if="sub"
        class="num ell"
      >{{ sub }}</small>
      <span class="fill" />
      <button
        v-if="more"
        type="button"
        class="lk all"
        @click="$emit('more')"
      >
        {{ more }}<ImIcon
          name="chevron-right"
          :size="14"
        />
      </button>
    </div>
    <p
      v-if="status !== 'ready' && connection === 'degraded'"
      class="hint"
      role="status"
    >
      恢复连接后可用
    </p>
    <p
      v-else-if="status === 'loading'"
      class="hint"
      role="status"
    >
      正在读取…
    </p>
    <p
      v-else-if="status === 'failed'"
      class="hint"
      role="status"
    >
      {{ title }}没有取到<button
        type="button"
        class="btn btn-sm"
        @click="$emit('retry')"
      >
        重试
      </button>
    </p>
    <slot v-else />
  </section>
</template>

<style scoped>
.lst {
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.ch {
  flex: none;
  height: 52px;
  padding: 0 16px 0 20px;
  display: flex;
  align-items: center;
  gap: 8px;
}
.ch h2 {
  flex: none;
  margin: 0;
  font-size: 16px;
  line-height: 24px;
  font-weight: 700;
}
.ch small {
  min-width: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.fill {
  flex: 1;
}
.all {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}
.hint {
  margin: 0;
  padding: 24px 20px 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 12px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
</style>
