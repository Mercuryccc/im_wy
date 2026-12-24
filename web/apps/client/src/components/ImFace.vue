<script setup lang="ts">
/**
 * 头像与标识（原型 .av / .sq / .aiav）：人用圆形，群、应用、文件传输助手用圆角方块，
 * AI 用琥珀色星芒；取色规则与 @im/ui 的 ImAvatar 相同（按姓名哈希，同一个人在所有界面同色）。
 * 有头像版本时取回头像图片（需要 Authorization 头，见 im/avatar.ts）；应用的图标不用令牌，直接加载。
 */
import { computed, ref, watch } from 'vue'
import { avatarColorVar, avatarInitial } from '@im/ui'
import ImIcon from './ImIcon.vue'
import { avatarUrl } from '../im/avatar'

const props = withDefaults(
  defineProps<{
    name: string
    size?: number
    shape?: 'person' | 'square' | 'ai' | 'file'
    /** 有头像版本时显示头像图片（用户 ID 与 avatar_ver）。 */
    user?: { id: number; avatar_ver?: number }
    /** 应用图标的地址；没有、加载不出来时显示名称首字。 */
    icon?: string
  }>(),
  { size: 36, shape: 'person', user: undefined, icon: undefined },
)

/** 原型里各边长对应的字号（最小 11，20 的头像原型是 10，按字号表调到 11）；表里没有的按边长的 0.4 取整。 */
const FONT_SIZES: Record<number, number> = { 20: 11, 24: 11, 28: 12, 32: 13, 36: 14, 40: 16, 44: 17 }

const broken = ref(false)
watch(() => props.icon, () => (broken.value = false))
const iconUrl = computed(() => (broken.value ? undefined : props.icon))
const url = computed(() => iconUrl.value ?? avatarUrl(props.user?.id ?? 0, props.user?.avatar_ver))
const iconSize = computed(() => Math.round(props.size * 0.55))
const style = computed(() => ({
  width: `${props.size}px`,
  height: `${props.size}px`,
  fontSize: `${FONT_SIZES[props.size] ?? Math.max(11, Math.round(props.size * 0.4))}px`,
  ...((props.shape === 'person' || props.shape === 'square') && !iconUrl.value ? { background: avatarColorVar(props.name) } : {}),
}))
</script>

<template>
  <span
    class="im-face"
    :class="[shape === 'person' ? 'av' : 'sq', { 'is-ai': shape === 'ai', 'is-file': shape === 'file' }]"
    :style="style"
    role="img"
    :aria-label="name"
  >
    <img
      v-if="url"
      class="im-face-img"
      :src="url"
      alt=""
      @error="broken = true"
    >
    <ImIcon
      v-else-if="shape === 'ai' || shape === 'file'"
      :name="shape === 'ai' ? 'spark' : 'transfer'"
      :size="iconSize"
    />
    <template v-else>
      {{ avatarInitial(name) }}
    </template>
  </span>
</template>

<style scoped>
.im-face {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  color: var(--on-av);
  font-weight: 500;
  overflow: hidden;
  user-select: none;
  white-space: nowrap;
  box-shadow: inset 0 0 0 1px var(--av-ring);
}
.av {
  border-radius: 50%;
}
.sq {
  border-radius: 25%;
}
.im-face.is-file {
  background: var(--more);
  color: var(--ink2);
}
.im-face.is-ai {
  background: var(--ai-av);
  color: var(--ai-av-fg);
  box-shadow: inset 0 0 0 1px var(--ai-av-ln);
}
.im-face-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
</style>
