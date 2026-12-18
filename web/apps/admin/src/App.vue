<script setup lang="ts">
// 管理后台骨架；框架与公共组件由 admin-web-shell 交付，业务页面由 A 搭建（AI 后台页 ai-web-admin）。
import { ImEmpty, initTheme } from '@im/ui'

initTheme()
</script>

<template>
  <div class="shell">
    <ImEmpty text="管理后台骨架 · 框架与公共组件由 admin-web-shell 交付，业务页面由 A 搭建" />
  </div>
</template>

<style scoped>
.shell {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--frame);
}
</style>
