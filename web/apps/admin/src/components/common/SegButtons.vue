<script setup lang="ts" generic="K extends string | number | boolean">
/** 分段按钮（原型的 .seg）：几个选项里选一个，选项少、要一眼看全时用。 */
import MenuIcon from '../MenuIcon.vue'

type IconName = InstanceType<typeof MenuIcon>['$props']['name']

const value = defineModel<K>({ required: true })
defineProps<{ options: ReadonlyArray<{ key: K; label: string; icon?: IconName; disabled?: boolean }>; label: string }>()
</script>

<template>
  <div
    class="seg"
    role="group"
    :aria-label="label"
  >
    <button
      v-for="o in options"
      :key="String(o.key)"
      type="button"
      :aria-pressed="o.key === value"
      :disabled="o.disabled"
      @click="value = o.key"
    >
      <MenuIcon
        v-if="o.icon"
        :name="o.icon"
        :size="14"
      />{{ o.label }}
    </button>
  </div>
</template>

<style scoped>
.seg { display: inline-flex; gap: 2px; padding: 2px; border-radius: var(--r-ctl); background: var(--seg); }
.seg button { min-width: 88px; height: 28px; padding: 0 12px; border: 0; border-radius: var(--r-ctl-sm); background: none; display: inline-flex; align-items: center; justify-content: center; gap: 6px; font: inherit; font-size: 13px; line-height: 20px; color: var(--ink2); white-space: nowrap; cursor: pointer; }
.seg [aria-pressed='true'] { background: var(--seg-on); color: var(--ink); font-weight: 500; box-shadow: var(--seg-sh); }
.seg button:disabled { color: var(--ink4); cursor: not-allowed; }
</style>
