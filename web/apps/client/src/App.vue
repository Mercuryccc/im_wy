<script setup lang="ts">
/**
 * 应用外壳：登录 / 注册 / 主界面三选一；浏览器打开 /download 时是下载页，不用登录，也不恢复会话。
 * 从接入系统跳来（/login?sso_req=…、sso_error=…）时是统一登录页：不管聊天有没有登录都显示，也不恢复聊天的会话。
 * 登录成功或页面刷新后恢复会话 → 启动应用会话（session.start：对账、通讯录、提醒），显示主界面；
 * 退出登录、令牌失效、被踢 → 连接层回到 anonymous，session 自己停下，界面回到登录页。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { im, MOCK_ENABLED } from './client'
import { clearAvatars } from './im/avatar'
import { isDesktop } from './desktop/bridge'
import { start } from './im/session'
import DownloadPage from './pages/DownloadPage.vue'
import LoginPage from './pages/LoginPage.vue'
import RegisterPage from './pages/RegisterPage.vue'
import { ssoEntryOf } from './pages/sso'
import MainShell from './shell/MainShell.vue'

const downloadPage = !isDesktop() && /^\/download\/?$/.test(location.pathname)
const view = ref<'main' | 'login' | 'register'>('login')
const registerPrefill = ref<{ username?: string; password?: string; rejectReason?: string }>({})
const sso = isDesktop() ? undefined : ssoEntryOf(location)
/** 登录页上方的提示：被强制下线（在别处登录、管理员操作等），断线期间登录失效，本设备被管理员远程擦除，或退出时连不上服务器，回到登录页时说明。 */
const loginNotice = ref<string>()
im.onWiped((msg) => (loginNotice.value = msg))
im.onKicked(({ msg }) => (loginNotice.value = msg || '你已被下线，请重新登录'))
/** 进过主界面。没登录过的人打开页面，恢复会话被拒也会通知失效，那时不提示。 */
let entered = false
im.onSessionExpired(() => {
  if (entered) loginNotice.value = '登录已失效，请重新登录'
})
const LOGOUT_PENDING_TEXT = '已在本机退出登录。现在连不上服务器，恢复连接后会自动让服务器上的这次登录失效。'
im.onLogoutPending((pending) => {
  if (pending) loginNotice.value = LOGOUT_PENDING_TEXT
  else if (loginNotice.value === LOGOUT_PENDING_TEXT) loginNotice.value = undefined
})

// 连接层的状态本身不是响应式的：镜像一份，登录、恢复会话、退出后界面才会切换
const netState = ref(im.state)
im.onStateChange((state) => (netState.value = state))

// 先读响应式的 netState 再读 im.user：im.user 不是响应式的，放在前面 && 会短路，订阅不到状态变化
const signedIn = computed(() => netState.value !== 'anonymous' && netState.value !== 'must-change-password' && !!im.user)

const activeView = computed(() => {
  if (view.value === 'register') return 'register'
  return signedIn.value ? 'main' : 'login'
})

watch(signedIn, (ok, was) => {
  entered = ok
  if (ok) {
    loginNotice.value = undefined
    start()
  } else if (was) clearAvatars()
})

function goRegister(prefill: typeof registerPrefill.value = {}): void {
  registerPrefill.value = prefill
  view.value = 'register'
}

function backToLogin(): void {
  registerPrefill.value = {}
  view.value = 'login'
}

onMounted(() => {
  if (downloadPage || sso) return
  if (signedIn.value) {
    start()
    return
  }
  // 开发用假后端：?mockUser=工号 直接登录（密码见 dev/mock-data.ts），方便截图和手工检查
  if (MOCK_ENABLED) {
    const user = new URLSearchParams(location.search).get('mockUser')
    if (user) void im.login(user, 'Test1234')
    return
  }
  // 页面刷新后内存无令牌：凭 Cookie 刷新恢复会话（auth.md「浏览器里的多个页面」）
  void im.loadSession().catch(() => {})
})
</script>

<template>
  <DownloadPage
    v-if="downloadPage"
    :client="im"
  />
  <RegisterPage
    v-else-if="activeView === 'register'"
    :client="im"
    :initial-username="registerPrefill.username"
    :initial-password="registerPrefill.password"
    :reject-reason="registerPrefill.rejectReason"
    @back-to-login="backToLogin"
  />
  <LoginPage
    v-else-if="activeView === 'login'"
    :client="im"
    :sso="sso"
    :notice="loginNotice"
    @logged-in="view = 'main'"
    @go-register="goRegister"
  />
  <MainShell v-else />
</template>
