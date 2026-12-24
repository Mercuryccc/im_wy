<script setup lang="ts">
/** 卡片里的一列小行（原型的 .nds、.tds）：图标、名称、说明，右边的状态或按钮放 row 插槽。 */
import MenuIcon from '../../components/MenuIcon.vue'

type IconName = InstanceType<typeof MenuIcon>['$props']['name']
export interface Row { key: string; icon: IconName; name: string; tag?: string; note?: string }

defineProps<{ rows: Row[] }>()
defineSlots<{ default: (scope: { index: number }) => unknown }>()
</script>

<template>
  <ul>
    <li
      v-for="(r, index) in rows"
      :key="r.key"
    >
      <span class="tile"><MenuIcon :name="r.icon" /></span>
      <span class="text">
        <b>{{ r.name }}<i v-if="r.tag">{{ r.tag }}</i></b>
        <small
          v-if="r.note"
          :title="r.note"
        >{{ r.note }}</small>
      </span>
      <slot :index="index" />
    </li>
  </ul>
</template>

<style scoped>
ul { height: 100%; margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; }
li { flex: 1; min-height: 60px; max-height: 96px; box-sizing: border-box; padding: 0 20px; border-bottom: 1px solid var(--hl); display: flex; align-items: center; gap: 12px; }
li:last-child { border-bottom: 0; }
.tile { flex: none; width: 36px; height: 36px; border-radius: var(--r-ctl-sm); background: var(--gs); color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; }
.text { flex: 1; min-width: 0; display: flex; flex-direction: column; }
b { display: flex; align-items: center; gap: 8px; font-size: 14px; line-height: 22px; font-weight: 500; }
b i { flex: none; height: 18px; padding: 0 6px; border-radius: var(--r-sm); background: var(--tg); color: var(--tg-tx); font-size: 11px; font-style: normal; line-height: 18px; }
small { font-size: 12px; line-height: 18px; color: var(--ink3); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-variant-numeric: tabular-nums; }
</style>
