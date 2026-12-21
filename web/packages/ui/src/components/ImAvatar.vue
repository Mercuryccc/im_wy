<script setup lang="ts">
/**
 * 头像：按姓名哈希从规范色板（--av-1…--av-10）取色；AI 头像用琥珀令牌。
 * 取色规则照原型：同一个人在所有界面同色。颜色走内联样式绑定，
 * 保证在任何渲染环境（含测试与 SSR）都来自令牌变量。
 */
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    name: string
    size?: number
    kind?: 'person' | 'ai'
  }>(),
  { size: 36, kind: 'person' },
)

const PALETTE_SIZE = 10

const colorVar = computed(() => {
  if (props.kind === 'ai') return 'var(--ai-av-fg)'
  let hash = 0
  for (const ch of props.name) hash = (hash * 31 + ch.codePointAt(0)!) >>> 0
  return `var(--av-${(hash % PALETTE_SIZE) + 1})`
})

const label = computed(() => (props.kind === 'ai' ? 'AI' : props.name.slice(0, 1)))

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
