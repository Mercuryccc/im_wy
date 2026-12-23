<script setup lang="ts">
/**
 * 后台登录页（后台框架交付项）：文案与聊天登录页一致（原型 Login），
 * 仅副标题标注“管理后台”。登录后取 /auth/me 的角色；没有后台角色
 * （普通用户）提示无权访问。
 */
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { ApiError } from '@im/core'
import { ImAlert } from '@im/ui'
import { useAuthStore } from '../auth'

const router = useRouter()
const auth = useAuthStore()
const username = ref(localStorage.getItem('im.admin_username') ?? '')
const password = ref('')
const submitting = ref(false)
const errorMsg = ref('')
const errorKind = ref<'warn' | 'bad' | 'info'>('bad')

async function submit(): Promise<void> {
  errorMsg.value = ''
  submitting.value = true
  try {
    const outcome = await auth.login(username.value.trim(), password.value)
    if (outcome === 'must-change-password') {
      errorMsg.value = '首次登录需要修改密码：请先在聊天客户端登录并修改密码，再回到后台。'
      errorKind.value = 'info'
      return
    }
    if (!auth.hasAdminRole()) {
      errorMsg.value = '你的账号没有后台管理权限，如有疑问请联系系统管理员。'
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
        局域网聊天工作台 · 统一认证 · 服务器 im.local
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
      <p class="audit">
        本系统的聊天记录和文件可能被审计
      </p>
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
.audit { margin: var(--s2) 0 0; color: var(--ink3); font-size: 12px; text-align: center; }
</style>
