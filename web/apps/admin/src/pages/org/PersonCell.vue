<script setup lang="ts">
/** 人员单元格：头像 + 姓名，可以带一行小字；系统内置管理员用盾牌方块（原型 AdminUsers）。 */
import { ImAvatar } from '@im/ui'
import MenuIcon from '../../components/MenuIcon.vue'

withDefaults(defineProps<{ name: string; sub?: string; builtin?: boolean; size?: number }>(), { sub: '', builtin: false, size: 28 })
</script>

<template>
  <span class="person">
    <span
      v-if="builtin"
      class="builtin"
      :style="{ width: `${size}px`, height: `${size}px` }"
    ><MenuIcon
      name="shield"
      :size="Math.round(size * 0.57)"
    /></span>
    <ImAvatar
      v-else
      :name="name"
      :size="size"
    />
    <span class="text"><b>{{ name }}</b><small v-if="sub">{{ sub }}</small></span>
  </span>
</template>

<style scoped>
.person { min-width: 0; display: flex; align-items: center; gap: 12px; color: var(--ink); }
.text { min-width: 0; display: flex; flex-direction: column; }
.text > * { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.text b { font-weight: 500; }
.text small { font-size: 12px; line-height: 18px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.builtin { flex: none; border-radius: 25%; display: inline-flex; align-items: center; justify-content: center; background: var(--av-8); color: var(--on-av); }
</style>
