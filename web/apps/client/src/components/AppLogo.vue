<script setup lang="ts">
/** 应用标识（原型标题栏与「关于」里的同一个图形，见 assets/logo.svg）。 */
withDefaults(defineProps<{ size?: number }>(), { size: 28 })
</script>

<template>
  <img
    class="app-logo"
    src="../assets/logo.svg"
    :width="size"
    :height="size"
    alt=""
  >
</template>

<style scoped>
.app-logo {
  flex: none;
  display: block;
}
</style>
