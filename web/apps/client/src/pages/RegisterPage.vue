<script setup lang="ts">
/**
 * 自助注册与审核页（连接层、登录与注册页交付项），布局和文案照原型「自助注册与审核」。
 * 左边是申请进度，右边是申请表或提交后的状态（审核中、已通过、已退回）。
 * 从登录页的“修改后重新申请”进来时带着工号和刚输入的密码：取回上次的申请，填好表单让人直接改。
 */
import { computed, onMounted, reactive, ref } from 'vue'
import { ApiError, DEFAULT_PASSWORD_POLICY, formatClock, formatMessageTime, passwordRules, type ImClient } from '@im/core'
import type { AuthRegisterDept, AuthRegistration } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { isDesktop } from '../desktop/bridge'
import AuthFrame from './AuthFrame.vue'
import FieldError from './FieldError.vue'
import PasswordInput from './PasswordInput.vue'
import PasswordRules from './PasswordRules.vue'

const props = defineProps<{ client: ImClient; initialUsername?: string; initialPassword?: string; rejectReason?: string }>()
const emit = defineEmits<{ 'back-to-login': [] }>()

const api = props.client.api

const view = ref<'form' | 'status'>('form')
const errorMsg = ref('')
const submitting = ref(false)
const form = reactive({ name: '', dept_id: undefined as number | undefined, title: '', username: props.initialUsername ?? '', phone: '', password: '', note: '' })
type Field = keyof typeof form
const errors = ref<Partial<Record<Field, string>>>({})
const departments = ref<AuthRegisterDept[]>([])
const deptsFailed = ref(false)
/** 已经提交过的申请；没有就是新申请。 */
const registration = ref<AuthRegistration>()
/** 申请时设置的密码，查进度、改申请都要用；只在内存里。 */
let applyPassword = props.initialPassword ?? ''

const policy = ref(DEFAULT_PASSWORD_POLICY)
const rules = computed(() => passwordRules(policy.value, form.password, form.username.trim()))
const rejected = computed(() => (registration.value ? registration.value.status === 'rejected' : !!props.rejectReason))
const rejectReason = computed(() => registration.value?.reject_reason ?? props.rejectReason ?? '未说明原因')

async function loadDepartments(): Promise<void> {
  deptsFailed.value = false
  try {
    departments.value = (await api.registerDepartments()).items
  } catch {
    deptsFailed.value = true
  }
}

onMounted(() => {
  void loadDepartments()
  void api.passwordPolicy().then((p) => (policy.value = p)).catch(() => {})
  if (props.initialUsername && applyPassword) void restore()
})

/** 取回上次的申请；取不到就留着空表单和退回原因。 */
async function restore(): Promise<void> {
  try {
    apply(await api.registerStatus({ username: props.initialUsername!, password: applyPassword }))
    if (registration.value?.status !== 'rejected') view.value = 'status'
  } catch {
    // 登录页已经说明了退回原因
  }
}

function apply(reg: AuthRegistration): void {
  registration.value = reg
  Object.assign(form, { name: reg.name, dept_id: reg.dept_id, title: reg.title ?? '', username: reg.username, phone: reg.phone, password: '', note: reg.note ?? '' })
}

const REQUIRED: [Field, string][] = [['name', '请填写姓名'], ['dept_id', '请选择部门'], ['username', '请填写工号'], ['phone', '请填写手机号'], ['password', '请设置密码']]
const SERVER_FIELD: Partial<Record<Field, string>> = { name: '姓名最多 32 个字', dept_id: '这个部门不能选，请重新选择', title: '职务最多 32 个字', username: '工号只能用字母、数字、- 和 _', phone: '手机号应为 11 位数字', note: '申请说明最多 200 个字' }
/** 同一个输入框有几种错法的，按服务端给的原因（“字段:原因”）写。 */
const SERVER_REASON: Record<string, string> = { 'username:too_long': '工号最多 32 个字符' }

function showError(e: unknown, fallback: string): void {
  if (!(e instanceof ApiError)) {
    errorMsg.value = fallback
    return
  }
  if (e.code === 'username_taken') errors.value = { username: e.msg }
  else if (e.code === 'weak_password') errors.value = { password: e.msg }
  else {
    const bad = e.code === 'invalid_request' && e.details.fields && typeof e.details.fields === 'object' ? Object.entries(e.details.fields) : []
    for (const [f, reason] of bad) if (f in SERVER_FIELD) errors.value[f as Field] = SERVER_REASON[`${f}:${reason}`] ?? SERVER_FIELD[f as Field]
    if (Object.keys(errors.value).length === 0) errorMsg.value = e.msg
  }
}

async function submit(): Promise<void> {
  if (submitting.value) return
  errorMsg.value = ''
  const old = registration.value
  // 改申请时密码可以不填，沿用原来的
  errors.value = Object.fromEntries(REQUIRED.filter(([f]) => !(typeof form[f] === 'string' ? (form[f] as string).trim() : form[f]) && !(f === 'password' && old)))
  if (Object.keys(errors.value).length > 0) return
  const application = {
    name: form.name.trim(),
    dept_id: form.dept_id!,
    title: form.title.trim() || undefined,
    username: form.username.trim(),
    phone: form.phone.replace(/\s/g, ''),
    password: form.password || undefined,
    note: form.note.trim() || undefined,
    platform: isDesktop() ? 'windows' : 'web',
  }
  submitting.value = true
  try {
    const next = old
      ? await api.registerUpdate({ username: old.username, password: applyPassword, application })
      : await api.register(application)
    if (form.password) applyPassword = form.password
    apply(next)
    view.value = 'status'
  } catch (e) {
    showError(e, '提交失败，请重试')
  } finally {
    submitting.value = false
  }
}

async function refresh(): Promise<void> {
  if (submitting.value || !registration.value) return
  errorMsg.value = ''
  submitting.value = true
  try {
    apply(await api.registerStatus({ username: registration.value.username, password: applyPassword }))
  } catch (e) {
    errorMsg.value = e instanceof ApiError ? e.msg : '查询失败，请重试'
  } finally {
    submitting.value = false
  }
}

function edit(): void {
  errorMsg.value = ''
  errors.value = {}
  view.value = 'form'
}

// ---- 进度和状态的文字 ----

/** 时间照原型写“今天 09:26”；不是今天的带日期。 */
function timeText(at: string | undefined): string {
  const ms = Date.parse(at ?? '')
  if (Number.isNaN(ms)) return ''
  const text = formatMessageTime(ms)
  return text === formatClock(ms) ? `今天 ${text}` : text
}

type StepState = 'todo' | 'cur' | 'done' | 'wait' | 'bad'
const STEP_LABEL: Record<StepState, string> = { cur: '当前步骤', todo: '未开始', done: '已完成', wait: '进行中', bad: '已退回' }
const STEP_ICON: Partial<Record<StepState, IconName>> = { done: 'check', wait: 'clock', bad: 'close' }

const steps = computed(() => {
  const reg = registration.value
  const step = (title: string, state: StepState, text: string) => ({ title, state, text })
  const last = '通过后可直接登录'
  if (view.value === 'form' || !reg) {
    return [step('填写并提交', 'cur', rejected.value ? '按退回原因修改后重新提交' : '姓名、部门、联系方式'), step('管理员审核', 'todo', '由系统管理员或部门管理员处理'), step('开通账号', 'todo', last)]
  }
  const first = step('填写并提交', 'done', `已提交 · ${timeText(reg.submitted_at)}`)
  const by = (verb: string): string => [`${reg.reviewer?.name ?? '管理员'}${verb}`, timeText(reg.reviewed_at)].filter(Boolean).join(' · ')
  if (reg.status === 'approved') return [first, step('管理员审核', 'done', by('已通过')), step('开通账号', 'done', '账号已开通，可以登录')]
  if (reg.status === 'rejected') return [first, step('管理员审核', 'bad', by('已退回')), step('开通账号', 'todo', last)]
  return [first, step('管理员审核', 'wait', '审核中，请耐心等待'), step('开通账号', 'todo', last)]
})

const reviewer = computed(() => {
  const r = registration.value?.reviewer
  if (!r) return ''
  return [`${r.name}（${r.role === 'dept_admin' ? '部门管理员' : '系统管理员'}）`, timeText(registration.value?.reviewed_at)].filter(Boolean).join(' · ')
})

const status = computed(() => {
  const id = registration.value?.username ?? ''
  if (registration.value?.status === 'approved') {
    return { kind: 's-ok', icon: 'check-circle' as IconName, label: '已通过', title: '账号已开通', text: `你的申请已审核通过，现在可以用工号 ${id} 和注册时设置的密码登录。首次登录后请在“个人设置”里完善签名和分机。` }
  }
  if (registration.value?.status === 'rejected') {
    return { kind: 's-bad', icon: 'info' as IconName, label: '已退回', title: '申请被退回', text: '管理员没有通过这次申请，账号还不能登录。请按退回原因修改后重新提交。' }
  }
  return { kind: 's-info', icon: 'clock' as IconName, label: '审核中', title: '已提交，等待管理员审核', text: `审核通过前不能登录。管理员处理后，你可以用工号 ${id} 和刚设置的密码登录；如被退回，会在登录页提示原因。` }
})
</script>

<template>
  <AuthFrame
    :client="client"
    title="申请开通账号"
    desc="填写以下信息提交申请，管理员审核通过后即可登录。"
  >
    <template #hero>
      <div class="stw">
        <span class="lb">申请进度</span>
        <ol
          class="stp"
          aria-label="申请进度"
        >
          <li
            v-for="(s, i) in steps"
            :key="s.title"
            :class="`is-${s.state}`"
          >
            <span
              class="sn num"
              aria-hidden="true"
            ><ImIcon
              v-if="STEP_ICON[s.state]"
              :name="STEP_ICON[s.state]!"
              :size="14"
            /><template v-else>{{ i + 1 }}</template></span>
            <span class="stt"><b>{{ s.title }}</b><span class="num">{{ s.text }}</span></span>
            <span class="sr">{{ STEP_LABEL[s.state] }}</span>
          </li>
        </ol>
      </div>
    </template>
    <template #foot>
      <span class="t-cap c-ink3">审核通过前不能登录；账号由系统管理员或所选部门的部门管理员审核开通，一般在 1 个工作日内处理。</span>
    </template>
    <template #back>
      <button
        type="button"
        class="btn btn-t btn-sm"
        @click="emit('back-to-login')"
      >
        <ImIcon
          name="arrow-left"
          :size="16"
        />返回登录
      </button>
    </template>

    <form
      v-if="view === 'form' || !registration"
      class="rf"
      aria-labelledby="rf-t"
      novalidate
      @submit.prevent="submit"
    >
      <div class="rfh">
        <h2 id="rf-t">
          {{ registration || rejected ? '修改申请' : '填写申请' }}
        </h2>
        <span class="help">带 <b class="req">*</b> 的为必填项</span>
      </div>
      <div
        v-if="rejected"
        class="note s-bad"
        role="alert"
      >
        <ImIcon
          name="warn"
          :size="16"
        />
        <span>上次申请被退回：{{ rejectReason }}<span
          v-if="reviewer"
          class="t-cap c-ink2 rby"
        >{{ reviewer }}</span></span>
      </div>
      <div class="rg">
        <div class="fld">
          <label
            class="flb"
            for="rf-name"
          >姓名<b class="req">*</b></label>
          <input
            id="rf-name"
            v-model="form.name"
            class="ipt"
            :class="{ 'is-err': errors.name }"
            type="text"
            autocomplete="name"
          >
          <FieldError :text="errors.name" />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="rf-dept"
          >部门<b class="req">*</b></label>
          <span class="sel">
            <select
              id="rf-dept"
              v-model="form.dept_id"
              class="ipt"
              :class="{ 'is-err': errors.dept_id, none: form.dept_id === undefined }"
            >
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
            <ImIcon
              name="chevron-down"
              :size="16"
            />
          </span>
          <span
            v-if="deptsFailed"
            class="help errt"
            role="alert"
          >
            <ImIcon
              name="info"
              :size="14"
            />部门列表没有取到
            <button
              type="button"
              class="lk"
              @click="loadDepartments"
            >
              重试
            </button>
          </span>
          <FieldError
            v-else
            :text="errors.dept_id"
          />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="rf-title"
          >职务</label>
          <input
            id="rf-title"
            v-model="form.title"
            class="ipt"
            :class="{ 'is-err': errors.title }"
            type="text"
            autocomplete="organization-title"
          >
          <FieldError :text="errors.title" />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="rf-username"
          >工号<b class="req">*</b></label>
          <input
            id="rf-username"
            v-model="form.username"
            class="ipt"
            :class="{ 'is-err': errors.username }"
            type="text"
            autocomplete="username"
          >
          <FieldError :text="errors.username" />
          <span
            v-if="!errors.username"
            class="help"
          >工号就是登录账号</span>
        </div>
        <div class="fld">
          <label
            class="flb"
            for="rf-phone"
          >手机号<b class="req">*</b></label>
          <input
            id="rf-phone"
            v-model="form.phone"
            class="ipt num"
            :class="{ 'is-err': errors.phone }"
            type="tel"
            autocomplete="tel"
          >
          <FieldError :text="errors.phone" />
        </div>
        <div class="fld">
          <label
            class="flb"
            for="rf-password"
          >设置密码<b
            v-if="!registration"
            class="req"
          >*</b></label>
          <PasswordInput
            id="rf-password"
            v-model="form.password"
            :error="!!errors.password"
            autocomplete="new-password"
            aria-describedby="rf-rules"
            :placeholder="registration ? '不填则沿用原密码' : ''"
          />
          <FieldError :text="errors.password" />
        </div>
      </div>
      <PasswordRules
        id="rf-rules"
        :rules="rules"
      />
      <div class="fld">
        <label
          class="flb"
          for="rf-note"
        >申请说明</label>
        <textarea
          id="rf-note"
          v-model="form.note"
          class="ipt ta"
          :class="{ 'is-err': errors.note }"
          rows="3"
          placeholder="例如：新入职，申请开通聊天工作台账号。"
        />
        <FieldError :text="errors.note" />
      </div>
      <FieldError :text="errorMsg" />
      <div class="rff">
        <button
          type="button"
          class="btn btn-lg"
          @click="registration ? (view = 'status') : emit('back-to-login')"
        >
          取消
        </button>
        <button
          type="submit"
          class="btn btn-p btn-lg"
          :disabled="submitting"
        >
          {{ submitting ? '提交中…' : registration || rejected ? '重新提交' : '提交申请' }}
        </button>
      </div>
    </form>

    <section
      v-else
      class="rs"
      aria-labelledby="rs-t"
    >
      <span
        class="rsi"
        :class="status.kind"
      ><ImIcon
        :name="status.icon"
        :size="28"
      /></span>
      <h2 id="rs-t">
        {{ status.title }}
      </h2>
      <p>{{ status.text }}</p>
      <div
        v-if="registration.status === 'rejected'"
        class="note s-bad"
      >
        <ImIcon
          name="warn"
          :size="16"
        />
        <span><b>退回原因：</b>{{ rejectReason }}</span>
      </div>
      <dl class="card rsd">
        <div><dt>申请人</dt><dd>{{ [registration.name, registration.dept_name, registration.title].filter(Boolean).join(' · ') }}</dd></div>
        <div>
          <dt>工号</dt><dd class="num">
            {{ registration.username }}
          </dd>
        </div>
        <div>
          <dt>提交时间</dt><dd class="num">
            {{ timeText(registration.submitted_at) || '—' }}
          </dd>
        </div>
        <div>
          <dt>审核人</dt><dd class="num">
            {{ reviewer || '管理员' }}
          </dd>
        </div>
        <div>
          <dt>状态</dt><dd>
            <span
              class="st"
              :class="status.kind"
            ><i />{{ status.label }}</span>
            <button
              v-if="registration.status === 'pending'"
              type="button"
              class="btn btn-t btn-sm"
              :disabled="submitting"
              @click="refresh"
            >
              刷新进度
            </button>
          </dd>
        </div>
      </dl>
      <FieldError :text="errorMsg" />
      <div class="rsa">
        <button
          v-if="registration.status === 'pending'"
          type="button"
          class="btn btn-lg"
          @click="edit"
        >
          修改申请
        </button>
        <button
          type="button"
          class="btn btn-lg"
          :class="{ 'btn-p': registration.status !== 'rejected' }"
          @click="emit('back-to-login')"
        >
          {{ registration.status === 'approved' ? '去登录' : '返回登录' }}
        </button>
        <button
          v-if="registration.status === 'rejected'"
          type="button"
          class="btn btn-p btn-lg"
          @click="edit"
        >
          修改后重新提交
        </button>
      </div>
    </section>
  </AuthFrame>
</template>

<style scoped>
.stw { display: flex; flex-direction: column; gap: 16px; }
.stp { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; }
.stp li { position: relative; display: flex; align-items: flex-start; gap: 16px; padding-bottom: 24px; }
.stp li:last-child { padding-bottom: 0; }
.stp li:not(:last-child)::after { content: ""; position: absolute; left: 15px; top: 36px; bottom: 4px; width: 2px; border-radius: 1px; background: var(--hl); }
.stp .is-done:not(:last-child)::after { background: var(--ok-ln); }
.sn { flex: none; width: 32px; height: 32px; border-radius: 50%; background: var(--gs); color: var(--ink2); display: flex; align-items: center; justify-content: center; font-size: 13px; line-height: 20px; font-weight: 700; }
.is-cur .sn { background: var(--bl); color: var(--on-bl); box-shadow: var(--focus); }
.is-done .sn { background: var(--ok-bg); color: var(--ok-tx); box-shadow: inset 0 0 0 1px var(--ok-ln); }
.is-wait .sn { background: var(--info-bg); color: var(--info-tx); box-shadow: inset 0 0 0 1px var(--info-ln); }
.is-bad .sn { background: var(--bad-bg); color: var(--bad-tx); box-shadow: inset 0 0 0 1px var(--bad-ln); }
.stt { min-width: 0; padding-top: 5px; display: flex; flex-direction: column; }
.stt b { font-size: 15px; line-height: 22px; font-weight: 500; }
.stt span { font-size: 13px; line-height: 20px; color: var(--ink3); }
.is-todo .stt b { color: var(--ink2); font-weight: 400; }
.is-wait .stt span { color: var(--info-tx); }
.is-bad .stt span { color: var(--bad-tx); }
.is-done .stt span { color: var(--ok-tx); }
.rf { width: 640px; max-width: 100%; display: flex; flex-direction: column; gap: 20px; }
.rfh { display: flex; align-items: baseline; justify-content: space-between; gap: 16px; }
.rfh h2, .rs h2 { margin: 0; font-size: 22px; line-height: 30px; font-weight: 700; letter-spacing: .02em; }
.rby { margin-left: 8px; }
.rg { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 20px 24px; align-items: start; }
.rf .sel { display: flex; }
.rf .none { color: var(--ink3); }
.rf option { background: var(--ovl); color: var(--ink); }
.rf .ta { resize: none; }
.rff { padding-top: 20px; border-top: 1px solid var(--hl); display: flex; justify-content: flex-end; gap: 8px; }
.rff .btn { min-width: 96px; }
.rs { width: 560px; max-width: 100%; display: flex; flex-direction: column; align-items: center; gap: 12px; text-align: center; }
.rsi { width: 64px; height: 64px; margin-bottom: 8px; border-radius: 20px; display: flex; align-items: center; justify-content: center; }
.rsi.s-info { background: var(--info-bg); color: var(--info-tx); }
.rsi.s-ok { background: var(--ok-bg); color: var(--ok-tx); }
.rsi.s-bad { background: var(--bad-bg); color: var(--bad-tx); }
.rs > p { margin: 0 0 8px; max-width: 480px; font-size: 14px; line-height: 22px; color: var(--ink2); }
.rs .note { align-self: stretch; text-align: left; }
.rs .note b { font-weight: 500; }
.rsd { align-self: stretch; margin: 4px 0 0; padding: 4px 20px; text-align: left; }
.rsd > div { min-height: 44px; display: grid; grid-template-columns: 88px minmax(0, 1fr); align-items: center; gap: 16px; font-size: 14px; line-height: 22px; }
.rsd > div + div { border-top: 1px solid var(--hl); }
.rsd dt { font-size: 13px; color: var(--ink3); }
.rsd dd { margin: 0; overflow-wrap: anywhere; }
.rsd .btn { margin-left: 8px; }
.rsa { margin-top: 16px; display: flex; gap: 8px; }
.rsa .btn { min-width: 112px; }
@media (max-width: 720px) {
  .rg { grid-template-columns: minmax(0, 1fr); }
}
</style>
