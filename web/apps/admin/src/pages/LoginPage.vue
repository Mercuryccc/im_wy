<script setup lang="ts">
/**
 * 后台登录页（后台框架交付项）：文案与聊天登录页一致（原型 Login），
 * 仅副标题标注“管理后台”。登录后取 /auth/me 的角色；没有后台角色
 * （普通用户）提示无权访问。
 */
import { ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '@im/core'
import { ImAlert } from '@im/ui'
import { MUST_CHANGE, NO_ROLE, useAuthStore } from '../auth'

const router = useRouter()
const auth = useAuthStore()
const username = ref(localStorage.getItem('im.admin_username') ?? '')
const password = ref('')
const submitting = ref(false)
const errorMsg = ref('')
/** 后台只在浏览器里用，页面的来源就是服务器。 */
const host = location.host
const errorKind = ref<'warn' | 'bad' | 'info'>('bad')

// 停在登录页时也可能来新的说明（换地址又取了一次会话）：页面不会重新挂载，要跟着换
watch(() => auth.notice, (notice) => {
  if (!notice) return
  errorMsg.value = notice
  errorKind.value = 'info'
  auth.notice = ''
}, { immediate: true })

async function submit(): Promise<void> {
  errorMsg.value = ''
  submitting.value = true
  try {
    const outcome = await auth.login(username.value.trim(), password.value)
    if (outcome === 'must-change-password') {
      errorMsg.value = MUST_CHANGE
      errorKind.value = 'info'
      return
    }
    if (!auth.hasAdminRole()) {
      errorMsg.value = NO_ROLE
      errorKind.value = 'warn'
      return
    }
    localStorage.setItem('im.admin_username', username.value.trim())
    await router.replace('/')
  } catch (e) {
    if (!(e instanceof ApiError)) {
      errorMsg.value = '无法连接服务器，请确认内网连接后重试'
      errorKind.value = 'bad'
    } else if (e.code === 'wrong_password') {
      errorMsg.value = e.msg
      errorKind.value = 'warn'
    } else if (e.code === 'account_locked') {
      errorMsg.value = e.msg || '账号已锁定，请稍后再试'
      errorKind.value = 'warn'
    } else {
      errorMsg.value = e.msg
      errorKind.value = 'bad'
    }
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="admin-login">
    <main class="card">
      <h1 class="title">
        管理后台
      </h1>
      <p class="sub">
        局域网聊天工作台 · 统一认证 · 服务器 {{ host }}
      </p>
      <ImAlert
        v-if="errorMsg"
        :kind="errorKind"
        :text="errorMsg"
      />
      <label class="field">
        <span>账号</span>
        <input
          v-model="username"
          type="text"
          autocomplete="username"
          @keyup.enter="submit"
        >
      </label>
      <label class="field">
        <span>密码</span>
        <input
          v-model="password"
          type="password"
          autocomplete="current-password"
          @keyup.enter="submit"
        >
      </label>
      <button
        class="primary"
        type="button"
        :disabled="submitting"
        @click="submit"
      >
        {{ submitting ? '正在登录…' : '登录' }}
      </button>
    </main>
  </div>
</template>

<style scoped>
.admin-login { min-height: 100vh; display: flex; align-items: center; justify-content: center; background: var(--frame); }
.card {
  width: min(380px, 92vw); background: var(--sheet); border: 1px solid var(--sheet-ln);
  border-radius: var(--r-sheet); box-shadow: var(--sheet-sh); padding: var(--s6);
  display: flex; flex-direction: column; gap: var(--s3);
}
.title { margin: 0; font-size: 20px; }
.sub { margin: 0; color: var(--ink3); font-size: 13px; }
.field { display: flex; flex-direction: column; gap: 4px; }
.field span { font-size: 13px; color: var(--ink2); }
.field input {
  height: var(--h-ipt); border: 1px solid var(--inp-ln); border-radius: var(--r-ctl-sm);
  background: var(--inp); color: var(--ink); padding: 0 var(--s2);
}
.primary { height: var(--h-lg); border: none; border-radius: var(--r-ctl); background: var(--bl); color: var(--on-bl); font-size: 14px; cursor: pointer; }
.primary:hover { background: var(--bl-hv); }
.primary:disabled { opacity: 0.6; cursor: default; }
</style>
