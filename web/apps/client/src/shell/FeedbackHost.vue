<script setup lang="ts">
/**
 * 页面内的反馈：顶部居中的轻提示（原型 .tst）和右下角的新消息提醒卡片。
 * 提醒卡片点开跳到那条消息；系统级的弹窗、响铃、任务栏闪烁由「后台常驻与通知」在桌面端做。
 */
import ImIcon from '../components/ImIcon.vue'
import { dismissNotice, dismissToast, notices, toasts, type MessageNotice } from '../im/notify'
import { locateMessage } from '../im/session'

function openNotice(n: MessageNotice): void {
  dismissNotice(n.id)
  void locateMessage(n.convId, n.seq, n.msgId)
}
</script>

<template>
  <Teleport to="body">
    <div
      class="fh-toasts"
      aria-live="polite"
    >
      <div
        v-for="t in toasts"
        :key="t.id"
        class="tst"
        :class="`fh-${t.kind}`"
        role="status"
        @click="dismissToast(t.id)"
      >
        <ImIcon
          :name="t.kind === 'ok' ? 'check-circle' : 'info'"
          :size="16"
        />
        {{ t.text }}
      </div>
    </div>
    <div
      class="fh-notices"
      aria-live="assertive"
    >
      <button
        v-for="n in notices"
        :key="n.id"
        type="button"
        class="fh-notice"
        :class="{ strong: n.strong }"
        @click="openNotice(n)"
      >
        <span
          class="ib sm fh-close"
          aria-label="关闭"
          @click.stop="dismissNotice(n.id)"
        >
          <ImIcon
            name="close"
            :size="14"
          />
        </span>
        <b class="ell">{{ n.title }}</b>
        <span class="fh-body">{{ n.body }}</span>
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.fh-toasts {
  position: fixed;
  top: 52px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 200;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  pointer-events: none;
}
.fh-toasts .tst {
  pointer-events: auto;
  cursor: pointer;
  max-width: min(560px, calc(100vw - 32px));
  white-space: normal;
}
.fh-ok > :first-child {
  color: var(--ok-tx);
}
.fh-bad > :first-child {
  color: var(--bad-tx);
}
.fh-warn > :first-child {
  color: var(--warn-tx);
}
.fh-notices {
  position: fixed;
  right: 16px;
  bottom: 16px;
  z-index: 200;
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 340px;
  max-width: calc(100vw - 32px);
}
.fh-notice {
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: start;
  column-gap: 8px;
  padding: 12px 8px 12px 16px;
  border: 0;
  border-radius: var(--r-card);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--ovl-sh);
  color: var(--ink);
  text-align: left;
  overflow: hidden;
}
.fh-notice::before {
  content: "";
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  width: 3px;
  background: var(--bl);
}
.fh-notice.strong::before {
  background: var(--alert);
}
.fh-notice b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.fh-close {
  justify-self: end;
}
.fh-body {
  grid-column: 1 / -1;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
</style>
