<script setup lang="ts">
/** 人员单元格：头像 + 姓名，可以带一行小字；系统内置管理员用盾牌方块（原型 AdminUsers），不是人的（系统、运维、应用）用 icon 指定的灰底方块。 */
import { ImAvatar } from '@im/ui'
import MenuIcon from '../../components/MenuIcon.vue'
import type { MenuIconName } from '../../menus'

withDefaults(defineProps<{ name: string; sub?: string; builtin?: boolean; icon?: MenuIconName; size?: number }>(), { sub: '', builtin: false, icon: undefined, size: 28 })
</script>

<template>
  <span class="person">
    <span
      v-if="builtin || icon"
      class="square"
      :class="{ 'is-soft': icon }"
      :style="{ width: `${size}px`, height: `${size}px` }"
    ><MenuIcon
      :name="icon ?? 'shield'"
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
.square { flex: none; border-radius: 25%; display: inline-flex; align-items: center; justify-content: center; background: var(--av-8); color: var(--on-av); }
.square.is-soft { background: var(--gs); color: var(--ink2); }
</style>
