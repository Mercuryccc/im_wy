<script setup lang="ts">
/**
 * 卡片（原型后台页面的 .card）：标题栏 64 高 + 内容 + 底栏 56 高。
 * 表格放进来时内容区不留边距；放表单、设置项时传 padded。
 * 选中多行后的批量操作条：传 selecting，toolbar 插槽会换掉标题栏。
 */
withDefaults(defineProps<{ title?: string; sub?: string; padded?: boolean; selecting?: boolean }>(), {
  title: '',
  sub: '',
  padded: false,
  selecting: false,
})
</script>

<template>
  <section class="admin-card">
    <header
      v-if="selecting"
      class="card-head is-on"
      role="toolbar"
      aria-label="批量操作"
    >
      <slot name="toolbar" />
    </header>
    <header
      v-else-if="title || $slots.head"
      class="card-head"
    >
      <h2>{{ title }}<small v-if="sub">{{ sub }}</small></h2>
      <span class="card-fill" />
      <slot name="head" />
    </header>
    <div
      class="card-body"
      :class="{ 'is-padded': padded }"
    >
      <slot />
    </div>
    <footer
      v-if="$slots.foot"
      class="card-foot"
    >
      <slot name="foot" />
    </footer>
  </section>
</template>

<style scoped>
.admin-card { min-width: 0; display: flex; flex-direction: column; overflow: hidden; background: var(--card); border: 1px solid var(--card-ln); border-radius: var(--r-card); box-shadow: var(--card-sh); }
.card-head { flex: 0 0 auto; min-height: 64px; padding: 12px 16px 12px 20px; border-bottom: 1px solid var(--hl); display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.card-head.is-on { background: var(--row-sel); }
.card-head h2 { margin: 0 8px 0 0; display: flex; align-items: baseline; gap: 8px; font-size: 16px; line-height: 24px; font-weight: 700; white-space: nowrap; }
.card-head small { font-size: 13px; line-height: 20px; font-weight: 400; color: var(--ink3); font-variant-numeric: tabular-nums; }
.card-fill { flex: 1; }
.card-body { flex: 1; min-width: 0; }
.card-body.is-padded { padding: 16px 20px 20px; }
.card-foot { flex: 0 0 auto; min-height: 56px; padding: 8px 16px 8px 20px; border-top: 1px solid var(--hl); display: flex; align-items: center; gap: 24px; }
</style>
