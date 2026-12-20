<script setup lang="ts">
/**
 * 标题栏（原型 40 高）：标识 · 居中的全局搜索 · 主题切换。
 * 全局搜索点开搜索页（搜索界面交付项；快捷键 Ctrl K 在 MainShell 里监听）；窗口控制按钮由桌面壳负责，浏览器端没有。
 * 月亮 / 太阳按钮直接切换浅色、深色：点过之后就不再跟随系统（原型个人设置里的说明）。
 */
import { computed } from 'vue'
import { resolvedTheme, setThemeMode } from '@im/ui'
import AppLogo from '../components/AppLogo.vue'
import ImIcon from '../components/ImIcon.vue'
import { openSearch } from '../im/session'

const dark = computed(() => resolvedTheme() === 'dark')

function toggleTheme(): void {
  setThemeMode(dark.value ? 'light' : 'dark')
}
</script>

<template>
  <div class="tbar">
    <span class="mk"><AppLogo :size="28" /></span>
    <button
      type="button"
      class="gs"
      aria-label="搜索联系人、群聊、聊天记录和文件（Ctrl K）"
      @click="openSearch()"
    >
      <ImIcon
        name="search"
        :size="14"
      />
      <span class="ell">搜索联系人、群聊、聊天记录和文件</span>
      <kbd>Ctrl K</kbd>
    </button>
    <div class="tr">
      <button
        type="button"
        class="mode"
        :aria-label="dark ? '切换到浅色模式' : '切换到深色模式'"
        :title="dark ? '切换到浅色模式' : '切换到深色模式'"
        @click="toggleTheme"
      >
        <ImIcon
          :name="dark ? 'sun' : 'moon'"
          :size="16"
        />
      </button>
    </div>
  </div>
</template>

<style scoped>
/* .gs 的尺寸、底色在 styles/frame.css；这里是把它当按钮用 */
.gs {
  border: 0;
  text-align: left;
  cursor: pointer;
}
.gs:hover {
  background: var(--hv);
}
</style>
