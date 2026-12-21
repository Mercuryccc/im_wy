<script setup lang="ts">
/**
 * 托盘菜单（原型「Windows 桌面端：托盘与消息提醒」的 .tmn）：头像、姓名、连接状态，打开主界面、免打扰 1 小时、
 * 截图、设置、退出。内容由主窗口经 Rust 交过来（desktop/tray.ts → tray_update → tray://info）。
 * 右键托盘图标时 Rust 建好或叫醒这个窗口，这里量好大小再请 Rust 摆到鼠标旁边显示；失去焦点 Rust 就收起。
 */
import { computed, nextTick, onMounted, ref } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { invoke, listen } from '../desktop/bridge'
import type { TrayMenuInfo } from './types'

/** 投影留白（popup.css 的 body padding）：窗口比菜单每边大这么多。 */
const MARGIN = 16

const info = ref<TrayMenuInfo | null>(null)
const root = ref<HTMLElement>()
const signedIn = computed(() => !!info.value?.name)

/** “Ctrl+Alt+W” → [Ctrl, Alt, W]；没设快捷键时为空。 */
function keys(hotkey: string | undefined): string[] {
  return hotkey ? hotkey.split('+').filter(Boolean) : []
}

function act(id: string): void {
  void invoke('tray_action', { id }).catch(() => undefined)
}

async function open(): Promise<void> {
  await nextTick()
  const el = root.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  await invoke('popup_show', { width: Math.ceil(rect.width) + MARGIN * 2, height: Math.ceil(rect.height) + MARGIN * 2 })
  // 焦点放在菜单上（不放在第一项上，免得鼠标打开时第一项带着焦点框）；方向键再进到菜单项
  el.focus()
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    act('close')
    return
  }
  const items = Array.from(root.value?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])
  if (!items.length) return
  const at = items.indexOf(document.activeElement as HTMLElement)
  const next: Record<string, number> = {
    ArrowDown: at < 0 ? 0 : (at + 1) % items.length,
    ArrowUp: at < 0 ? items.length - 1 : (at - 1 + items.length) % items.length,
    Home: 0,
    End: items.length - 1,
  }
  if (e.key in next) {
    e.preventDefault()
    items[next[e.key]!]?.focus()
  }
}

onMounted(async () => {
  info.value = await invoke<TrayMenuInfo | null>('tray_info').catch(() => null)
  await listen<TrayMenuInfo | null>('tray://info', (v) => (info.value = v)).catch(() => undefined)
  await listen('tray://open', () => void open().catch(() => undefined)).catch(() => undefined)
  // 窗口是右键托盘图标时才建的：建好就该显示
  await open().catch(() => undefined)
})
</script>

<template>
  <div
    ref="root"
    class="menu tmn"
    role="menu"
    aria-label="托盘菜单"
    tabindex="-1"
    @keydown="onKey"
  >
    <template v-if="signedIn && info">
      <div class="tmh">
        <span
          class="av me"
          :class="info.tone"
          :style="{ width: '36px', height: '36px', fontSize: '14px', background: info.color }"
        >{{ info.initial }}</span>
        <span>
          <b class="ell">{{ info.name }}</b>
          <span
            class="stx"
            :class="info.tone === 'offline' ? 's-neu' : 's-ok'"
          ><i /><span class="ell">{{ info.status }}</span></span>
        </span>
      </div>
      <hr>
    </template>
    <button
      type="button"
      role="menuitem"
      @click="act('open')"
    >
      <ImIcon
        name="window"
        :size="16"
      />
      <span>打开主界面</span>
      <span
        v-if="keys(info?.hotkeys.toggle).length"
        class="mk2"
      ><kbd
        v-for="k in keys(info?.hotkeys.toggle)"
        :key="k"
      >{{ k }}</kbd></span>
    </button>
    <template v-if="signedIn && info">
      <button
        v-if="!info.dndUntil"
        type="button"
        role="menuitem"
        @click="act('dnd')"
      >
        <ImIcon
          name="moon"
          :size="16"
        />
        <span>免打扰 1 小时</span>
      </button>
      <button
        v-else
        type="button"
        role="menuitem"
        @click="act('undnd')"
      >
        <ImIcon
          name="moon-off"
          :size="16"
        />
        <span>关闭免打扰</span>
        <span class="mk2 num">{{ info.dndUntil }} 自动恢复</span>
      </button>
      <button
        type="button"
        role="menuitem"
        @click="act('capture')"
      >
        <ImIcon
          name="screenshot"
          :size="16"
        />
        <span>截图</span>
        <span
          v-if="keys(info.hotkeys.capture).length"
          class="mk2"
        ><kbd
          v-for="k in keys(info.hotkeys.capture)"
          :key="k"
        >{{ k }}</kbd></span>
      </button>
    </template>
    <button
      type="button"
      role="menuitem"
      @click="act('settings')"
    >
      <ImIcon
        name="settings"
        :size="16"
      />
      <span>设置</span>
    </button>
    <hr>
    <button
      type="button"
      class="dg"
      role="menuitem"
      @click="act('quit')"
    >
      <ImIcon
        name="power"
        :size="16"
      />
      <span>退出</span>
    </button>
  </div>
</template>

<style scoped>
.tmn{width:272px;outline:none}
.tmh{padding:8px 8px 6px;display:flex;align-items:center;gap:12px}
.tmh>span:last-child{min-width:0;display:flex;flex-direction:column}
.tmh b{font-size:14px;line-height:22px;font-weight:500}
.tmh .stx{min-width:0;gap:6px;font-size:12px;line-height:18px;color:var(--ok-tx)}
.tmh .stx.s-neu{color:var(--ink3)}
.tmh .stx i{width:6px;height:6px}
.tmh .me{position:relative}
.tmh .me::after{content:"";position:absolute;right:-1px;bottom:-1px;width:10px;height:10px;border-radius:50%;background:var(--ok);box-shadow:0 0 0 2px var(--ovl)}
.tmh .me.offline::after{background:var(--neu)}
.tmn>button>span:first-of-type{flex:1}
.mk2{display:flex;gap:2px;font-size:12px;line-height:18px;color:var(--ink3)}
.tmn hr{margin:4px 8px}
</style>
