<script setup lang="ts">
/** 页内提示条：默认中性，状态色只表达状态；右侧链接放 extra 插槽。 */
import MenuIcon from '../MenuIcon.vue'

withDefaults(defineProps<{ kind?: 'neutral' | 'ok' | 'warn' | 'bad' | 'info' }>(), { kind: 'neutral' })
</script>

<template>
  <div
    class="note-bar"
    :class="`is-${kind}`"
    :role="kind === 'bad' ? 'alert' : undefined"
  >
    <MenuIcon
      :name="kind === 'warn' || kind === 'bad' ? 'warn' : 'info'"
      :size="16"
    />
    <div class="note-text">
      <slot />
    </div>
    <div
      v-if="$slots.extra"
      class="note-extra"
    >
      <slot name="extra" />
    </div>
  </div>
</template>

<style scoped>
.note-bar { display: flex; align-items: flex-start; gap: 8px; padding: 10px 12px; border: 1px solid var(--neu-ln); border-radius: var(--r-ctl); background: var(--neu-bg); font-size: 13px; line-height: 20px; color: var(--ink); }
.note-bar > svg { margin-top: 2px; color: var(--neu); }
.note-text { flex: 1; min-width: 0; }
.note-extra { flex: none; margin: -4px 0; display: flex; gap: 8px; }
.is-ok { border-color: var(--ok-ln); background: var(--ok-bg); }
.is-ok > svg { color: var(--ok-tx); }
.is-warn { border-color: var(--warn-ln); background: var(--warn-bg); }
.is-warn > svg { color: var(--warn-tx); }
.is-bad { border-color: var(--bad-ln); background: var(--bad-bg); }
.is-bad > svg { color: var(--bad-tx); }
.is-info { border-color: var(--info-ln); background: var(--info-bg); }
.is-info > svg { color: var(--info-tx); }
</style>
