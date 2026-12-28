<script setup lang="ts">
/**
 * 登录与密码策略（原型 AdminDevices 中间的卡片）。保存接口整份替换，所以保存前和最新的合并（见 api/merge.ts）。
 * 改允许登录的 IP 段要先确认：写错了会让别人登录不了；自己的 IP 不在里面时服务端不收。
 */
import { ApiError } from '@im/core'
import type { AdminLoginSettingsResponse } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { fieldErrors, reasonOf } from '../../api/http'
import { changedByOthers, merge } from '../../api/merge'
import { getLogin, putLogin } from '../../api/settings'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminForm, UnitInput, confirmDanger, failResult, okResult } from '../../components/common'
import { IPS_MAX, POLICY_NAMES, ipsProblem, splitIps, toForm, toSettings, type PolicyForm } from './loginPolicy'

const DEVICES = [
  { key: 'windows', label: 'Windows 客户端' },
  { key: 'web', label: '浏览器' },
  { key: 'mobile', label: '手机 App' },
] as const
const EXCEED = [{ value: 'kick_oldest', label: '新登录生效，同类旧终端自动下线' }, { value: 'reject', label: '拒绝新登录' }]
const CLASSES = [
  { value: 0, label: '不要求' },
  { value: 2, label: '2 类（大写、小写、数字、符号中）' },
  { value: 3, label: '3 类（大写、小写、数字、符号中）' },
  { value: 4, label: '4 类（大写、小写、数字、符号都要有）' },
]
const rules = { ips: [{ validator: (_: unknown, text: string, done: (e?: Error) => void) => done(ipsProblem(text) ? new Error(ipsProblem(text)) : undefined), trigger: 'blur' }] }

/** 打开（或上次保存）时的内容；form 是正在改的。 */
const base = ref<PolicyForm>()
const form = ref<PolicyForm>()
const defaults = ref<PolicyForm>()
const loading = ref(false)
const errors = ref<Record<string, string>>({})
const editor = ref<{ submit: () => Promise<void> }>()

/** 要提交的内容：IP 段去掉空行和重复的再比。 */
const mine = computed(() => form.value && { ...form.value, ips: splitIps(form.value.ips).join('\n') })
/** 锁定时长按分钟显示，填了才换算成秒；正在清空时先是空的，离开输入框才变成最小值。 */
const minutes = computed({ get: () => form.value!.lock && Math.round(form.value!.lock / 60), set: (v) => (form.value!.lock = v && v * 60) })
const dirty = computed(() => !!base.value && !!mine.value && !!merge(base.value, mine.value, base.value).patch)

function show(res: AdminLoginSettingsResponse): void {
  base.value = toForm(res.settings)
  form.value = { ...base.value }
  defaults.value = toForm(res.defaults)
}

/** 自己的 IP 不在允许的 IP 段里，服务端没有收：说明要加上哪个地址；不是这个错误返回空。 */
const excluded = (e: unknown): string => (e instanceof ApiError && e.code === 'self_ip_excluded' ? `你现在的 IP ${String(e.details.ip ?? '')} 不在里面，保存后你自己也登录不了，请加上它所在的 IP 段` : '')

async function run(work: () => Promise<void>): Promise<void> {
  loading.value = true
  errors.value = {}
  try {
    await work()
  } catch (e) {
    const ips = excluded(e) || fieldErrors(e, { 'ip_allowlist.invalid': '有的不是 IP 地址或 IP 段，没有保存', 'ip_allowlist.too_many': `最多 ${IPS_MAX} 条，没有保存` }).ip_allowlist
    if (ips) errors.value = { ips }
    else failResult(reasonOf(e, { invalid: '有的设置不符合要求，没有保存', out_of_range: '有的数字超出允许的范围，没有保存' }))
  } finally {
    loading.value = false
  }
}
const load = (): Promise<void> => run(async () => show(await getLogin()))
onMounted(load)

function confirmIps(ips: string[]): Promise<boolean> {
  const some = ips.length > 5 ? `${ips.slice(0, 5).join('、')} 等 ${ips.length} 个地址段` : ips.join('、')
  return confirmDanger(ips.length ? `只允许从 ${some} 登录？` : '不再限制登录的 IP？', {
    title: '修改允许登录的 IP 段', confirmText: '确认修改',
    detail: ips.length ? '范围外的终端不能再登录，已登录的不受影响。请确认所有办公地点的 IP 段都在里面。' : '保存后，能连到服务器的任何终端都可以登录。',
  })
}

async function save(): Promise<void> {
  const [old, edited] = [base.value, mine.value]
  if (!old || !edited) return
  if (edited.ips !== old.ips && !(await confirmIps(splitIps(edited.ips)))) return
  await run(async () => {
    const latest = toForm((await getLogin()).settings)
    const merged = merge(old, edited, latest)
    const refill = (): void => void ([base.value, form.value] = [latest, merged.next])
    if (merged.clash.length) {
      refill()
      return failResult(changedByOthers('登录与密码策略', merged, (k) => POLICY_NAMES[k]))
    }
    try {
      show(await putLogin(toSettings(merged.next)))
    } catch (e) {
      // 没改 IP 段也会碰到：别人刚改了它，自己的 IP 不在新的里面。换成最新的，才看得到要改哪里
      if (latest.ips === old.ips || !excluded(e)) throw e
      refill()
      errors.value = { ips: `允许登录的 IP 段刚被别人改过，已换成最新的；${excluded(e)}` }
      return
    }
    okResult('登录与密码策略已保存')
  })
}

function restore(): void {
  if (!defaults.value) return
  form.value = { ...defaults.value }
  errors.value = {}
  okResult(dirty.value ? '已填入默认设置，保存后生效' : '现在就是默认设置')
}
</script>

<template>
  <AdminCard
    title="登录与密码策略"
    sub="修改会写入操作日志"
  >
    <div
      v-if="!form"
      v-loading="loading"
      class="empty"
    >
      <template v-if="!loading">
        登录与密码策略没有取到
        <el-button @click="load">
          重新加载
        </el-button>
      </template>
    </div>
    <AdminForm
      v-else
      ref="editor"
      :model="form"
      :rules="rules"
      :errors="errors"
      :actions="false"
      label-position="top"
      @submit="save"
    >
      <div
        class="cols"
        :inert="loading || undefined"
      >
        <div>
          <h3>
            <MenuIcon
              name="globe"
              :size="16"
            />登录限制
          </h3>
          <el-form-item
            label="允许登录的 IP 段"
            prop="ips"
            class="wide"
          >
            <el-input
              v-model="form.ips"
              type="textarea"
              class="ips"
              :autosize="{ minRows: 3, maxRows: 10 }"
              aria-label="允许登录的 IP 段"
              spellcheck="false"
            />
            <p class="help">
              每行一个，留空表示不限制。范围外的终端无法登录。
            </p>
          </el-form-item>
          <el-form-item label="每个账号可同时登录（每类 1–5 台，手机包括安卓和鸿蒙）">
            <div class="three">
              <label
                v-for="d in DEVICES"
                :key="d.key"
              >
                <small>{{ d.label }}</small>
                <UnitInput
                  v-model="form[d.key]"
                  :min="1"
                  :max="5"
                  unit="台"
                  :label="`${d.label}同时登录数`"
                />
              </label>
            </div>
          </el-form-item>
          <el-form-item label="超出时">
            <el-select
              v-model="form.onExceed"
              aria-label="超出时"
            >
              <el-option
                v-for="o in EXCEED"
                :key="o.value"
                v-bind="o"
              />
            </el-select>
          </el-form-item>
        </div>
        <span class="line" />
        <div>
          <h3>
            <MenuIcon
              name="lock"
              :size="16"
            />密码策略
          </h3>
          <p class="note">
            <MenuIcon
              name="info"
              :size="14"
            />对所有账号生效；其他内网系统通过统一认证登录时也按这套规则。改规则后，已有的密码不用改，下次设置密码时检查。
          </p>
          <div class="two">
            <el-form-item label="最短长度（8–32）">
              <UnitInput
                v-model="form.minLength"
                :min="8"
                :max="32"
                unit="位"
                label="最短长度"
              />
            </el-form-item>
            <el-form-item label="至少包含字符类型">
              <el-select
                v-model="form.classes"
                aria-label="至少包含字符类型"
              >
                <el-option
                  v-for="o in CLASSES"
                  :key="o.value"
                  v-bind="o"
                />
              </el-select>
            </el-form-item>
            <el-form-item label="连续输错（3–10）">
              <UnitInput
                v-model="form.threshold"
                :min="3"
                :max="10"
                unit="次后锁定"
                label="连续输错次数"
              />
            </el-form-item>
            <el-form-item label="锁定时长（5–1440）">
              <UnitInput
                v-model="minutes"
                :min="5"
                :max="1440"
                unit="分钟"
                label="锁定时长"
              />
            </el-form-item>
          </div>
          <div class="checks">
            <el-checkbox v-model="form.upperLower">
              必须同时有大写和小写字母
            </el-checkbox>
            <el-checkbox v-model="form.digit">
              必须有数字
            </el-checkbox>
            <el-checkbox v-model="form.notUsername">
              不能和工号相同
            </el-checkbox>
            <el-checkbox v-model="form.forceChange">
              新建账号、管理员重置密码后，用户首次登录须修改
            </el-checkbox>
          </div>
        </div>
      </div>
    </AdminForm>
    <template
      v-if="form"
      #foot
    >
      <span class="tip"><MenuIcon
        name="info"
        :size="14"
      />保存后新的登录按新规则校验，已登录的终端不受影响。</span>
      <span class="btns">
        <el-button
          :disabled="loading"
          @click="restore"
        >
          恢复默认
        </el-button>
        <el-button
          type="primary"
          :loading="loading"
          :disabled="!dirty"
          @click="editor?.submit()"
        >
          保存设置
        </el-button>
      </span>
    </template>
  </AdminCard>
</template>

<style scoped>
.empty { min-height: 160px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; color: var(--ink3); }
.cols { display: grid; grid-template-columns: minmax(0, 1fr) 1px minmax(0, 1fr); gap: 0 32px; padding: 24px 20px 28px; }
.line { background: var(--hl); }
h3 { margin: 0 0 20px; display: flex; align-items: center; gap: 8px; font-size: 15px; line-height: 22px; font-weight: 500; color: var(--ink); }
h3 svg { color: var(--ink3); }
.ips :deep(.el-textarea__inner) { font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 13px; line-height: 20px; }
.cols .wide { margin-bottom: 28px; }
.help { margin: 4px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
.three { width: 100%; display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); align-items: end; gap: 12px; }
.three small { display: block; margin-bottom: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 16px; }
.note { margin: 0 0 20px; display: flex; align-items: flex-start; gap: 8px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.note svg { flex: none; margin-top: 3px; color: var(--ink3); }
.checks { display: flex; flex-direction: column; align-items: flex-start; }
.checks .el-checkbox { height: 32px; margin: 0; }
.cols :deep(.el-form-item:last-child) { margin-bottom: 0; }
.tip { flex: 1; min-width: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.btns { flex: none; display: flex; gap: 8px; }
</style>
