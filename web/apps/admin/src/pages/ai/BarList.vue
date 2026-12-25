<script setup lang="ts">
/** 横条图（原型 AdminAIUsage 的部门用量、能力占比）：每行一个名称、一根条，数写在条的右边。room 是给右边的数留的宽。 */
import { computed } from 'vue'
import MenuIcon from '../../components/MenuIcon.vue'
import type { BarRow } from './usage'

const props = defineProps<{ rows: BarRow[]; room: number }>()
const max = computed(() => Math.max(1, ...props.rows.map((r) => r.n)))
</script>

<template>
  <ul :style="{ '--room': `${room}px` }">
    <li
      v-for="r in rows"
      :key="r.key"
      :title="r.title"
    >
      <span class="name"><MenuIcon
        v-if="r.spark"
        name="spark"
        :size="14"
      /><span>{{ r.name }}</span></span>
      <span class="track">
        <i
          v-if="r.n"
          :class="{ rest: r.rest }"
          :style="{ '--share': r.n / max }"
        /><b>{{ r.value }}</b><small v-if="r.note">{{ r.note }}</small>
      </span>
    </li>
  </ul>
</template>

<style scoped>
ul { min-height: 304px; box-sizing: border-box; margin: 0; padding: 16px 20px; list-style: none; display: flex; flex-direction: column; font-size: 13px; line-height: 20px; }
li { flex: 1; min-height: 32px; max-height: 56px; display: grid; grid-template-columns: 112px minmax(0, 1fr); align-items: center; gap: 12px; border-radius: var(--r-ctl-sm); }
li:hover { background: var(--hv); }
.name { min-width: 0; display: flex; align-items: center; gap: 6px; }
.name svg { flex: none; color: var(--am); }
.name span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.track { min-width: 0; display: flex; align-items: center; white-space: nowrap; font-variant-numeric: tabular-nums; }
i { flex: none; width: calc((100% - var(--room)) * var(--share)); min-width: 2px; height: 20px; margin-right: 8px; border-radius: 0 4px 4px 0; background: var(--ink3); }
i.rest { opacity: .6; }
b { font-weight: 500; }
small { margin-left: 8px; font-size: 12px; color: var(--ink3); }
</style>
