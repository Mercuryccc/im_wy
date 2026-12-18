<script setup lang="ts">
// 空白主界面骨架（前端工程骨架交付项）：三栏结构占位 + 基础组件与主题切换演示。
// 会话列表、聊天区、通讯录等真实界面由 acct-core-login、im-web-main 实现。
import { computed } from 'vue'
import {
  ImAlert,
  ImAvatar,
  ImEmpty,
  ImLoading,
  ImMessageBubble,
  initTheme,
  setThemeMode,
  themeMode,
  type ThemeMode,
} from '@im/ui'

const MODES: Array<{ value: ThemeMode; label: string }> = [
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
  { value: 'system', label: '跟随系统' },
]

const current = computed(() => themeMode.mode)

function pick(mode: ThemeMode) {
  setThemeMode(mode)
}

initTheme()
</script>

<template>
  <div class="shell">
    <header class="titlebar">
      <span class="titlebar-name">局域网聊天工作台</span>
      <span class="titlebar-note">骨架 · 主界面由 im-web-main 实现</span>
      <div
        class="mode-switch"
        role="radiogroup"
        aria-label="主题"
      >
        <button
          v-for="m in MODES"
          :key="m.value"
          type="button"
          class="mode-btn"
          :class="{ 'is-active': current === m.value }"
          role="radio"
          :aria-checked="current === m.value"
          @click="pick(m.value)"
        >
          {{ m.label }}
        </button>
      </div>
    </header>

    <div class="columns">
      <aside class="col-nav">
        <div class="nav-item is-active">
          会话
        </div>
        <div class="nav-item">
          通讯录
        </div>
      </aside>
      <section class="col-list">
        <ImEmpty text="会话列表（im-web-main）" />
      </section>
      <main class="col-chat">
        <div class="chat-demo">
          <div class="chat-row">
            <ImAvatar
              name="李娜"
              :size="32"
            />
            <ImMessageBubble>这是对方的消息（基础组件演示）</ImMessageBubble>
          </div>
          <div class="chat-row">
            <ImMessageBubble
              own
              time="10:42"
            >
              这是我的消息
            </ImMessageBubble>
          </div>
          <ImAlert
            kind="info"
            text="骨架页仅演示令牌与基础组件；深色切换后颜色全部来自变量。"
          />
          <ImLoading text="连接层由 acct-core-login 实现" />
        </div>
      </main>
    </div>
  </div>
</template>

<style scoped>
.shell {
  display: flex;
  flex-direction: column;
  height: 100vh;
  background: var(--frame);
}

.titlebar {
  display: flex;
  align-items: center;
  gap: var(--s3);
  padding: var(--s2) var(--s4);
  border-bottom: 1px solid var(--sheet-ln);
}

.titlebar-name {
  font-size: 16px;
  font-weight: 600;
}

.titlebar-note {
  color: var(--ink3);
  font-size: 12px;
}

.mode-switch {
  margin-left: auto;
  display: flex;
  gap: var(--s1);
}

.mode-btn {
  border: 1px solid var(--sheet-ln);
  background: var(--btn);
  color: var(--ink2);
  border-radius: var(--r-pill);
  padding: 4px var(--s3);
  font-size: 12px;
  cursor: pointer;
}

.mode-btn:hover {
  background: var(--btn-hv);
}

.mode-btn.is-active {
  background: var(--bl);
  border-color: var(--bl);
  color: var(--on-bl);
}

.columns {
  flex: 1;
  display: grid;
  grid-template-columns: 200px 320px 1fr;
  min-height: 0;
}

.col-nav,
.col-list,
.col-chat {
  min-height: 0;
}

.col-nav {
  background: var(--side);
  border-right: 1px solid var(--hl);
  padding: var(--s3) var(--s2);
}

.nav-item {
  padding: var(--s2) var(--s3);
  border-radius: var(--r-ctl);
  color: var(--ink2);
  font-size: 13px;
}

.nav-item.is-active {
  background: var(--gs);
  color: var(--ink);
}

.col-list {
  background: var(--sheet);
  border-right: 1px solid var(--sheet-ln);
  display: flex;
  flex-direction: column;
  justify-content: center;
}

.col-chat {
  background: var(--sheet);
}

.chat-demo {
  max-width: 640px;
  margin: 0 auto;
  padding: var(--s6) var(--s4);
  display: flex;
  flex-direction: column;
  gap: var(--s4);
}

.chat-row {
  display: flex;
  align-items: flex-end;
  gap: var(--s2);
}
</style>
