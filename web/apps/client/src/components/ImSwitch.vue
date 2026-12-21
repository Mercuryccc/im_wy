<script setup lang="ts">
/**
 * 开关（原型 .swt）：<button class="swt" role="switch" aria-checked="true"><i></i></button>。
 * 用 v-model 绑定布尔值；样式在 styles/base.css。
 */
defineOptions({ inheritAttrs: false })
const props = defineProps<{ modelValue: boolean; disabled?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()

function toggle(): void {
  if (!props.disabled) emit('update:modelValue', !props.modelValue)
}
</script>

<template>
  <button
    v-bind="$attrs"
    type="button"
    class="swt"
    role="switch"
    :aria-checked="props.modelValue"
    :aria-disabled="props.disabled || undefined"
    :disabled="props.disabled"
    @click="toggle"
  >
    <i />
  </button>
</template>
