<script setup lang="ts">
/**
 * 登录页（连接层、登录与注册页交付项）。文案照原型「登录（浏览器端）」。
 * 支持统一认证跳转：父级通过 sso 传“来自某接入系统”的参数，按钮文案随之变化
 * （供「统一登录页与群机器人界面」open-web-sso 复用）。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { ApiError, type ImClient } from '@im/core'
import { ImAlert } from '@im/ui'

const props = defineProps<{
  client: ImClient
  /** 来自接入系统的名称（统一认证跳转），无则普通登录。 */
  ssoSystem?: string
  /** 回到登录页的原因（本设备被远程擦除、退出时连不上服务器），显示在提示条里；清空时提示也撤掉。 */
  notice?: string
}>()

const emit = defineEmits<{
  'logged-in': []
  'go-register': [{ username?: string; rejectReason?: string }]
}>()

const username = ref(localStorage.getItem('im.username') ?? '')
const password = ref('')
const remember = ref(username.value !== '')
const submitting = ref(false)
const errorMsg = ref('')
const errorKind = ref<'warn' | 'bad' | 'info'>('bad')
const lockedRetryAfter = ref(0)
const pendingUsername = ref('')
const changeMode = ref(false)
const oldPassword = ref('')
const newPassword = ref('')
const changeError = ref('')
const policyText = ref('8 位以上，含大小写字母和数字')

const ssoMode = computed(() => props.ssoSystem !== undefined)

watch(
  () => props.notice,
  (text, old) => {
    if (!text) {
      if (errorMsg.value === old) errorMsg.value = ''
      return
    }
    errorMsg.value = text
    errorKind.value = 'warn'
  },
  { immediate: true },
)
const loginButtonText = computed(() => (ssoMode.value ? '登录并返回该系统' : '登录'))

function rememberUsername(): void {
  if (remember.value) localStorage.setItem('im.username', username.value)
  else localStorage.removeItem('im.username')
}

async function submit(): Promise<void> {
  if (changeMode.value) return submitChangePassword()
  errorMsg.value = ''
  submitting.value = true
  try {
    const outcome = await props.client.login(username.value.trim(), password.value)
    rememberUsername()
    if (outcome === 'must-change-password') {
      changeMode.value = true
      void props.client.passwordPolicy().then(loadPolicy).catch(() => {})
      return
    }
    emit('logged-in')
  } catch (e) {
    showLoginError(e)
  } finally {
    submitting.value = false
  }
}

function showLoginError(e: unknown): void {
  if (!(e instanceof ApiError)) {
    errorMsg.value = '无法连接服务器，请确认内网连接后重试'
    errorKind.value = 'bad'
    return
  }
  switch (e.code) {
    case 'wrong_password':
      errorMsg.value = e.msg // 照原型：密码错误，还可尝试 2 次；连续输错 5 次锁定 15 分钟
      errorKind.value = 'warn'
      break
    case 'account_locked':
      errorMsg.value = e.msg || '账号已锁定，请稍后再试'
      errorKind.value = 'warn'
      lockedRetryAfter.value = Number(e.details.retry_after ?? 0)
      tickLocked()
      break
    case 'registration_pending':
      pendingUsername.value = username.value.trim()
      errorMsg.value = `工号 ${pendingUsername.value} 的注册申请还在审核中，审核通过后才能登录。`
      errorKind.value = 'info'
      break
    case 'registration_rejected': {
      pendingUsername.value = username.value.trim()
      const reason = String(e.details.reason ?? '未说明原因')
      errorMsg.value = `工号 ${pendingUsername.value} 的注册申请被退回：${reason}`
      errorKind.value = 'warn'
      break
    }
    default:
      errorMsg.value = e.msg
      errorKind.value = 'bad'
  }
}

const lockedCountdown = ref(0)
function tickLocked(): void {
  lockedCountdown.value = lockedRetryAfter.value
  const timer = setInterval(() => {
    lockedCountdown.value -= 1
    if (lockedCountdown.value <= 0) clearInterval(timer)
  }, 1000)
}

function goRegisterWithReason(): void {
  const reason = errorMsg.value.match(/被退回：(.+)$/)?.[1]
  emit('go-register', { username: pendingUsername.value || username.value, rejectReason: reason })
}

async function loadPolicy(policy: { min_length: number; rules: string[] }): Promise<void> {
  const parts: string[] = [`${policy.min_length} 位以上`]
  if (policy.rules.includes('upper_lower')) parts.push('含大小写字母')
  if (policy.rules.includes('digit')) parts.push('含数字')
  if (policy.rules.includes('char_classes'))
    parts.push(`至少包含 N 类字符`) // 占位：admin 配置时由 details 给出
  if (policy.rules.includes('not_username')) parts.push('不能与工号相同')
  policyText.value = parts.join('，')
}

async function submitChangePassword(): Promise<void> {
  changeError.value = ''
  if (newPassword.value !== (document.getElementById('confirm') as HTMLInputElement | null)?.value) {
    changeError.value = '两次输入的新密码不一致'
    return
  }
  try {
    await props.client.changePassword(oldPassword.value, newPassword.value)
    emit('logged-in')
  } catch (e) {
    changeError.value = e instanceof ApiError ? e.msg : '修改失败，请重试'
  }
}

onMounted(() => {
  // 首次登录强制改密也可能在刷新会话后出现
  if (props.client.state === 'must-change-password') {
    changeMode.value = true
    void props.client.passwordPolicy().then(loadPolicy).catch(() => {})
  }
})
</script>

<template>
  <div class="login-page">
    <aside class="brand">
      <h1 class="brand-name">
        局域网聊天工作台
      </h1>
      <p class="brand-tag">
        单位内网专用 · 不连公网
      </p>
      <p class="brand-slogan">
        沟通和协同，全部留在内网
      </p>
      <p class="brand-desc">
        单聊、群聊、文件、公告和工作台应用在一个地方完成。聊天记录和文件只存在单位自己的服务器上。
      </p>
      <div class="brand-points">
        <div class="point">
          <b>数据不出内网</b><span>传输和存储全程加密，不依赖任何公网服务</span>
        </div>
        <div class="point">
          <b>双机主备</b><span>两台服务器主备，一台故障另一台自动接管</span>
        </div>
        <div class="point">
          <b>断网也能聊</b><span>服务器都连不上时，桌面端自动切到局域网直连</span>
        </div>
      </div>
      <div class="brand-download">
        <span>还没装桌面客户端？</span>
        <a
          href="/download"
          @click.prevent
        >下载 Windows 客户端</a>
        <span class="dl-note">从本单位服务器下载 · 支持 Windows 10 / 11 · 约 10 MB</span>
      </div>
    </aside>

    <main class="panel">
      <h2 class="panel-title">
        登录
      </h2>
      <p class="panel-sub">
        统一认证 · 服务器 im.local
      </p>

      <div
        v-if="ssoMode"
        class="sso-banner"
      >
        <b>{{ ssoSystem }}（单点登录测试系统）</b>
        <span>请求用你的账号登录。登录后自动返回该系统；在本浏览器登录过一次，其他内网系统也不用再输入密码。</span>
      </div>

      <ImAlert
        v-if="errorMsg"
        :kind="errorKind"
        :text="errorMsg"
      />

      <template v-if="!changeMode">
        <label class="field">
          <span class="field-label">账号</span>
          <input
            v-model="username"
            type="text"
            autocomplete="username"
            @keyup.enter="submit"
          >
          <span class="field-hint">用工号和本系统密码登录，单位内网系统都用这个账号</span>
        </label>
        <label class="field">
          <span class="field-label">密码</span>
          <input
            v-model="password"
            type="password"
            autocomplete="current-password"
            @keyup.enter="submit"
          >
        </label>
        <div
          v-if="lockedCountdown > 0"
          class="locked"
        >
          锁定中，约 {{ Math.ceil(lockedCountdown / 60) }} 分钟后可重试
        </div>
        <div class="row">
          <label class="remember"><input
            v-model="remember"
            type="checkbox"
          >记住账号</label>
          <span class="forgot">忘记密码请联系管理员重置</span>
        </div>
        <button
          class="primary"
          type="button"
          :disabled="submitting"
          @click="submit"
        >
          {{ submitting ? '正在登录…' : loginButtonText }}
        </button>
        <div class="row">
          <span>还没有账号？</span>
          <a
            data-test="go-register"
            @click.prevent="emit('go-register', {})"
          >自助注册</a>
          <a
            v-if="errorKind === 'warn' && errorMsg.includes('被退回')"
            @click.prevent="goRegisterWithReason"
          >修改后重新申请</a>
        </div>
      </template>

      <template v-else>
        <ImAlert
          kind="warn"
          text="首次登录需要修改密码；修改前只能改密或退出。"
        />
        <label class="field">
          <span class="field-label">当前密码</span>
          <input
            v-model="oldPassword"
            type="password"
            autocomplete="current-password"
          >
        </label>
        <label class="field">
          <span class="field-label">新密码</span>
          <input
            v-model="newPassword"
            type="password"
            autocomplete="new-password"
          >
          <span class="field-hint">密码要求：{{ policyText }}</span>
        </label>
        <label class="field">
          <span class="field-label">确认新密码</span>
          <input
            id="confirm"
            type="password"
            autocomplete="new-password"
          >
        </label>
        <ImAlert
          v-if="changeError"
          kind="bad"
          :text="changeError"
        />
        <button
          class="primary"
          type="button"
          @click="submitChangePassword"
        >
          修改密码并进入
        </button>
      </template>

      <p class="audit">
        本系统的聊天记录和文件可能被审计
      </p>
      <p class="server-status">
        内网连接正常 · 服务器 im.local
      </p>
    </main>
  </div>
</template>

<style scoped>
.login-page {
  min-height: 100vh;
  display: grid;
  grid-template-columns: minmax(0, 1.1fr) minmax(360px, 480px);
  background: var(--frame);
}
.brand {
  padding: var(--s12) var(--s10);
  display: flex;
  flex-direction: column;
  gap: var(--s3);
}
.brand-name { margin: 0; font-size: 24px; }
.brand-tag { margin: 0; color: var(--link); font-size: 13px; }
.brand-slogan { margin: 0; font-size: 20px; font-weight: 600; }
.brand-desc { margin: 0; color: var(--ink2); line-height: 22px; max-width: 480px; }
.brand-points { display: flex; flex-direction: column; gap: var(--s3); margin-top: var(--s4); }
.point { display: flex; flex-direction: column; gap: 2px; }
.point b { font-size: 14px; }
.point span { color: var(--ink3); font-size: 13px; }
.brand-download { margin-top: auto; display: flex; flex-direction: column; gap: 4px; font-size: 13px; color: var(--ink2); }
.brand-download a { align-self: flex-start; line-height: 28px; color: var(--link); cursor: pointer; }
.dl-note { color: var(--ink3); font-size: 12px; }
.panel {
  align-self: center;
  justify-self: center;
  width: min(400px, 92vw);
  background: var(--sheet);
  border: 1px solid var(--sheet-ln);
  border-radius: var(--r-sheet);
  box-shadow: var(--sheet-sh);
  padding: var(--s6);
  display: flex;
  flex-direction: column;
  gap: var(--s3);
}
.panel-title { margin: 0; font-size: 20px; }
.panel-sub { margin: 0; color: var(--ink3); font-size: 13px; }
.sso-banner { background: var(--bl-bg); border: 1px solid var(--bl-ln); border-radius: var(--r-ctl-sm); padding: var(--s2) var(--s3); display: flex; flex-direction: column; gap: 4px; font-size: 13px; }
.field { display: flex; flex-direction: column; gap: 4px; }
.field-label { font-size: 13px; color: var(--ink2); }
.field input {
  height: var(--h-ipt);
  border: 1px solid var(--inp-ln);
  border-radius: var(--r-ctl-sm);
  background: var(--inp);
  color: var(--ink);
  padding: 0 var(--s2);
}
.field-hint { color: var(--ink3); font-size: 12px; }
.row { display: flex; align-items: center; justify-content: space-between; font-size: 13px; color: var(--ink3); }
.row a { color: var(--link); cursor: pointer; }
.remember { min-height: 28px; display: flex; align-items: center; gap: 6px; }
.primary {
  height: var(--h-lg);
  border: none;
  border-radius: var(--r-ctl);
  background: var(--bl);
  color: var(--on-bl);
  font-size: 14px;
  cursor: pointer;
}
.primary:hover { background: var(--bl-hv); }
.primary:disabled { opacity: 0.6; cursor: default; }
.locked { color: var(--warn-tx); font-size: 13px; }
.audit { margin: var(--s2) 0 0; color: var(--ink3); font-size: 12px; text-align: center; }
.server-status { margin: 0; color: var(--ok-tx); font-size: 12px; text-align: center; }
@media (max-width: 960px) {
  .login-page { grid-template-columns: 1fr; }
  .brand { display: none; }
}
</style>
