<script setup lang="ts">
/**
 * 深浅色切换按钮（原型标题栏、登录页和后台页头的同一个按钮）：浅色时是月亮，深色时是太阳。
 * 点过之后就不再跟随系统；设置存在本机，同一个浏览器里的客户端和管理后台共用。
 */
import { computed } from 'vue'
import { resolvedTheme, setThemeMode } from '../theme'

const dark = computed(() => resolvedTheme() === 'dark')
const label = computed(() => (dark.value ? '切换到浅色模式' : '切换到深色模式'))
</script>

<template>
  <button
    type="button"
    class="mode"
    :aria-label="label"
    :title="label"
    @click="setThemeMode(dark ? 'light' : 'dark')"
  >
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.75"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <template v-if="dark">
        <circle
          cx="12"
          cy="12"
          r="4"
        />
        <path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4" />
      </template>
      <path
        v-else
        d="M19.5 14.6A7.5 7.5 0 0 1 9.4 4.5a7.5 7.5 0 1 0 10.1 10.1z"
      />
    </svg>
  </button>
</template>

<style scoped>
.mode {
  flex: none;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: var(--gs);
  color: var(--ink2);
  display: flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
}
</style>
