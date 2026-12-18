<script setup lang="ts">
/**
 * 键盘可达的分段控件（原型 .seg）：<div class="seg" role="group"> 里每个按钮 aria-pressed。
 * 单选用法：<ImSeg v-model="value" :options="[{ value, label, count? }]" />。
 */
defineOptions({ inheritAttrs: false })
defineProps<{ options: Array<{ value: string; label: string; count?: number; disabled?: boolean }>; ariaLabel?: string }>()
const model = defineModel<string>({ required: true })
</script>

<template>
  <div
    v-bind="$attrs"
    class="seg"
    role="group"
    :aria-label="ariaLabel"
  >
    <button
      v-for="opt in options"
      :key="opt.value"
      type="button"
      :aria-pressed="opt.value === model"
      :disabled="opt.disabled || undefined"
      @click="model = opt.value"
    >
      {{ opt.label }}<span
        v-if="opt.count !== undefined"
        class="num"
      >{{ opt.count }}</span>
    </button>
  </div>
</template>
