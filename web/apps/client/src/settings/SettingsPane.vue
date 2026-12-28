<script setup lang="ts">
/**
 * 个人设置的内容区（原型 Settings 的 .pane）：按分类显示。
 * 这个交付项里有的：个人资料（签名、分机）、修改密码、外观、消息通知、发送方式、关于、退出登录；
 * 更换头像：选一张图片，居中裁成正方形、缩成 256 × 256，确认后上传（org.md）。
 * 桌面端的通用设置：文件默认保存位置（下载时“另存为”的起始文件夹）；全局快捷键（截图、显示或隐藏主窗口，
 * 点按钮后按下新的组合键）。这两项属于「截图、标注与桌面端文件集成」。
 * 登录设备在 DeviceList.vue，本地数据在 LocalData.vue。
 * 外观、通知、发送方式只影响本机的个人设置（org.md），不跨终端同步。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { setThemeMode, themeMode, type ThemeMode } from '@im/ui'
import { primaryMembership } from '@im/core'
import { im, APP_VERSION } from '../client'
import AppLogo from '../components/AppLogo.vue'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'
import { invoke, isDesktop } from '../desktop/bridge'
import {
  changeHotkey,
  formatHotkey,
  HOTKEY_LABELS,
  hotkeyFromKey,
  resumeHotkeys,
  suspendHotkeys,
  type HotkeyAction,
} from '../desktop/capture'
import { pickSaveDir, saveDir } from '../desktop/download'
import { previewNotify } from '../desktop/notify'
import { AvatarImageError, cropAvatar } from '../im/avatar'
import { policyText } from '../im/password-policy'
import { inDndNow, prefs, savePrefs } from '../im/prefs'
import { browserNotifyPermission, requestBrowserNotify } from '../im/system-notify'
import { toast } from '../im/notify'
import { serverHost } from '../pages/server'
import { avatarOf, book, bookTick, changePassword, connection, connectionLabel, meProfile, saveProfile, settingsSection, uploadMyAvatar } from '../im/session'
import DeviceList from './DeviceList.vue'
import LocalData from './LocalData.vue'
import MyPresence from './MyPresence.vue'
import type { SettingsSection } from './SettingsNav.vue'
import ThemeMini from './ThemeMini.vue'

const section = computed({
  get: () => settingsSection.value as SettingsSection,
  set: (value: SettingsSection) => (settingsSection.value = value),
})

const META: Record<SettingsSection, { title: string; desc: string }> = {
  profile: { title: '个人资料', desc: '头像、在线状态、签名和分机；姓名、部门与职务由管理员维护' },
  password: { title: '修改密码', desc: '用于登录本系统的密码' },
  devices: { title: '登录设备', desc: '本机、浏览器和其他终端的登录情况' },
  appear: { title: '外观', desc: '跟随系统、浅色、深色' },
  notify: { title: '消息通知', desc: '新消息怎么提醒你' },
  keys: { title: '快捷键', desc: '截图、显示主窗口、发送消息' },
  general: { title: '通用', desc: '开机启动、托盘、保存位置' },
  local: { title: '本地数据', desc: '缓存和待补传' },
  about: { title: '关于', desc: '版本和更新' },
}
const meta = computed(() => META[section.value])

function pending(label: string): void {
  toast(`「${label}」还没有开放`)
}

// ---- 通用（桌面端） ----

const desktop = isDesktop()
/** 文件默认保存位置：设置里改过的，或系统“下载”文件夹下的 IM 文件。 */
const saveDirText = ref('')

async function refreshSaveDir(): Promise<void> {
  saveDirText.value = await saveDir()
}

/** 开机自动启动：读当前用户的启动项（只有指向本程序才算开着）。 */
const autostart = ref(false)
const autostartBusy = ref(false)

async function refreshAutostart(): Promise<void> {
  autostart.value = await invoke<boolean>('autostart_get').catch(() => false)
}

async function setAutostart(on: boolean): Promise<void> {
  autostartBusy.value = true
  try {
    await invoke('autostart_set', { on })
    autostart.value = on
  } catch {
    toast('没能修改开机自动启动，请重试', 'warn')
  } finally {
    autostartBusy.value = false
  }
}

function setCloseToTray(on: boolean): void {
  prefs.closeToTray = on
  savePrefs()
}

async function changeSaveDir(): Promise<void> {
  try {
    const dir = await pickSaveDir()
    if (!dir) return
    prefs.saveDir = dir
    savePrefs()
    saveDirText.value = dir
  } catch {
    toast('打不开选择文件夹的对话框，请重试', 'warn')
  }
}

watch(
  section,
  (s) => {
    if (desktop && s === 'general') {
      void refreshSaveDir()
      void refreshAutostart()
    }
  },
  { immediate: true },
)

// ---- 个人资料 ----

const me = meProfile

/** 更换头像：选好图片后先裁好给本人看一眼，确认再上传。 */
const avatarInput = ref<HTMLInputElement>()
const avatarDraft = ref<{ blob: Blob; url: string } | null>(null)
const avatarBusy = ref(false)

async function onAvatarPicked(e: Event): Promise<void> {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    const blob = await cropAvatar(file)
    closeAvatarDraft()
    avatarDraft.value = { blob, url: URL.createObjectURL(blob) }
  } catch (err) {
    toast(err instanceof AvatarImageError ? err.message : '读不出这张图片，换一张试试', 'bad', 4000)
  }
}

function closeAvatarDraft(): void {
  if (avatarDraft.value) URL.revokeObjectURL(avatarDraft.value.url)
  avatarDraft.value = null
}

async function confirmAvatar(): Promise<void> {
  const draft = avatarDraft.value
  if (!draft || avatarBusy.value) return
  avatarBusy.value = true
  const ok = await uploadMyAvatar(draft.blob)
  avatarBusy.value = false
  if (ok) closeAvatarDraft()
}
const signature = ref('')
const extension = ref('')

watch(
  me,
  (m, was) => {
    // 别人的资料变了、自己换了头像也会换新对象：改了还没保存的不动
    if (signature.value === (was?.signature ?? '')) signature.value = m?.signature ?? ''
    if (extension.value === (was?.extension ?? '')) extension.value = m?.extension ?? ''
  },
  { immediate: true },
)

const profileDirty = computed(() => signature.value !== (me.value?.signature ?? '') || extension.value !== (me.value?.extension ?? ''))

const deptLine = computed(() => {
  void bookTick.value
  return (me.value?.depts ?? [])
    .map((d) => book.dept(d.dept_id)?.name)
    .filter((n): n is string => !!n)
    .join(' / ')
})
const titleText = computed(() => {
  const m = me.value
  return (m && primaryMembership(m)?.title) || ''
})

async function save(): Promise<void> {
  const ext = extension.value.trim()
  if (ext && !/^[\d-]{1,16}$/.test(ext)) {
    toast('分机只能是数字和连字符，最多 16 个字符', 'bad')
    return
  }
  if (await saveProfile({ signature: signature.value.trim(), extension: ext })) resetProfile() // 首尾空格没有存，框里也去掉
}

function resetProfile(): void {
  signature.value = me.value?.signature ?? ''
  extension.value = me.value?.extension ?? ''
}

// ---- 修改密码 ----

const oldPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const policy = ref('')
const passwordBusy = ref(false)

onMounted(() => {
  void im.api
    .passwordPolicy()
    .then((p) => (policy.value = policyText(p)))
    .catch(() => {})
})

const passwordReady = computed(() => !!oldPassword.value && !!newPassword.value && newPassword.value === confirmPassword.value)

async function submitPassword(): Promise<void> {
  if (passwordBusy.value) return
  if (newPassword.value !== confirmPassword.value) {
    toast('两次输入的新密码不一样', 'bad')
    return
  }
  passwordBusy.value = true
  const ok = await changePassword(oldPassword.value, newPassword.value)
  passwordBusy.value = false
  if (ok) {
    oldPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
  }
}

// ---- 外观 ----

const themeOptions = computed(() => [
  { value: 'system' as ThemeMode, label: '跟随系统', note: '跟随系统的设置自动切换', default: true },
  { value: 'light' as ThemeMode, label: '浅色', note: '暖白纸色，适合白天和明亮的办公室', default: false },
  { value: 'dark' as ThemeMode, label: '深色', note: '纯黑工作区，适合夜间和光线暗的机房', default: false },
])
const themeNote = computed(() => themeOptions.value.find((o) => o.value === themeMode.mode)?.note ?? '')

function chooseTheme(mode: ThemeMode): void {
  setThemeMode(mode)
}

// ---- 消息通知 ----

function setNotify<K extends keyof typeof prefs.notify>(key: K, value: boolean): void {
  prefs.notify[key] = value
  savePrefs()
}

/** 浏览器通知（浏览器端）：窗口在后台时用浏览器通知提醒；只在点「允许」后才让浏览器弹授权框。 */
const browserPerm = ref(browserNotifyPermission())
const browserNotify = computed(() => {
  switch (browserPerm.value) {
    case 'granted':
      return { note: '窗口在后台时用浏览器通知提醒，点通知跳到那条消息', label: '已允许', tone: 's-ok' }
    case 'denied':
      return { note: '浏览器已阻止本站的通知，可以在浏览器的网站设置里重新允许', label: '已阻止', tone: 's-warn' }
    case 'unsupported':
      return { note: '当前浏览器不支持通知，窗口在后台时只在页面里提醒', label: '不支持', tone: 's-neu' }
    default:
      return { note: '窗口在后台时用浏览器通知提醒；点「允许」后浏览器会询问一次', label: '', tone: '' }
  }
})

async function allowBrowserNotify(): Promise<void> {
  browserPerm.value = await requestBrowserNotify()
}

function setDnd<K extends 'start' | 'end'>(key: K, value: string): void {
  if (!/^\d{2}:\d{2}$/.test(value)) return
  prefs.dnd[key] = value
  savePrefs()
}

// ---- 快捷键 ----

const HOTKEY_ACTIONS: Array<{ action: HotkeyAction; hint?: string }> = [
  { action: 'capture', hint: '框选后可标注，直接发到当前会话' },
  { action: 'toggle' },
]
/** 正在录入哪个全局快捷键（原型 Settings：按钮变成“请按下新的组合键…”，旁边“Esc 取消”）。 */
const recording = ref<HotkeyAction | ''>('')

function startRecord(action: HotkeyAction): void {
  if (!desktop) {
    toast('全局快捷键只在桌面端提供')
    return
  }
  if (recording.value) return
  recording.value = action
  window.addEventListener('keydown', onRecordKey, true)
  window.addEventListener('blur', stopRecord)
  void suspendHotkeys()
}

function endRecord(): void {
  recording.value = ''
  window.removeEventListener('keydown', onRecordKey, true)
  window.removeEventListener('blur', stopRecord)
}

/** 取消录入（Esc、切走、窗口失去焦点）：原来的组合键重新生效。 */
function stopRecord(): void {
  if (!recording.value) return
  endRecord()
  void resumeHotkeys()
}

async function onRecordKey(e: KeyboardEvent): Promise<void> {
  const action = recording.value
  if (!action) return
  e.preventDefault()
  e.stopPropagation()
  if (e.repeat) return
  if (e.key === 'Escape' && !e.ctrlKey && !e.altKey && !e.shiftKey) {
    stopRecord()
    return
  }
  const got = hotkeyFromKey(e)
  if (!got) return
  if ('error' in got) {
    toast(got.error, 'warn')
    return
  }
  endRecord()
  const error = await changeHotkey(action, got.combo)
  if (error) toast(error, 'warn')
}

watch(section, stopRecord)
onBeforeUnmount(stopRecord)

function setSendKey(value: 'enter' | 'ctrl-enter'): void {
  prefs.sendKey = value
  savePrefs()
}

// ---- 关于 ----

const serverLine = computed(() => `${serverHost(im) || '本机'} · ${connectionLabel.value}`)
const serverTone = computed(() => (connection.value === 'online' || connection.value === 'resyncing' ? 's-ok' : connection.value === 'degraded' || connection.value === 'upgrade-required' ? 's-bad' : 's-warn'))

</script>

<template>
  <main class="pane settings-pane">
    <header class="pnh">
      <div class="tt">
        <h2>{{ meta.title }}</h2>
        <p>{{ meta.desc }}</p>
      </div>
    </header>

    <div class="pnb">
      <div class="sw">
        <template v-if="section === 'profile'">
          <section
            v-if="me"
            class="card pf"
          >
            <ImFace
              :name="me.display_name"
              :size="64"
              :user="{ id: me.id, avatar_ver: avatarOf(me.id) }"
            />
            <span class="pfn">
              <b>{{ me.display_name }}</b>
              <span class="num">{{ [deptLine, titleText, me.username].filter(Boolean).join(' · ') }}</span>
            </span>
            <button
              type="button"
              class="btn"
              @click="avatarInput?.click()"
            >
              <ImIcon
                name="camera"
                :size="16"
              />
              更换头像
            </button>
            <input
              ref="avatarInput"
              type="file"
              accept="image/png,image/jpeg,image/gif,image/webp,image/bmp"
              hidden
              @change="onAvatarPicked"
            >
          </section>
          <MyPresence v-if="me" />
          <h3 class="lb sgl">
            基本信息
          </h3>
          <section
            v-if="me"
            class="card sl"
          >
            <div class="prow">
              <span class="pl">
                <b>姓名</b>
                <small>由管理员维护</small>
              </span>
              <span class="pv">
                {{ me.display_name }}
                <span
                  class="lk2"
                  title="由管理员维护"
                ><ImIcon
                  name="lock"
                  :size="14"
                /></span>
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>部门与职务</b>
                <small>由管理员维护</small>
              </span>
              <span class="pv">
                {{ [deptLine, titleText].filter(Boolean).join(' · ') || '—' }}
                <span
                  class="lk2"
                  title="由管理员维护"
                ><ImIcon
                  name="lock"
                  :size="14"
                /></span>
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>分机</b>
                <small>数字和连字符，最多 16 个字符</small>
              </span>
              <span class="pv">
                <input
                  v-model="extension"
                  class="ipt ipt-sm sig"
                  type="text"
                  maxlength="16"
                  aria-label="分机"
                >
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>个性签名</b>
                <small>显示在名片和通讯录里</small>
              </span>
              <span class="pv">
                <input
                  v-model="signature"
                  class="ipt ipt-sm sig"
                  type="text"
                  maxlength="30"
                  aria-label="个性签名"
                >
              </span>
            </div>
          </section>
          <div
            v-if="profileDirty"
            class="bar"
          >
            <button
              type="button"
              class="btn btn-p"
              @click="save"
            >
              保存
            </button>
            <button
              type="button"
              class="btn"
              @click="resetProfile"
            >
              撤销
            </button>
          </div>
        </template>

        <template v-else-if="section === 'password'">
          <section class="card sl">
            <div class="prow">
              <span class="pl">
                <b>当前密码</b>
              </span>
              <span class="pv">
                <input
                  v-model="oldPassword"
                  class="ipt ipt-sm sig"
                  type="password"
                  autocomplete="current-password"
                  aria-label="当前密码"
                >
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>新密码</b>
                <small>密码要求：{{ policy || '8 位以上，含大小写字母和数字' }}</small>
              </span>
              <span class="pv">
                <input
                  v-model="newPassword"
                  class="ipt ipt-sm sig"
                  type="password"
                  autocomplete="new-password"
                  aria-label="新密码"
                >
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>确认新密码</b>
              </span>
              <span class="pv">
                <input
                  v-model="confirmPassword"
                  class="ipt ipt-sm sig"
                  type="password"
                  autocomplete="new-password"
                  aria-label="确认新密码"
                  @keydown.enter="!$event.repeat && passwordReady && submitPassword()"
                >
              </span>
            </div>
          </section>
          <div class="bar">
            <button
              type="button"
              class="btn btn-p"
              :disabled="!passwordReady || passwordBusy"
              @click="submitPassword"
            >
              修改密码
            </button>
          </div>
        </template>

        <template v-else-if="section === 'appear'">
          <section class="card apw">
            <div
              class="apg"
              role="radiogroup"
              aria-label="外观"
            >
              <button
                v-for="opt in themeOptions"
                :key="opt.value"
                type="button"
                class="apc"
                role="radio"
                :aria-checked="themeMode.mode === opt.value"
                @click="chooseTheme(opt.value)"
              >
                <span
                  v-if="opt.value === 'system'"
                  class="minis"
                >
                  <ThemeMini theme="light" />
                  <ThemeMini
                    theme="dark"
                    class="mini-right"
                  />
                </span>
                <ThemeMini
                  v-else
                  :theme="opt.value"
                />
                <span class="apl">
                  <span
                    class="rdo"
                    aria-hidden="true"
                  />
                  <span class="apt">
                    <b>{{ opt.label }}<span
                      v-if="opt.default"
                      class="tg"
                    >默认</span></b>
                    <small>{{ opt.note }}</small>
                  </span>
                </span>
              </button>
            </div>
            <p class="apn">
              <ImIcon
                name="info"
                :size="14"
              />
              <span>{{ themeNote }}</span>
            </p>
          </section>
          <div class="note">
            <ImIcon
              name="info"
              :size="16"
            />
            <span>标题栏右上角的月亮 / 太阳按钮也能随时切换；点过之后就不再跟随系统，想恢复可以在这里重新选「跟随系统」。只影响本台电脑。</span>
          </div>
        </template>

        <template v-else-if="section === 'notify'">
          <h3 class="lb sgl">
            提醒方式
          </h3>
          <section class="card sl">
            <div class="prow">
              <span class="pl">
                <b>新消息弹窗</b>
                <small v-if="desktop">在屏幕右下角显示，可直接回复 · <button
                  type="button"
                  class="lk"
                  @click="previewNotify"
                >看看效果</button></small>
                <small v-else>在页面右下角显示，点开跳到那条消息</small>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="prefs.notify.popup"
                  aria-label="新消息弹窗"
                  @update:model-value="setNotify('popup', $event)"
                />
              </span>
            </div>
            <div
              v-if="!desktop"
              class="prow"
            >
              <span class="pl">
                <b>浏览器通知</b>
                <small>{{ browserNotify.note }}</small>
              </span>
              <span class="pv">
                <button
                  v-if="browserPerm === 'default'"
                  type="button"
                  class="btn btn-sm"
                  @click="allowBrowserNotify"
                >
                  允许
                </button>
                <span
                  v-else
                  class="stx"
                  :class="browserNotify.tone"
                ><i />{{ browserNotify.label }}</span>
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>提示音</b>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="prefs.notify.sound"
                  aria-label="提示音"
                  @update:model-value="setNotify('sound', $event)"
                />
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>任务栏图标闪烁</b>
                <small v-if="!desktop">桌面端生效</small>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="prefs.notify.flash"
                  aria-label="任务栏图标闪烁"
                  @update:model-value="setNotify('flash', $event)"
                />
              </span>
            </div>
          </section>
          <h3 class="lb sgl">
            免打扰
          </h3>
          <section class="card sl">
            <div class="prow">
              <span class="pl">
                <b>@我和重要公告始终提醒</b>
                <small>即使会话设了免打扰</small>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="prefs.notify.mentionAlways"
                  aria-label="@我和重要公告始终提醒"
                  @update:model-value="setNotify('mentionAlways', $event)"
                />
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>免打扰时段</b>
                <small>这段时间内不弹窗、不响铃，消息照常接收{{ inDndNow() && prefs.dnd.enabled ? ' · 现在就在时段内' : '' }}</small>
              </span>
              <span class="pv dnd">
                <ImSwitch
                  :model-value="prefs.dnd.enabled"
                  aria-label="启用免打扰时段"
                  @update:model-value="prefs.dnd.enabled = $event; savePrefs()"
                />
                <span class="sel">
                  <input
                    class="ipt ipt-sm"
                    type="time"
                    aria-label="免打扰开始时间"
                    :value="prefs.dnd.start"
                    :disabled="!prefs.dnd.enabled"
                    @change="setDnd('start', ($event.target as HTMLInputElement).value)"
                  >
                </span>
                <span class="c-ink3">至</span>
                <span class="sel">
                  <input
                    class="ipt ipt-sm"
                    type="time"
                    aria-label="免打扰结束时间"
                    :value="prefs.dnd.end"
                    :disabled="!prefs.dnd.enabled"
                    @change="setDnd('end', ($event.target as HTMLInputElement).value)"
                  >
                </span>
              </span>
            </div>
          </section>
        </template>

        <template v-else-if="section === 'keys'">
          <h3 class="lb sgl">
            全局快捷键
          </h3>
          <section class="card sl">
            <div
              v-for="{ action, hint } in HOTKEY_ACTIONS"
              :key="action"
              class="prow"
            >
              <span class="pl">
                <b>{{ HOTKEY_LABELS[action] }}</b>
                <small v-if="hint || !desktop">{{ [hint, !desktop && '桌面端提供'].filter(Boolean).join(' · ') }}</small>
              </span>
              <span class="pv">
                <button
                  v-if="recording === action"
                  type="button"
                  class="kb rec"
                  :aria-label="`正在录制${HOTKEY_LABELS[action]}快捷键`"
                  @click="stopRecord"
                >
                  请按下新的组合键…
                </button>
                <button
                  v-else
                  type="button"
                  class="kb"
                  :aria-label="`修改${HOTKEY_LABELS[action]}快捷键，当前 ${formatHotkey(prefs.hotkeys[action])}`"
                  @click="startRecord(action)"
                >
                  <template
                    v-for="(k, i) in prefs.hotkeys[action].split('+')"
                    :key="k"
                  >
                    <span
                      v-if="i"
                      class="kx"
                    >+</span><kbd>{{ k }}</kbd>
                  </template>
                </button>
                <span
                  v-if="recording === action"
                  class="cap"
                >Esc 取消</span>
              </span>
            </div>
          </section>
          <h3 class="lb sgl">
            聊天
          </h3>
          <section class="card sl">
            <div class="prow">
              <span class="pl">
                <b>发送消息</b>
              </span>
              <span class="pv">
                <span class="sel sk">
                  <select
                    class="ipt ipt-sm"
                    aria-label="发送消息"
                    :value="prefs.sendKey"
                    @change="setSendKey(($event.target as HTMLSelectElement).value as 'enter' | 'ctrl-enter')"
                  >
                    <option value="enter">
                      Enter 发送，Shift + Enter 换行
                    </option>
                    <option value="ctrl-enter">
                      Ctrl + Enter 发送，Enter 换行
                    </option>
                  </select>
                  <ImIcon
                    name="chevron-down"
                    :size="16"
                  />
                </span>
              </span>
            </div>
          </section>
        </template>

        <DeviceList v-else-if="section === 'devices'" />

        <template v-else-if="section === 'general'">
          <section
            v-if="desktop"
            class="card sl"
          >
            <div class="prow">
              <span class="pl">
                <b>开机自动启动</b>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="autostart"
                  :disabled="autostartBusy"
                  aria-label="开机自动启动"
                  @update:model-value="setAutostart"
                />
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>关闭主窗口时最小化到托盘</b>
                <small>关闭后仍能收到消息</small>
              </span>
              <span class="pv">
                <ImSwitch
                  :model-value="prefs.closeToTray"
                  aria-label="关闭主窗口时最小化到托盘"
                  @update:model-value="setCloseToTray"
                />
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>文件默认保存位置</b>
              </span>
              <span class="pv">
                <span class="path">
                  <ImIcon
                    name="folder"
                    :size="16"
                  />
                  <span class="ell">{{ saveDirText }}</span>
                </span>
                <button
                  type="button"
                  class="btn btn-sm"
                  @click="changeSaveDir"
                >
                  更改
                </button>
              </span>
            </div>
          </section>
          <div
            v-else
            class="note"
          >
            <ImIcon
              name="info"
              :size="16"
            />
            <span>开机自动启动、关闭后最小化到托盘、文件默认保存位置是桌面端的设置，在桌面端里设置。</span>
          </div>
        </template>

        <LocalData v-else-if="section === 'local' && desktop" />
        <div
          v-else-if="section === 'local'"
          class="note"
        >
          <ImIcon
            name="info"
            :size="16"
          />
          <span>浏览器端不把消息和文件存进本地存储，没有需要清理的缓存。</span>
        </div>

        <template v-else-if="section === 'about'">
          <section class="card pf ab">
            <AppLogo :size="48" />
            <span class="pfn">
              <b>局域网聊天工作台</b>
              <span class="num">{{ isDesktop() ? '桌面端' : '浏览器端' }} · 版本 {{ APP_VERSION }}</span>
            </span>
          </section>
          <section class="card sl">
            <div class="prow">
              <span class="pl">
                <b>当前版本</b>
              </span>
              <span class="pv num">{{ APP_VERSION }}</span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>服务器</b>
              </span>
              <span class="pv">
                <span
                  class="stx"
                  :class="serverTone"
                ><i />{{ serverLine }}</span>
              </span>
            </div>
            <div class="prow">
              <span class="pl">
                <b>检查更新</b>
                <small>浏览器端每次打开都是最新版本</small>
              </span>
              <span class="pv">
                <button
                  type="button"
                  class="btn btn-sm"
                  @click="pending('检查更新')"
                >
                  检查更新
                </button>
              </span>
            </div>
          </section>
        </template>
      </div>
    </div>
    <ImDialog
      v-if="avatarDraft"
      title="更换头像"
      confirm-text="使用这张"
      size="sm"
      :busy="avatarBusy"
      :disabled="avatarBusy"
      @confirm="confirmAvatar"
      @cancel="closeAvatarDraft"
    >
      <div class="avp">
        <img
          :src="avatarDraft.url"
          alt="新头像预览"
        >
        <p>图片已从中间裁成正方形，缩放到 256 × 256 像素。所有人看到的头像都会更新。</p>
      </div>
    </ImDialog>
  </main>
</template>

<style scoped>
.sw {
  width: 100%;
  max-width: 960px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sw > * {
  flex: none;
}
.sgl {
  margin: 8px 0 -8px 4px;
}
.sgl:first-child {
  margin-top: 0;
}
.sl {
  padding: 0 20px;
}
.prow {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 24px;
}
.prow + .prow {
  border-top: 1px solid var(--hl);
}
.pl {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.pl b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.pl small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.pv {
  flex: none;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink2);
}
/* 通用：文件默认保存位置（原型 Settings 的 .path） */
.path {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  max-width: 480px;
  color: var(--ink);
}
.path > :first-child {
  flex: none;
  color: var(--ink3);
}
.lk2 {
  display: inline-flex;
  margin-left: -4px;
  color: var(--ink3);
}
.sig {
  width: 400px;
  max-width: 100%;
}
.bar {
  display: flex;
  align-items: center;
  gap: 16px;
}
.bar .btn > :first-child {
  color: var(--ink2);
}
/* 头部卡片（个人资料 / 关于） */
.pf {
  padding: 20px;
  display: flex;
  align-items: center;
  gap: 20px;
}
.pfn {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.pfn b {
  font-size: 18px;
  line-height: 24px;
  font-weight: 700;
}
.pfn span {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.pf .btn > :first-child {
  color: var(--ink2);
}
.ab {
  padding: 16px 20px;
}
/* 外观 */
.apw {
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.apg {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
}
.apc {
  min-width: 0;
  padding: 8px 8px 12px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-card);
  background: var(--card);
  display: flex;
  flex-direction: column;
  gap: 12px;
  text-align: left;
  color: var(--ink);
  font: inherit;
}
.apc:hover {
  border-color: var(--fld-hv);
}
.apc[aria-checked='true'] {
  border-color: var(--link);
  box-shadow: inset 0 0 0 1px var(--link);
}
.minis {
  position: relative;
  display: block;
  height: 136px;
}
.minis > :deep(.mini) {
  position: absolute;
  inset: 0;
}
.minis > :deep(.mini-right) {
  clip-path: polygon(58% 0, 100% 0, 100% 100%, 42% 100%);
}
.apl {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 0 4px;
}
.rdo {
  flex: none;
  margin-top: 3px;
  width: 16px;
  height: 16px;
  border-radius: 50%;
  border: 1.5px solid var(--ctl-ln);
  background: var(--fld);
}
.apc[aria-checked='true'] .rdo {
  border: 5px solid var(--bl);
  background: var(--on-bl);
}
.apt {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.apt b {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.apt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.apn {
  margin: 0;
  padding: 0 4px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.apn > :first-child {
  flex: none;
  color: var(--ink3);
}
/* 免打扰时段、快捷键 */
.dnd {
  gap: 8px;
}
.dnd .sel {
  width: 112px;
}
.dnd .sel .ipt {
  padding-right: 4px;
}
.kb {
  height: 32px;
  padding: 0 8px;
  border: 1px solid var(--btn-ln);
  border-radius: var(--r-ctl);
  background: var(--btn);
  box-shadow: var(--btn-sh);
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font: inherit;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.kb:hover {
  background: var(--btn-hv);
}
.kb kbd {
  padding: 0 6px;
  font-size: 12px;
  line-height: 20px;
  color: var(--ink);
}
.kx {
  font-size: 12px;
  color: var(--ink3);
}
.kb.rec {
  padding: 0 12px;
  border-color: var(--link);
  box-shadow: var(--focus);
  color: var(--link);
}
.cap {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sk {
  width: 280px;
}
.sk .ipt {
  padding-right: 32px;
}
/* 更换头像的预览：圆形，和通讯录里的头像一样 */
.avp {
  display: flex;
  align-items: center;
  gap: 16px;
}
.avp img {
  flex: none;
  width: 96px;
  height: 96px;
  border-radius: 50%;
  object-fit: cover;
  box-shadow: 0 0 0 1px var(--hl);
}
.avp p {
  margin: 0;
}
</style>
