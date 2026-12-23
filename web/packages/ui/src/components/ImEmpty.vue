<script setup lang="ts">
/** 空态：说明文字 + 可选的补充内容插槽。文案用短句说明这里是什么。 */
withDefaults(defineProps<{ text?: string }>(), { text: '这里还没有内容' })
</script>

<template>
  <div class="im-empty">
    <div
      class="im-empty-icon"
      aria-hidden="true"
    >
      ···
    </div>
    <p class="im-empty-text">
      {{ text }}
    </p>
    <slot />
  </div>
</template>

<style scoped>
.im-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--s2);
  padding: var(--s12) var(--s4);
  color: var(--ink3);
}

.im-empty-icon {
  font-size: 20px;
  line-height: 1;
  letter-spacing: 2px;
}

.im-empty-text {
  margin: 0;
  font-size: 13px;
  line-height: 18px;
}
</style>
