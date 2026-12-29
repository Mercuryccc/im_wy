<script setup lang="ts">
/** 日期框：没填时浏览器自带的占位是“yyyy/mm/日”，中英文混在一起，换成框的名称；点进去、填了一半时照浏览器的显示。 */
import { ref } from 'vue'

defineProps<{ label: string; min?: string; max?: string }>()
const value = defineModel<string>({ required: true })
/** 正在填，或者只填了一半（这时 value 也是空的）。 */
const typing = ref(false)
</script>

<template>
  <span class="db">
    <input
      v-model="value"
      type="date"
      class="ipt ipt-sm"
      :class="{ blank: !value && !typing }"
      :aria-label="label"
      :min="min || undefined"
      :max="max || undefined"
      @focus="typing = true"
      @blur="typing = ($event.target as HTMLInputElement).validity.badInput"
    >
    <span
      v-if="!value && !typing"
      class="ph"
      aria-hidden="true"
    >{{ label }}</span>
  </span>
</template>

<style scoped>
.db {
  position: relative;
  display: inline-flex;
  align-items: center;
}
input {
  width: 140px;
}
.blank {
  color: transparent;
}
.ph {
  position: absolute;
  left: 11px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  pointer-events: none;
}
</style>
