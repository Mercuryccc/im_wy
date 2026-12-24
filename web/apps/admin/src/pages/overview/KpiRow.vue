<script setup lang="ts">
/** 关键指标（原型 AdminOverview 的 .kpis）。 */
import MenuIcon from '../../components/MenuIcon.vue'
import type { Kpi } from './kpis'

defineProps<{ items: Kpi[] }>()
</script>

<template>
  <section
    class="kpis"
    aria-label="关键指标"
  >
    <div
      v-for="k in items"
      :key="k.label"
      class="kpi"
    >
      <span class="label"><MenuIcon
        :name="k.icon"
        :size="16"
      />{{ k.label }}</span>
      <span class="value">{{ k.value }}<small>{{ k.unit }}</small></span>
      <div
        v-if="k.percent !== undefined"
        class="meter"
        :class="k.kind"
        role="img"
        :aria-label="`已用 ${Math.round(k.percent)}%`"
      >
        <i :style="{ width: `${Math.min(100, k.percent)}%` }" />
      </div>
      <span
        class="note"
        :title="k.note"
      >{{ k.note }}</span>
    </div>
  </section>
</template>

<style scoped>
.kpis { flex: none; display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); overflow: hidden; background: var(--card); border: 1px solid var(--card-ln); border-radius: var(--r-card); box-shadow: var(--card-sh); }
.kpi { min-width: 0; padding: 12px 16px 16px 20px; display: flex; flex-direction: column; border-left: 1px solid var(--hl); }
.kpi:first-child { border-left: 0; }
.label { display: flex; align-items: center; gap: 6px; font-size: 12px; line-height: 18px; color: var(--ink2); }
.label svg { color: var(--ink3); }
.value { margin-top: 4px; font-size: 24px; line-height: 32px; font-weight: 700; white-space: nowrap; font-variant-numeric: tabular-nums; }
.value small { margin-left: 4px; font-size: 12px; line-height: 18px; font-weight: 400; color: var(--ink3); }
.meter { height: 6px; margin-top: 8px; border-radius: 3px; background: var(--gs); overflow: hidden; }
.meter i { display: block; height: 100%; border-radius: inherit; background: var(--bl); }
.meter.warn i { background: var(--warn); }
.meter.bad i { background: var(--bad); }
.note { margin-top: auto; padding-top: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-variant-numeric: tabular-nums; }
/* 窄窗口里六个挤不下，分两行 */
@media (max-width: 1439px) {
  .kpis { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  .kpi:nth-child(4) { border-left: 0; }
  .kpi:nth-child(n + 4) { border-top: 1px solid var(--hl); }
}
</style>
