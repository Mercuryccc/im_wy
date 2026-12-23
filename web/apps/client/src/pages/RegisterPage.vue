<script setup lang="ts">
/**
 * 自助注册与审核页（连接层、登录与注册页交付项）。文案照原型「自助注册与审核」。
 * 三态：表单（提交/修改）→ 提交后状态（审核中/已通过/被退回）。
 * 被退回时从登录页跳入：带上工号，输入申请密码后即可查看原因并修改重提。
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError, formatClock, formatMessageTime, type ImClient } from '@im/core'
import type { AuthRegisterDept, AuthRegistration } from '@im/protocol'
import { ImAlert } from '@im/ui'

const props = defineProps<{ client: ImClient; initialUsername?: string; rejectReason?: string }>()
const emit = defineEmits<{ 'back-to-login': [] }>()

const api = props.client.api

type Registration = AuthRegistration

const view = ref<'form' | 'status'>('form')
const errorMsg = ref('')
const submitting = ref(false)

// 表单字段
const name = ref('')
const deptId = ref<number | undefined>()
const title = ref('')
const username = ref(props.initialUsername ?? '')
const phone = ref('')
const password = ref('')
const note = ref('')
const statusPassword = ref('') // 查询/修改申请用的申请密码
const departments = ref<AuthRegisterDept[]>([])
const registration = ref<Registration | undefined>()
const rejectBanner = ref(props.rejectReason ?? '')

const policyText = ref('8 位以上，含大小写字母和数字')
const step = computed(() => (registration.value ? (registration.value.status === 'approved' ? 3 : 2) : 1))

onMounted(() => {
  void api
    .registerDepartments()
    .then((res) => (departments.value = res.items))
    .catch(() => {})
  void api
    .passwordPolicy()
    .then((policy) => {
      const parts: string[] = [`${policy.min_length} 位以上`]
      if (policy.rules.includes('upper_lower')) parts.push('含大小写字母')
      if (policy.rules.includes('digit')) parts.push('含数字')
      if (policy.rules.includes('not_username')) parts.push('不能与工号相同')
      policyText.value = parts.join('，')
    })
    .catch(() => {})
})

async function submit(): Promise<void> {
  errorMsg.value = ''
  if (registration.value) return resubmit() // 已有申请：审核中修改 / 被退回重提，走 registerUpdate
  if (!name.value || !deptId.value || !username.value || !phone.value || !password.value) {
    errorMsg.value = '带 * 的为必填项'
    return
  }
  submitting.value = true
  try {
    registration.value = await api.register({
      name: name.value,
      dept_id: deptId.value,
      title: title.value || undefined,
      username: username.value.trim(),
      phone: phone.value.trim(),
      password: password.value,
      note: note.value || undefined,
    })
    statusPassword.value = password.value
    view.value = 'status'
  } catch (e) {
    errorMsg.value = e instanceof ApiError ? e.msg : '提交失败，请重试'
  } finally {
    submitting.value = false
  }
}

async function queryStatus(): Promise<void> {
  errorMsg.value = ''
  try {
    registration.value = await api.registerStatus({
      username: username.value.trim() || props.initialUsername || '',
      password: statusPassword.value,
    })
    view.value = 'status'
  } catch (e) {
    if (e instanceof ApiError && e.code === 'wrong_password') errorMsg.value = e.msg
    else errorMsg.value = e instanceof ApiError ? e.msg : '查询失败，请重试'
  }
}

/** 修改申请（审核中或被退回）：字段同提交，密码可不填沿用原密码。 */
async function resubmit(): Promise<void> {
  errorMsg.value = ''
  submitting.value = true
  try {
    registration.value = await api.registerUpdate({
      username: registration.value?.username ?? username.value,
      password: statusPassword.value,
      application: {
        name: name.value || registration.value?.name || '',
        dept_id: deptId.value ?? 0,
        title: title.value || undefined,
        username: username.value.trim() || registration.value?.username || '',
        phone: phone.value.trim() || registration.value?.phone || '',
        ...(password.value ? { password: password.value } : {}),
        note: note.value || undefined,
      },
    })
    rejectBanner.value = ''
    view.value = 'status'
  } catch (e) {
    errorMsg.value = e instanceof ApiError ? e.msg : '提交失败，请重试'
  } finally {
    submitting.value = false
  }
}

function backToForm(): void {
  errorMsg.value = ''
  view.value = 'form'
}

const statusText = computed(() =>
  registration.value
    ? registration.value.status === 'pending'
      ? '审核中'
      : registration.value.status === 'approved'
        ? '已通过'
        : '已退回'
    : '',
)

/** 提交时间照原型写“今天 09:26”；不是今天的带日期。 */
const submittedText = computed(() => {
  const ms = Date.parse(registration.value?.submitted_at ?? '')
  if (Number.isNaN(ms)) return '—'
  const text = formatMessageTime(ms)
  return text === formatClock(ms) ? `今天 ${text}` : text
})
</script>

<template>
  <div class="register-page">
    <div class="head">
      <h1>局域网聊天工作台</h1>
      <span class="tag">单位内网专用 · 不连公网</span>
    </div>

    <main class="card">
      <h2>申请开通账号</h2>
      <p class="sub">
        填写以下信息提交申请，管理员审核通过后即可登录。
      </p>

      <div class="steps">
        <div
          class="step"
          :class="{ done: step >= 1 }"
        >
          <i>1</i><span>填写并提交</span>
        </div>
        <div
          class="step"
          :class="{ done: step >= 2 }"
        >
          <i>2</i><span>管理员审核</span>
        </div>
        <div
          class="step"
          :class="{ done: step >= 3 }"
        >
          <i>3</i><span>开通账号</span>
        </div>
      </div>
      <p class="note">
        审核通过前不能登录；账号由系统管理员审核开通，一般在 1 个工作日内处理。
      </p>
      <a
        class="back"
        @click.prevent="emit('back-to-login')"
      >返回登录</a>

      <ImAlert
        v-if="errorMsg"
        kind="bad"
        :text="errorMsg"
      />

      <template v-if="view === 'form'">
        <h3 class="form-title">
          {{ rejectBanner ? '修改后重新提交' : '注册申请' }} <span class="req">带 * 的为必填项</span>
        </h3>
        <ImAlert
          v-if="rejectBanner"
          kind="warn"
          :text="`上次申请被退回：${rejectBanner}。请核对后重新提交。`"
        />
        <ImAlert
          v-if="registration"
          kind="info"
          :text="`已有申请：${registration.status === 'pending' ? '审核中' : registration.status === 'approved' ? '已通过' : '已退回'}；输入申请密码可查看进度。`"
        />

        <label class="field"><span class="req-l">姓名 *</span><input
          v-model="name"
          type="text"
        ></label>
        <label class="field">
          <span class="req-l">部门 *</span>
          <select v-model.number="deptId">
            <option
              :value="undefined"
              disabled
            >请选择部门</option>
            <option
              v-for="d in departments"
              :key="d.id"
              :value="d.id"
            >{{ d.name }}</option>
          </select>
        </label>
        <label class="field"><span>职务</span><input
          v-model="title"
          type="text"
        ></label>
        <label class="field"><span class="req-l">工号 *</span><input
          v-model="username"
          type="text"
        ><span class="hint">工号就是登录账号</span></label>
        <label class="field"><span class="req-l">手机号 *</span><input
          v-model="phone"
          type="tel"
        ></label>
        <label class="field"><span class="req-l">密码 *</span><input
          v-model="password"
          type="password"
        ><span class="hint">密码要求：{{ policyText }}</span></label>
        <label class="field"><span>申请说明</span><textarea
          v-model="note"
          rows="3"
          placeholder="例如：新入职，申请开通聊天工作台账号。"
        /></label>
        <p class="audit">
          提交即表示知晓：本系统的聊天记录和文件可能被审计
        </p>
        <div class="actions">
          <button
            type="button"
            class="ghost"
            @click="emit('back-to-login')"
          >
            取消
          </button>
          <button
            type="button"
            class="primary"
            :disabled="submitting"
            @click="submit"
          >
            {{ submitting ? '提交中…' : registration ? '重新提交' : '提交申请' }}
          </button>
        </div>
      </template>

      <template v-else-if="registration">
        <!-- 审核中 -->
        <template v-if="registration.status === 'pending'">
          <h3 class="form-title">
            已提交，等待管理员审核
          </h3>
          <p class="sub">
            审核通过前不能登录。管理员处理后，你可以用工号 {{ registration.username }} 和刚设置的密码登录；如被退回，会在登录页提示原因。
          </p>
        </template>
        <!-- 已通过 -->
        <template v-else-if="registration.status === 'approved'">
          <h3 class="form-title">
            账号已开通
          </h3>
          <p class="sub">
            你的申请已审核通过，现在可以用工号 {{ registration.username }} 和注册时设置的密码登录。
          </p>
        </template>
        <!-- 被退回 -->
        <template v-else>
          <h3 class="form-title">
            申请被退回
          </h3>
          <p class="sub">
            管理员没有通过这次申请，账号还不能登录。请按退回原因修改后重新提交。
          </p>
          <ImAlert
            kind="warn"
            :text="`退回原因：${registration.reject_reason ?? '未说明原因'}`"
          />
        </template>

        <dl class="meta">
          <div><dt>申请人</dt><dd>{{ registration.name }}{{ registration.dept_name ? ` · ${registration.dept_name}` : '' }}{{ registration.title ? ` · ${registration.title}` : '' }}</dd></div>
          <div><dt>工号</dt><dd>{{ registration.username }}</dd></div>
          <div><dt>提交时间</dt><dd>{{ submittedText }}</dd></div>
          <div><dt>审核人</dt><dd>{{ registration.reviewer?.name ?? '系统管理员' }}</dd></div>
          <div><dt>状态</dt><dd>{{ statusText }}</dd></div>
        </dl>

        <div class="query">
          <input
            v-model="statusPassword"
            type="password"
            placeholder="申请时设置的密码"
          >
          <button
            type="button"
            class="ghost"
            @click="queryStatus"
          >
            查看进度
          </button>
        </div>

        <div class="actions">
          <button
            type="button"
            class="ghost"
            @click="emit('back-to-login')"
          >
            返回登录
          </button>
          <button
            v-if="registration.status === 'pending'"
            type="button"
            class="ghost"
            @click="backToForm"
          >
            修改申请
          </button>
          <button
            v-if="registration.status === 'rejected'"
            type="button"
            class="primary"
            @click="backToForm"
          >
            修改后重新提交
          </button>
          <button
            v-if="registration.status === 'approved'"
            type="button"
            class="primary"
            @click="emit('back-to-login')"
          >
            去登录
          </button>
        </div>
      </template>

      <p class="audit">
        本系统的聊天记录和文件可能被审计
      </p>
    </main>
  </div>
</template>

<style scoped>
.register-page { min-height: 100vh; background: var(--frame); padding: var(--s8) var(--s4); }
.head { display: flex; align-items: baseline; gap: var(--s3); margin-bottom: var(--s5); }
.head h1 { margin: 0; font-size: 20px; }
.tag { color: var(--link); font-size: 13px; }
.card {
  max-width: 640px; margin: 0 auto; background: var(--sheet); border: 1px solid var(--sheet-ln);
  border-radius: var(--r-sheet); box-shadow: var(--sheet-sh); padding: var(--s6); display: flex; flex-direction: column; gap: var(--s3);
}
.card h2 { margin: 0; font-size: 18px; }
.sub { margin: 0; color: var(--ink2); font-size: 13px; line-height: 20px; }
.steps { display: flex; gap: var(--s3); }
.step { display: flex; align-items: center; gap: var(--s2); color: var(--ink3); font-size: 13px; }
.step i { font-style: normal; width: 24px; height: 24px; display: inline-flex; align-items: center; justify-content: center; border-radius: var(--r-pill); background: var(--gs); color: var(--ink3); }
.step.done { color: var(--ink); }
.step.done i { background: var(--bl); color: var(--on-bl); }
.note { margin: 0; color: var(--ink3); font-size: 12px; }
.back { color: var(--link); font-size: 13px; cursor: pointer; }
.form-title { margin: var(--s2) 0 0; font-size: 16px; display: flex; align-items: baseline; gap: var(--s3); }
.req { color: var(--ink3); font-size: 12px; font-weight: 400; }
.req-l { font-size: 13px; color: var(--ink2); }
.field { display: flex; flex-direction: column; gap: 4px; }
.field input, .field select, .field textarea {
  height: var(--h-ipt); border: 1px solid var(--inp-ln); border-radius: var(--r-ctl-sm);
  background: var(--inp); color: var(--ink); padding: 0 var(--s2); font-family: var(--f);
}
.field textarea { height: auto; padding: var(--s2); }
.field textarea::placeholder { color: var(--ink3); }
.hint { color: var(--ink3); font-size: 12px; }
.audit { margin: var(--s2) 0 0; color: var(--ink3); font-size: 12px; text-align: center; }
.actions { display: flex; gap: var(--s3); justify-content: flex-end; }
.primary { height: var(--h-md); border: none; border-radius: var(--r-ctl); background: var(--bl); color: var(--on-bl); font-size: 14px; cursor: pointer; padding: 0 var(--s4); }
.primary:hover { background: var(--bl-hv); }
.ghost { height: var(--h-md); border: 1px solid var(--sheet-ln); border-radius: var(--r-ctl); background: var(--btn); color: var(--ink2); font-size: 14px; cursor: pointer; padding: 0 var(--s4); }
.ghost:hover { background: var(--btn-hv); }
.meta { margin: 0; display: flex; flex-direction: column; gap: var(--s2); }
.meta div { display: flex; gap: var(--s4); }
.meta dt { width: 64px; color: var(--ink3); font-size: 13px; }
.meta dd { margin: 0; font-size: 13px; color: var(--ink); }
.query { display: flex; gap: var(--s2); }
.query input { flex: 1; height: var(--h-ipt); border: 1px solid var(--inp-ln); border-radius: var(--r-ctl-sm); background: var(--inp); color: var(--ink); padding: 0 var(--s2); }
</style>
