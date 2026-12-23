<script setup lang="ts">
/** 聊天记录消息的卡片：标题、前几条“姓名：摘要”、一共几条；点开看全部。原型没有画（待确认），外形同文件卡片。 */
import type { RecordView } from '@im/core'
import ImIcon from '../components/ImIcon.vue'

defineProps<{ record: RecordView }>()
const emit = defineEmits<{ open: [] }>()
</script>

<template>
  <button
    type="button"
    class="card rec"
    :aria-label="`打开聊天记录：${record.title}`"
    @click="emit('open')"
  >
    <b class="ell">{{ record.title }}</b>
    <span class="rls">
      <span
        v-for="(line, i) in record.lines"
        :key="i"
        class="ell"
      >{{ line }}</span>
    </span>
    <span class="rf num">
      <ImIcon
        name="history"
        :size="14"
      />聊天记录 · {{ record.total }} 条
      <ImIcon
        class="go"
        name="chevron-right"
        :size="14"
      />
    </span>
  </button>
</template>

<style scoped>
.rec {
  width: 360px;
  max-width: 100%;
  padding: 0;
  font: inherit;
  text-align: left;
  cursor: pointer;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.rec:hover {
  background: var(--hv);
}
.rec b {
  padding: 12px 16px 4px;
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.rls {
  padding: 0 16px 10px;
  display: flex;
  flex-direction: column;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.rf {
  padding: 8px 12px 8px 16px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.go {
  margin-left: auto;
}
</style>
