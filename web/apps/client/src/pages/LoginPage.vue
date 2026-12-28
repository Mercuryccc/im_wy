<script setup lang="ts">
/**
 * 登录页（连接层、登录与注册页交付项），布局和文案照原型「登录（浏览器端）」。
 * 从接入系统跳转过来时（sso），页面说明是谁请求登录，登录后跳回那个系统，不登录聊天；不能登录时整页显示原因。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ApiError, DEFAULT_PASSWORD_POLICY, formatFileSize, passwordRules, type ImClient } from '@im/core'
import type { ClientLatestResponse, ClientPackage } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { isDesktop } from '../desktop/bridge'
import AuthFrame from './AuthFrame.vue'
import FieldError from './FieldError.vue'
import PasswordInput from './PasswordInput.vue'
import PasswordRules from './PasswordRules.vue'
import { serverHost, serverUrlOf } from './server'
import { useSso, type SsoEntry } from './sso'

const props = defineProps<{
  client: ImClient
  /** 从接入系统跳来时页面地址带的参数，无则普通登录。 */
  sso?: SsoEntry
  /** 回到登录页的原因（被强制下线、本设备被远程擦除、退出时连不上服务器），显示在提示条里；清空时提示也撤掉。 */
  notice?: string
}>()

const emit = defineEmits<{
  'logged-in': []
  /** 从“被退回”过去时带上工号和刚输入的密码（只在内存里），注册页用它取回上次的申请。 */
  'go-register': [{ username?: string; password?: string; rejectReason?: string }]
}>()

const FEATURES: { icon: IconName; title: string; text: string }[] = [
  { icon: 'shield-check', title: '数据不出内网', text: '传输和存储全程加密，不依赖任何公网服务' },
  { icon: 'server', title: '双机主备', text: '两台服务器主备，一台故障另一台自动接管' },
  { icon: 'share', title: '断网也能聊', text: '服务器都连不上时，桌面端自动切到局域网直连' },
]

const username = ref(localStorage.getItem('im.username') ?? '')
const password = ref('')
const remember = ref(username.value !== '')
const submitting = ref(false)
/** 表单上方的提示条。 */
const note = ref<{ kind: 'warn' | 'bad' | 'info'; text: string; rejected?: string }>()
/** 密码框下面的错误：密码不对、账号锁定。 */
const passwordError = ref('')

const host = computed(() => serverHost(props.client))
const from = props.sso && useSso(props.client, props.sso, (url) => location.assign(url))
const system = computed(() => from?.app.value)
const problem = computed(() => from?.problem.value)
/** 登录请求还没读到，不知道是哪个系统，先不放表单。 */
const reading = computed(() => !!from && !problem.value && !system.value)
const iconFailed = ref(false)
const icon = computed(() => (system.value && !iconFailed.value ? props.client.sso.iconUrl(system.value) : undefined))
const loginText = computed(() => (system.value ? `登录并返回${/^[a-z\d]/i.test(system.value.name) ? ' ' : ''}${system.value.name}` : '登录'))
const title = computed(() => (changeMode.value ? '修改密码' : (problem.value?.title ?? '登录')))

async function loadSso(): Promise<void> {
  await from?.load()
  if (from?.hint.value) username.value = from.hint.value
}

/** 登录后按浏览器的“后退”回来：页面还是跳走前的样子，按现在的状态重来。 */
function onPageShow(e: PageTransitionEvent): void {
  if (!e.persisted || !from) return
  submitting.value = false
  password.value = ''
  void loadSso()
}

watch(
  () => props.notice,
  (text, old) => {
    if (text) note.value = { kind: 'warn', text }
    else if (note.value?.text === old) note.value = undefined
  },
  { immediate: true },
)

async function submit(): Promise<void> {
  if (submitting.value) return
  note.value = undefined
  stopCountdown()
  submitting.value = true
  let leaving = false
  try {
    if (from) {
      leaving = await from.login(username.value.trim(), password.value)
      if (leaving) keepUsername()
      return
    }
    const outcome = await props.client.login(username.value.trim(), password.value)
    keepUsername()
    if (outcome === 'must-change-password') startChange()
    else emit('logged-in')
  } catch (e) {
    showLoginError(e)
  } finally {
    submitting.value = leaving // 正在跳回接入系统，别让人再点一次
  }
}

function keepUsername(): void {
  if (remember.value) localStorage.setItem('im.username', username.value)
  else localStorage.removeItem('im.username')
}

function showLoginError(e: unknown): void {
  if (!(e instanceof ApiError)) {
    note.value = { kind: 'bad', text: '无法连接服务器，请确认内网连接后重试' }
    return
  }
  const account = username.value.trim()
  switch (e.code) {
    case 'wrong_password':
      passwordError.value = e.msg // 服务端给全文：密码错误，还可尝试 2 次；连续输错 5 次锁定 15 分钟
      break
    case 'account_locked':
      startCountdown(e.msg || '账号已锁定，请稍后再试', Number(e.details.retry_after ?? 0))
      break
    case 'registration_pending':
      note.value = { kind: 'info', text: `工号 ${account} 的注册申请还在审核中，审核通过后才能登录。` }
      break
    case 'registration_rejected': {
      const reason = String(e.details.reason ?? '未说明原因')
      note.value = { kind: 'bad', text: `工号 ${account} 的注册申请被退回：${reason}`, rejected: reason }
      break
    }
    case 'password_change_required':
      note.value = { kind: 'warn', text: '你的账号要先修改密码。请先登录聊天工作台修改密码，再回到原系统登录。' }
      break
    default:
      note.value = { kind: 'bad', text: e.msg }
  }
}

// ---- 账号锁定：还剩几分钟 ----

let timer: ReturnType<typeof setInterval> | undefined

function stopCountdown(): void {
  clearInterval(timer)
  passwordError.value = ''
}

function startCountdown(msg: string, seconds: number): void {
  const until = Date.now() + seconds * 1000
  const show = (): void => {
    const left = Math.ceil((until - Date.now()) / 60_000)
    if (seconds > 0 && left <= 0) return stopCountdown()
    passwordError.value = left > 0 ? `${msg}（约 ${left} 分钟后可重试）` : msg
  }
  show()
  if (seconds > 0) timer = setInterval(show, 1000)
}

// 首次登录强制改密：刷新页面后凭 Cookie 恢复会话，本页打开以后才知道
const offState = props.client.onStateChange((state) => state === 'must-change-password' && startChange())

onBeforeUnmount(() => {
  offState()
  clearInterval(timer)
  window.removeEventListener('pageshow', onPageShow)
})

function reapply(): void {
  emit('go-register', { username: username.value.trim(), password: password.value, rejectReason: note.value?.rejected })
}

// ---- 首次登录强制改密 ----

const changeMode = ref(false)
const oldPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const changeError = ref('')
const policy = ref(DEFAULT_PASSWORD_POLICY)
const rules = computed(() => passwordRules(policy.value, newPassword.value, props.client.user?.username ?? username.value.trim()))

function startChange(): void {
  if (changeMode.value) return
  changeMode.value = true
  void props.client.passwordPolicy().then((p) => (policy.value = p)).catch(() => {})
}

async function submitChange(): Promise<void> {
  if (submitting.value) return
  changeError.value = ''
  if (newPassword.value !== confirmPassword.value) {
    changeError.value = '两次输入的新密码不一致'
    return
  }
  submitting.value = true
  try {
    await props.client.changePassword(oldPassword.value, newPassword.value)
    emit('logged-in')
  } catch (e) {
    changeError.value = e instanceof ApiError ? e.msg : '修改失败，请重试'
  } finally {
    submitting.value = false
  }
}

async function leaveChange(): Promise<void> {
  changeMode.value = false
  password.value = oldPassword.value = newPassword.value = confirmPassword.value = changeError.value = ''
  await props.client.logout()
}

// ---- 桌面客户端下载：没有安装包、取不到时整块不显示 ----

const pkg = ref<ClientPackage>()
const pkgText = computed(() =>
  pkg.value ? ['从本单位服务器下载', pkg.value.min_os && `支持 ${pkg.value.min_os}`, pkg.value.size > 0 && `约 ${formatFileSize(pkg.value.size)}`].filter(Boolean).join(' · ') : '',
)

onMounted(() => {
  void loadSso()
  window.addEventListener('pageshow', onPageShow)
  if (props.client.state === 'must-change-password') startChange()
  if (isDesktop()) return
  void props.client.rest
    .get<ClientLatestResponse>('/client/latest', { platform: 'windows' })
    .then((r) => (pkg.value = r.package ?? undefined))
    .catch(() => {})
})
</script>

<template>
  <AuthFrame
    :client="client"
    title="沟通和协同，全部留在内网"
    desc="单聊、群聊、文件、公告和工作台应用在一个地方完成。聊天记录和文件只存在单位自己的服务器上。"
  >
    <template #hero>
      <ul class="feat">
        <li
          v-for="f in FEATURES"
          :key="f.icon"
        >
          <span class="fti"><ImIcon :name="f.icon" /></span>
          <span><b>{{ f.title }}</b><span>{{ f.text }}</span></span>
        </li>
      </ul>
    </template>
    <template
      v-if="pkg"
      #foot
    >
      <span class="lb">还没装桌面客户端？</span>
      <a
        class="btn"
        :href="serverUrlOf(client, pkg.url)"
        :download="pkg.file_name"
      ><ImIcon
        name="download"
        :size="16"
      />下载 Windows 客户端</a>
      <span class="t-cap c-ink3 num">{{ pkgText }}</span>
    </template>

    <section
      class="lf"
      aria-labelledby="lf-t"
    >
      <div class="lfh">
        <h2 id="lf-t">
          {{ title }}
        </h2>
        <p>{{ changeMode ? '首次登录需要修改密码；修改前只能改密或退出。' : `统一认证${host ? ` · 服务器 ${host}` : ''}` }}</p>
      </div>

      <form
        v-if="changeMode"
        class="lfp"
        @submit.prevent="submitChange"
      >
        <div class="fld">
          <label
            class="flb"
            for="lg-old"
          >当前密码</label>
          <PasswordInput
            id="lg-old"
            v-model="oldPassword"
            large
            autocomplete="current-password"
          />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="lg-new"
          >新密码</label>
          <PasswordInput
            id="lg-new"
            v-model="newPassword"
            large
            autocomplete="new-password"
            aria-describedby="lg-rules"
          />
          <PasswordRules
            id="lg-rules"
            :rules="rules"
          />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="lg-confirm"
          >确认新密码</label>
          <PasswordInput
            id="lg-confirm"
            v-model="confirmPassword"
            large
            :error="!!changeError"
            autocomplete="new-password"
          />
          <FieldError :text="changeError" />
        </div>
        <button
          type="submit"
          class="btn btn-p btn-lg go"
          :disabled="submitting"
        >
          {{ submitting ? '正在提交…' : '修改密码并进入' }}
        </button>
        <div class="lfoot">
          <span>现在不改？</span>
          <a
            href="#"
            @click.prevent="leaveChange"
          >退出登录</a>
        </div>
      </form>

      <div
        v-else-if="problem"
        class="lfp"
        data-test="sso-problem"
      >
        <div
          class="note"
          :class="problem.retry ? 's-bad' : 's-warn'"
          role="alert"
        >
          <ImIcon
            name="warn"
            :size="16"
          />
          <span>{{ problem.text }}</span>
        </div>
        <button
          v-if="problem.retry"
          type="button"
          class="btn btn-lg go"
          @click="loadSso"
        >
          重试
        </button>
      </div>

      <p
        v-else-if="reading"
        class="t-cap c-ink3"
        role="status"
      >
        正在读取登录请求…
      </p>

      <template v-else>
        <div
          v-if="system"
          class="card ssoc"
          role="status"
        >
          <span class="fti"><img
            v-if="icon"
            :src="icon"
            alt=""
            @error="iconFailed = true"
          ><ImIcon
            v-else
            name="shield-check"
            :size="18"
          /></span>
          <p><b>{{ system.name }}</b>请求用你的账号登录。登录后自动返回该系统；在本浏览器登录过一次，其他内网系统也不用再输入密码。</p>
        </div>

        <form
          class="lfp"
          @submit.prevent="submit"
        >
          <div
            v-if="note"
            class="note"
            :class="`s-${note.kind}`"
            :role="note.kind === 'bad' ? 'alert' : 'status'"
            data-test="login-note"
          >
            <ImIcon
              :name="note.kind === 'info' ? 'clock' : 'warn'"
              :size="16"
            />
            <span>{{ note.text }}<a
              v-if="note.rejected"
              href="#"
              class="lnk"
              @click.prevent="reapply"
            >修改后重新申请</a></span>
          </div>
          <div class="fld">
            <label
              class="flb"
              for="lg-acc"
            >账号</label>
            <input
              id="lg-acc"
              v-model="username"
              class="ipt ipt-lg"
              type="text"
              placeholder="工号"
              autocomplete="username"
            >
            <span class="help">用工号和本系统密码登录，单位内网系统都用这个账号</span>
          </div>
          <div class="fld">
            <label
              class="flb"
              for="lg-pw"
            >密码</label>
            <PasswordInput
              id="lg-pw"
              v-model="password"
              large
              :error="!!passwordError"
              autocomplete="current-password"
            />
            <FieldError :text="passwordError" />
          </div>
          <div class="lrow">
            <label class="ck"><input
              v-model="remember"
              type="checkbox"
            ><i />记住账号</label>
            <span class="t-cap c-ink3">忘记密码请联系管理员重置</span>
          </div>
          <button
            type="submit"
            class="btn btn-p btn-lg go"
            :disabled="submitting"
          >
            <span class="ell">{{ submitting ? '正在登录…' : loginText }}</span>
          </button>
        </form>
        <div class="lfoot">
          <span>还没有账号？</span>
          <a
            href="#"
            data-test="go-register"
            @click.prevent="emit('go-register', {})"
          >自助注册</a>
        </div>
      </template>
    </section>
  </AuthFrame>
</template>

<style scoped>
.feat { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 20px; }
.feat li { display: flex; align-items: center; gap: 16px; }
.feat li > span:last-child { display: flex; flex-direction: column; }
.feat b { font-size: 15px; line-height: 22px; font-weight: 500; }
.feat li > span > span { font-size: 13px; line-height: 20px; color: var(--ink3); }
.fti { flex: none; width: 40px; height: 40px; border-radius: 12px; background: var(--card); box-shadow: 0 0 0 1px var(--card-ln), var(--card-sh); color: var(--ink2); display: flex; align-items: center; justify-content: center; }
.lf { width: 400px; max-width: 100%; display: flex; flex-direction: column; gap: 24px; }
.lfh h2 { margin: 0; font-size: 22px; line-height: 30px; font-weight: 700; letter-spacing: .02em; }
.lfh p { margin: 4px 0 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
.lfp { display: flex; flex-direction: column; gap: 20px; }
.lnk { font-weight: 500; }
.lrow { margin-top: -4px; min-height: 28px; display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.go { width: 100%; height: 44px; font-size: 15px; }
.ssoc { padding: 16px; display: flex; align-items: flex-start; gap: 16px; }
.ssoc .fti { background: var(--gs); box-shadow: none; }
.ssoc .fti img { width: 100%; height: 100%; border-radius: inherit; object-fit: cover; }
.ssoc p { min-width: 0; margin: 0; font-size: 14px; line-height: 22px; color: var(--ink2); overflow-wrap: anywhere; }
.ssoc b { font-weight: 500; color: var(--ink); }
.lfoot { padding-top: 14px; border-top: 1px solid var(--hl); display: flex; align-items: center; justify-content: center; gap: 4px; font-size: 13px; line-height: 20px; color: var(--ink3); }
.lfoot a { padding: 4px; line-height: 20px; font-weight: 500; }
</style>
