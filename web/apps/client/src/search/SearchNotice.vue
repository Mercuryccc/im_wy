<script setup lang="ts">
/**
 * 搜索结果区的提示：空态（图标 + 标题 + 说明）、搜索中、提示条（.note 的 warn / bad / info 语气）。
 * 显示哪一条由 notice.ts 的纯函数决定，这里只管画。
 */
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import type { Notice } from './notice'

withDefaults(defineProps<{ notice: Notice; icon?: IconName }>(), { icon: 'search' })
const emit = defineEmits<{ retry: [] }>()
</script>

<template>
  <p
    v-if="notice.kind === 'loading'"
    class="sq-loading"
    role="status"
  >
    {{ notice.title }}
  </p>
  <div
    v-else-if="notice.kind === 'empty'"
    class="emp sq-empty"
  >
    <span class="empi"><ImIcon
      :name="icon"
      :size="28"
    /></span>
    <b>{{ notice.title }}</b>
    <p v-if="notice.text">
      {{ notice.text }}
    </p>
  </div>
  <div
    v-else
    class="note"
    :class="[`s-${notice.kind}`, { again: notice.retry }]"
    role="status"
  >
    <ImIcon
      name="info"
      :size="16"
    />
    <span><b>{{ notice.title }}</b><template v-if="notice.text">。{{ notice.text }}</template></span>
    <button
      v-if="notice.retry"
      type="button"
      class="btn btn-sm"
      @click="emit('retry')"
    >
      重试
    </button>
  </div>
</template>

<style scoped>
.sq-empty {
  padding-top: 32px;
}
.sq-loading {
  margin: 0;
  padding: 24px 12px;
  text-align: center;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.note.again {
  align-items: center;
}
.note.again > svg {
  margin-top: 0;
}
.note.again > span {
  flex: 1;
  min-width: 0;
}
.note b {
  font-weight: 500;
}
</style>
