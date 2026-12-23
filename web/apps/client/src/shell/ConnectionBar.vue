<script setup lang="ts">
/**
 * 连接被停下、不会自动恢复时的提示条（标题栏下面，一直显示到恢复）：
 * - 同一设备在别处打开（4009）：说明原因，由用户决定要不要换回本页；
 * - 版本过低（4010）：浏览器端刷新，桌面端下载新版本。
 * 普通断线会自动重连，只在导航栏底部显示状态，不占这里。
 */
import { computed } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { im } from '../client'
import { isDesktop } from '../desktop/bridge'
import { onExternalClick } from '../desktop/external'
import { connection } from '../im/session'
import { upgradeInfo } from '../im/upgrade'

const desktop = isDesktop()
const replaced = computed(() => connection.value === 'replaced')
const outdated = computed(() => connection.value === 'upgrade-required')

function reloadPage(): void {
  location.reload()
}
</script>

<template>
  <div
    v-if="replaced || outdated"
    class="note conn-bar"
    :class="replaced ? 's-warn' : 's-bad'"
    role="alert"
  >
    <ImIcon
      name="warn"
      :size="16"
    />
    <template v-if="replaced">
      <span><b>已在其他窗口或标签页打开，本页已断开。</b>本页收不到新消息，也不会自动重连；在本页使用后，另一个页面会断开。</span>
      <button
        type="button"
        class="btn btn-sm"
        @click="im.reconnect()"
      >
        在本页使用
      </button>
    </template>
    <template v-else-if="desktop">
      <span><b>当前版本过低，不能收发消息。</b>请安装新版本后再使用<template v-if="upgradeInfo?.latest_version">（最新版本 {{ upgradeInfo.latest_version }}）</template>。<a
        v-if="upgradeInfo?.download_url"
        :href="upgradeInfo.download_url"
        target="_blank"
        rel="noopener noreferrer"
        @click="onExternalClick($event, upgradeInfo.download_url)"
        @auxclick="onExternalClick($event, upgradeInfo.download_url)"
      >{{ upgradeInfo.download_url }}</a></span>
    </template>
    <template v-else>
      <span><b>当前版本过低，不能收发消息。</b>请刷新页面或清除浏览器缓存。</span>
      <button
        type="button"
        class="btn btn-sm"
        @click="reloadPage"
      >
        刷新页面
      </button>
    </template>
  </div>
</template>

<style scoped>
/* 盖在弹窗的遮罩上面（重要公告弹窗 40）：断开后弹窗里的操作可能失败，按钮要一直点得到 */
.conn-bar {
  position: relative;
  z-index: 50;
  flex: none;
  align-items: center;
  margin: 0 8px 8px;
}
.conn-bar > svg {
  margin-top: 0;
}
.conn-bar > span {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
</style>
