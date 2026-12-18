<script setup lang="ts">
/** 加载：转圈 + 说明文字。文案说明正在做什么。 */
import { Loading } from '@element-plus/icons-vue'

withDefaults(defineProps<{ text?: string }>(), { text: '正在加载…' })
</script>

<template>
  <div
    class="im-loading"
    role="status"
  >
    <el-icon class="im-loading-icon is-loading">
      <Loading />
    </el-icon>
    <span class="im-loading-text">{{ text }}</span>
  </div>
</template>

<style scoped>
.im-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--s2);
  padding: var(--s6) var(--s4);
  color: var(--ink3);
}

.im-loading-icon {
  font-size: 18px;
}

.im-loading-text {
  font-size: 13px;
  line-height: 18px;
}
</style>
