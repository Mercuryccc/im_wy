<script setup lang="ts">
/** 知识库回答的出处（原型 AI 的 .cts）：编号、文件名、页码，点了由外面打开预览，打开时照常校验权限。 */
import { onMounted } from 'vue'
import type { AISource } from '@im/protocol'
import { needSpaces, spaceName } from '../files/space-names'

defineProps<{ sources: AISource[]; current?: number }>()
const emit = defineEmits<{ open: [source: AISource] }>()
// 本人的个人空间写“我的文件”，要知道是哪一个
onMounted(needSpaces)
</script>

<template>
  <div class="cts">
    <span class="ctl">出处</span>
    <button
      v-for="s in sources"
      :key="s.no"
      type="button"
      class="btn btn-sm cite"
      :aria-pressed="current === undefined ? undefined : s.no === current"
      :title="`${spaceName(s.space_id, s.space_name)}\n${s.snippet}`"
      @click="emit('open', s)"
    >
      <span class="cno num">{{ s.no }}</span><span class="ell num">{{ s.file_name }}</span><span
        v-if="s.page"
        class="pg num"
      >第 {{ s.page }} 页</span>
    </button>
  </div>
</template>

<style scoped>
.cts {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.ctl {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cite {
  max-width: 100%;
  min-width: 0;
}
.cite[aria-pressed='true'] {
  background: var(--am-tile);
  color: var(--am-tx);
  font-weight: 500;
}
.cite > :not(.ell) {
  flex: none;
}
</style>
