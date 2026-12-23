<script setup lang="ts">
/** 输入框下面的错误说明；没有错误时不占位置。 */
import ImIcon from '../components/ImIcon.vue'

defineProps<{ text?: string }>()
</script>

<template>
  <span
    v-if="text"
    class="help errt"
    role="alert"
  ><ImIcon
    name="info"
    :size="14"
  />{{ text }}</span>
</template>
