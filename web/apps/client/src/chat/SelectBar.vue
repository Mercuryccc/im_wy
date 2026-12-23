<script setup lang="ts">
/** 多选时代替输入框的操作条：选了几条，逐条转发、合并转发、取消。原型没有画（待确认），外形同输入框。 */
import { ConvForwardMaxMsgs } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'

defineProps<{
  count: number
  /** 选中的里面只能合并转发的有几条。 */
  mergedOnly: number
}>()
const emit = defineEmits<{ each: []; merged: []; cancel: [] }>()
</script>

<template>
  <div class="cmp">
    <div
      class="cbox sb"
      role="toolbar"
      aria-label="多选消息"
    >
      <span
        class="num"
        role="status"
      >已选 {{ count }} 条<small>最多 {{ ConvForwardMaxMsgs }} 条</small></span>
      <span
        v-if="mergedOnly"
        class="help"
      >有 {{ mergedOnly }} 条应用消息，只能合并转发</span>
      <span class="sp" />
      <button
        type="button"
        class="btn"
        :disabled="!count || mergedOnly > 0"
        @click="emit('each')"
      >
        <ImIcon
          name="forward"
          :size="16"
        />逐条转发
      </button>
      <button
        type="button"
        class="btn"
        :disabled="!count"
        @click="emit('merged')"
      >
        <ImIcon
          name="history"
          :size="16"
        />合并转发
      </button>
      <button
        type="button"
        class="btn btn-t"
        @click="emit('cancel')"
      >
        取消
      </button>
    </div>
  </div>
</template>

<style scoped>
.cmp {
  flex: none;
  padding: 4px 24px 20px;
}
.sb {
  padding: 12px 16px;
  border: 1px solid var(--cbox-ln);
  border-radius: var(--r-card);
  background: var(--cbox);
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink);
}
.sb small {
  margin-left: 8px;
  font-size: 12px;
  color: var(--ink3);
}
.sp {
  flex: 1;
}
</style>
