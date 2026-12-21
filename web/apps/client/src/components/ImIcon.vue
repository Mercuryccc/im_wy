<script setup lang="ts">
/** 原型用的线性图标，名字见 icons.ts。 */
import { computed } from 'vue'
import { ICONS, type IconDef, type IconName } from './icons'

const props = withDefaults(defineProps<{ name: IconName; size?: number }>(), { size: 20 })

/** 表里的图标有的带描边宽度、有的实心，按 IconDef 统一读。 */
const def = computed<IconDef | undefined>(() => ICONS[props.name])
</script>

<template>
  <!-- v-html 的内容是本仓库静态表（icons.ts）里的路径，不是用户输入 -->
  <!-- eslint-disable vue/no-v-html -->
  <svg
    v-if="def"
    class="im-icon"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    :fill="def.fill ? 'currentColor' : 'none'"
    :stroke="def.fill ? 'none' : 'currentColor'"
    :stroke-width="def.sw ?? 1.6"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
    v-html="def.body"
  />
  <!-- eslint-enable vue/no-v-html -->
</template>

<style scoped>
.im-icon {
  flex: none;
  display: inline-block;
  vertical-align: middle;
}
</style>
