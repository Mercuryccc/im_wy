<script setup lang="ts">
/** 会话总结的结果（原型 Main 的“未读消息总结”琥珀区块）：在聊天区上方，只有本人看得到；转发、关闭。 */
import ImIcon from '../components/ImIcon.vue'
import type { SummaryVM } from './summary'

defineProps<{ vm: SummaryVM }>()
const emit = defineEmits<{ stop: []; retry: []; forward: []; close: [] }>()
</script>

<template>
  <section
    class="aib ais"
    :aria-label="vm.title"
    :aria-busy="!!vm.status"
  >
    <div class="aibh">
      <span class="aic"><ImIcon
        name="spark"
        :size="16"
      /></span>
      <strong class="num">{{ vm.title }}</strong>
      <span
        class="ell cap num"
        :title="vm.caption"
      >{{ vm.caption }}</span>
      <div>
        <button
          v-if="vm.status"
          type="button"
          class="btn btn-sm"
          @click="emit('stop')"
        >
          停止生成
        </button>
        <button
          v-if="vm.retry"
          type="button"
          class="btn btn-sm"
          @click="emit('retry')"
        >
          {{ vm.retry.label }}
        </button>
        <button
          v-if="vm.canForward"
          type="button"
          class="btn btn-sm"
          @click="emit('forward')"
        >
          转发
        </button>
        <button
          type="button"
          class="btn btn-sm"
          @click="emit('close')"
        >
          关闭
        </button>
      </div>
    </div>
    <ul
      v-if="vm.lines.length"
      class="num"
    >
      <li
        v-for="(line, i) in vm.lines"
        :key="i"
      >
        {{ line }}
      </li>
    </ul>
    <p
      v-if="vm.status || vm.problem"
      class="num"
      :class="vm.problem ? 'tx-bad' : 'run'"
      role="status"
    >
      {{ vm.problem ?? vm.status }}
    </p>
    <p
      v-if="vm.retry?.note"
      class="note"
    >
      {{ vm.retry.note }}
    </p>
  </section>
</template>

<style scoped>
/* 要点多的时候自己滚动，不把消息挤没 */
.ais {
  flex: none;
  max-height: 45%;
  margin: 16px 24px 0;
}
.cap {
  flex: 1;
  min-width: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.aibh {
  flex: none;
}
.aibh > div {
  flex: none;
  display: flex;
  gap: 8px;
}
ul {
  min-height: 0;
  margin: 0;
  padding: 0 0 0 36px;
  overflow-y: auto;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
li {
  position: relative;
  overflow-wrap: anywhere;
}
li::before {
  content: '';
  position: absolute;
  left: -14px;
  top: 8px;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--am);
}
p {
  flex: none;
  margin: 0;
  padding-left: 36px;
  font-size: 13px;
  line-height: 20px;
}
.run {
  color: var(--am-tx);
}
.note {
  color: var(--ink2);
}
</style>
