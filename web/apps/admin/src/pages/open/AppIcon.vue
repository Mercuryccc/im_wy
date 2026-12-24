<script setup lang="ts">
/** 应用、群的方块图标：有图标用图标，没有的用名称首字，颜色和客户端一致；robot 是机器人。 */
import { avatarColorVar, avatarInitial } from '@im/ui'
import MenuIcon from '../../components/MenuIcon.vue'

withDefaults(defineProps<{ name: string; url?: string; robot?: boolean; size?: number }>(), { url: '', robot: false, size: 28 })
</script>

<template>
  <img
    v-if="url"
    class="app-icon"
    :src="url"
    :width="size"
    :height="size"
    alt=""
  >
  <span
    v-else
    class="app-icon"
    :style="{ width: `${size}px`, height: `${size}px`, fontSize: `${Math.max(10, Math.round(size * 0.38))}px`, background: avatarColorVar(name) }"
    aria-hidden="true"
  ><MenuIcon
    v-if="robot"
    name="robot"
    :size="Math.round(size * 0.57)"
  /><template v-else>{{ avatarInitial(name) }}</template></span>
</template>

<style scoped>
.app-icon { flex: none; border-radius: 25%; display: inline-flex; align-items: center; justify-content: center; font-weight: 500; line-height: 1; color: var(--on-av); object-fit: cover; }
</style>
