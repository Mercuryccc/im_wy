<script setup lang="ts">
/**
 * 登录页和注册页的外框（原型 .au）：左边是产品介绍（标题、说明和插槽 hero、foot），右边的工作区放表单；
 * 工作区顶上是服务器状态和深浅色切换，左上角的插槽 back 放返回按钮。
 * 服务器状态真的探测过才写“正常”：正常时 30 秒查一次，不正常时 10 秒查一次。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { probeServer, serverStateText, type ImClient, type ServerState } from '@im/core'
import { ImThemeToggle } from '@im/ui'
import AppLogo from '../components/AppLogo.vue'
import { serverHost, serverUrlOf } from './server'

const props = defineProps<{ client: ImClient; title: string; desc: string }>()

const state = ref<ServerState>('checking')
const text = computed(() => serverStateText(state.value, serverHost(props.client)))

let timer: ReturnType<typeof setTimeout> | undefined
let turn = 0

async function check(): Promise<void> {
  clearTimeout(timer)
  const mine = ++turn
  const next = await probeServer(serverUrlOf(props.client, '/readyz'))
  if (mine !== turn) return
  state.value = next
  timer = setTimeout(check, next === 'ready' ? 30_000 : 10_000)
}

onMounted(() => {
  void check()
  window.addEventListener('online', check)
  window.addEventListener('offline', check)
})
onBeforeUnmount(() => {
  turn++
  clearTimeout(timer)
  window.removeEventListener('online', check)
  window.removeEventListener('offline', check)
})
</script>

<template>
  <div class="au">
    <aside
      class="aside"
      aria-label="产品介绍"
    >
      <div class="bl">
        <AppLogo :size="64" />
        <span><b>局域网聊天工作台</b><small>单位内网专用 · 不连公网</small></span>
      </div>
      <div class="hero">
        <div>
          <h1>{{ title }}</h1>
          <p>{{ desc }}</p>
        </div>
        <slot name="hero" />
      </div>
      <div class="afoot">
        <slot name="foot" />
      </div>
    </aside>
    <div class="sheet">
      <main class="ap">
        <div class="atop">
          <slot name="back" />
          <span class="fx" />
          <template v-if="text">
            <span
              class="srv"
              :class="state"
              role="status"
            ><i v-if="state !== 'unknown'" />{{ text }}</span>
            <span
              class="vl"
              aria-hidden="true"
            />
          </template>
          <ImThemeToggle />
        </div>
        <div class="ac">
          <slot />
        </div>
      </main>
    </div>
  </div>
</template>

<style scoped>
.au { height: 100vh; display: flex; overflow: hidden; background: var(--frame); }
.sheet { margin: 8px 8px 8px 0; }
.aside { flex: 0 0 720px; min-height: 0; overflow: auto; padding: 40px 64px 40px 56px; display: flex; flex-direction: column; }
.bl { display: flex; align-items: center; gap: 16px; }
.bl > span { display: flex; flex-direction: column; }
.bl b { font-size: 22px; line-height: 30px; font-weight: 700; letter-spacing: .02em; }
.bl small { font-size: 13px; line-height: 20px; color: var(--ink3); }
.hero { max-width: 560px; margin: auto 0; padding: 24px 0; display: flex; flex-direction: column; gap: 40px; }
.hero h1 { margin: 0; font-size: 28px; line-height: 36px; font-weight: 700; }
.hero p { margin: 12px 0 0; font-size: 15px; line-height: 24px; color: var(--ink2); }
.afoot { display: flex; flex-direction: column; gap: 12px; align-items: flex-start; }
.ap { flex: 1; min-width: 0; overflow: auto; position: relative; padding: 72px 48px; display: flex; flex-direction: column; }
.atop { position: absolute; top: 16px; left: 24px; right: 16px; display: flex; align-items: center; gap: 12px; }
.fx { flex: 1; }
.srv { min-width: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.srv i { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--neu); box-shadow: 0 0 0 3px var(--neu-bg); }
.srv.ready i { background: var(--ok); box-shadow: 0 0 0 3px var(--ok-ring); }
.srv.unready { color: var(--warn-tx); }
.srv.unready i { background: var(--warn); box-shadow: 0 0 0 3px var(--warn-bg); }
.srv.down { color: var(--bad-tx); }
.srv.down i { background: var(--bad); box-shadow: 0 0 0 3px var(--bad-bg); }
.vl { width: 1px; height: 20px; background: var(--hl); }
/* 放得下时居中，放不下时从顶上开始滚动（居中对齐会把上面一截裁掉） */
.ac { max-width: 100%; margin: auto; }
@media (min-width: 2400px) {
  .aside { flex-basis: 880px; }
}
@media (max-width: 1439px) {
  .aside { flex-basis: 480px; padding: 32px 32px 32px 40px; }
  .hero { gap: 32px; }
}
@media (max-width: 1100px) {
  .aside { display: none; }
  .sheet { margin-left: 8px; }
  .ap { padding-left: 24px; padding-right: 24px; }
}
@media (max-height: 820px) {
  .ap { padding-top: 60px; padding-bottom: 24px; }
}
</style>
