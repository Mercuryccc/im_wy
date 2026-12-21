<script setup lang="ts">
// 应用外壳（acct-core-login）：登录/注册/主界面切换。
// 主界面骨架由前端工程骨架交付；真实会话界面由 im-web-main 实现。
import { computed, onMounted, ref } from 'vue'
import { im } from './client'
import LoginPage from './pages/LoginPage.vue'
import RegisterPage from './pages/RegisterPage.vue'

const view = ref<'main' | 'login' | 'register'>('login')
const registerPrefill = ref<{ username?: string; rejectReason?: string }>({})
const ssoSystem = ref<string | undefined>(new URLSearchParams(location.search).get('sso') ?? undefined)

const activeView = computed(() => {
  if (view.value === 'register') return 'register'
  if (im.state === 'anonymous') return 'login'
  if (im.state === 'must-change-password') return 'login'
  return 'main'
})

onMounted(() => {
  // 页面刷新后内存无令牌：凭 Cookie 刷新恢复会话（auth.md「浏览器里的多个页面」）
  void im.loadSession().finally(() => {
    if (im.state !== 'anonymous' && im.state !== 'must-change-password') view.value = 'main'
  })
})

function goRegister(prefill: { username?: string; rejectReason?: string } = {}): void {
  registerPrefill.value = prefill
  view.value = 'register'
}
</script>

<template>
  <RegisterPage
    v-if="activeView === 'register'"
    :client="im"
    :initial-username="registerPrefill.username"
    :reject-reason="registerPrefill.rejectReason"
    @back-to-login="view = 'login'"
  />
  <LoginPage
    v-else-if="activeView === 'login'"
    :client="im"
    :sso-system="ssoSystem"
    @logged-in="view = 'main'"
    @go-register="goRegister"
  />
  <template v-else>
    <!-- 主界面骨架；真实界面由 im-web-main 交付 -->
    <div class="shell">
      <header class="titlebar">
        <span class="titlebar-name">局域网聊天工作台</span>
        <span class="titlebar-note">已登录：{{ im.user?.display_name }} · 连接状态 {{ im.connection ?? '—' }}</span>
        <button
          class="logout"
          type="button"
          @click="im.logout()"
        >
          退出登录
        </button>
      </header>
      <div class="columns">
        <aside class="col-nav">
          <div class="nav-item is-active">
            会话
          </div>
          <div class="nav-item">
            通讯录
          </div>
        </aside>
        <section class="col-list">
          <p class="placeholder">
            会话列表（im-web-main）
          </p>
        </section>
        <main class="col-chat">
          <p class="placeholder">
            聊天区（im-web-main）
          </p>
        </main>
      </div>
    </div>
  </template>
</template>

<style scoped>
.shell { display: flex; flex-direction: column; height: 100vh; background: var(--frame); }
.titlebar { display: flex; align-items: center; gap: var(--s3); padding: var(--s2) var(--s4); border-bottom: 1px solid var(--sheet-ln); }
.titlebar-name { font-size: 16px; font-weight: 600; }
.titlebar-note { color: var(--ink3); font-size: 12px; }
.logout { margin-left: auto; border: 1px solid var(--sheet-ln); background: var(--btn); color: var(--ink2); border-radius: var(--r-ctl-sm); padding: 4px var(--s3); font-size: 12px; cursor: pointer; }
.columns { flex: 1; display: grid; grid-template-columns: 200px 320px 1fr; min-height: 0; }
.col-nav { background: var(--side); border-right: 1px solid var(--hl); padding: var(--s3) var(--s2); }
.nav-item { padding: var(--s2) var(--s3); border-radius: var(--r-ctl); color: var(--ink2); font-size: 13px; }
.nav-item.is-active { background: var(--gs); color: var(--ink); }
.col-list { background: var(--sheet); border-right: 1px solid var(--sheet-ln); }
.col-chat { background: var(--sheet); }
.placeholder { color: var(--ink4); font-size: 13px; padding: var(--s4); }
</style>
