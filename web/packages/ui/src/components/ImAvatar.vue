<script setup lang="ts">
/**
 * 头像：按姓名哈希从规范色板（--av-1…--av-10）取色（规则在 avatar.ts，业务界面的头像也用它）；
 * AI 头像用琥珀令牌。颜色走内联样式绑定，保证在任何渲染环境（含测试与 SSR）都来自令牌变量。
 */
import { computed } from 'vue'
import { avatarColorVar, avatarInitial } from '../avatar'

const props = withDefaults(
  defineProps<{
    name: string
    size?: number
    kind?: 'person' | 'ai'
  }>(),
  { size: 36, kind: 'person' },
)

const colorVar = computed(() => (props.kind === 'ai' ? 'var(--ai-av-fg)' : avatarColorVar(props.name)))

const label = computed(() => (props.kind === 'ai' ? 'AI' : avatarInitial(props.name)))

const style = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  fontSize: `${Math.round(props.size * 0.4)}px`,
  background: colorVar.value,
}))
</script>

<template>
  <span
    class="im-avatar"
    :class="{ 'is-ai': kind === 'ai' }"
    :style="style"
    :aria-label="name"
  >
    {{ label }}
  </span>
</template>

<style scoped>
.im-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: var(--r-pill);
  color: var(--on-av);
  font-weight: 500;
  flex: none;
  user-select: none;
}

.im-avatar.is-ai {
  background: var(--ai-av);
  border: 1px solid var(--ai-av-ln);
}
</style>
