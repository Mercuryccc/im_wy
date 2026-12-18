<script setup lang="ts">
/**
 * 标题栏（原型 40 高）：标识 · 居中的全局搜索 · 主题切换。
 * 全局搜索由「搜索界面」交付后接入，现在只显示入口的样子；窗口控制按钮由桌面壳负责，浏览器端没有。
 * 月亮 / 太阳按钮直接切换浅色、深色：点过之后就不再跟随系统（原型个人设置里的说明）。
 */
import { computed } from 'vue'
import { resolvedTheme, setThemeMode } from '@im/ui'
import AppLogo from '../components/AppLogo.vue'
import ImIcon from '../components/ImIcon.vue'

const dark = computed(() => resolvedTheme() === 'dark')

function toggleTheme(): void {
  setThemeMode(dark.value ? 'light' : 'dark')
}
</script>

<template>
  <div class="tbar">
    <span class="mk"><AppLogo :size="28" /></span>
    <div
      class="gs"
      role="search"
      aria-disabled="true"
      title="全局搜索由后续交付项接入"
    >
      <ImIcon
        name="search"
        :size="14"
      />
      <span class="ell">搜索联系人、群聊、聊天记录和文件</span>
      <kbd>Ctrl K</kbd>
    </div>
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
