<script setup lang="ts">
/** 密码要求（原型注册页）：满足的打勾变绿，没满足的保持灰色。 */
import type { PasswordRule } from '@im/core'
import ImIcon from '../components/ImIcon.vue'

defineProps<{ rules: PasswordRule[] }>()
</script>

<template>
  <div class="pwr">
    <span
      class="lb"
      aria-hidden="true"
    >密码要求</span>
    <ul aria-label="密码要求">
      <li
        v-for="r in rules"
        :key="r.text"
        :class="{ ok: r.ok }"
      >
        <ImIcon
          :name="r.ok ? 'check' : 'info'"
          :size="14"
        />{{ r.text }}<span
          v-if="r.ok"
          class="sr"
        >（已满足）</span>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.pwr { display: flex; gap: 16px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.pwr .lb { flex: none; }
.pwr ul { margin: 0; padding: 0; list-style: none; display: flex; flex-wrap: wrap; gap: 8px 20px; }
.pwr li { display: flex; align-items: center; gap: 4px; }
.pwr .ok { color: var(--ok-tx); }
</style>
