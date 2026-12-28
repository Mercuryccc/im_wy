<script setup lang="ts">
/**
 * 导航栏（原型 72 宽）：消息、通讯录、工作台、文件库、AI 助手；
 * 管理后台只对有后台角色的人显示，打开的是独立的后台应用（apps/admin）。
 * 底部：连接状态 + 本人头像（点开是个人设置）。
 */
import { computed } from 'vue'
import type { IconName } from '../components/icons'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { onExternalClick } from '../desktop/external'
import { directOn, needsServer, serverDown } from '../im/direct'
import { toast } from '../im/notify'
import { presenceOf, usePresence } from '../im/presence'
import { unreadCount } from '../notices/state'
import { avatarOf, canOpenAdmin, connection, connectionLabel, me, openAiEntry, totalUnread, view } from '../im/session'

/** 管理后台应用的地址：开发时是另一个端口（5174），部署后由运维指到后台的路径。 */
const ADMIN_URL = import.meta.env.VITE_ADMIN_URL ?? '/admin/'

interface RailItem {
  key: 'messages' | 'contacts' | 'workbench' | 'files' | 'ai'
  label: string
  icon: IconName
  badge?: number
  pending?: string
}

const items = computed<RailItem[]>(() => [
  { key: 'messages', label: '消息', icon: 'chat', badge: totalUnread.value },
  { key: 'contacts', label: '通讯录', icon: 'contacts' },
  { key: 'workbench', label: '工作台', icon: 'workbench', badge: serverDown.value ? 0 : unreadCount.value },
  { key: 'files', label: '文件库', icon: 'files' },
  { key: 'ai', label: 'AI 助手', icon: 'spark' },
])

const connTone = computed(() => {
  switch (connection.value) {
    case 'online':
      return 'is-online'
    case 'resyncing':
      return 'is-online'
    case 'degraded':
      return directOn.value ? 'is-direct' : 'is-bad'
    case 'upgrade-required':
      return 'is-bad'
    case 'connecting':
    case 'reconnecting':
    case 'replaced':
      return 'is-warn'
    default:
      return 'is-off'
  }
})

usePresence(() => (me.value ? [me.value.id] : []))
/** 头像上的状态点：连着时是本人自己设的状态（自动判断的离开、没查到都算在线，和个人设置一致），直连时照常是绿的，其余是灰的。 */
const dotTone = computed(() => {
  if (connTone.value === 'is-direct') return ''
  if (connTone.value !== 'is-online') return 'dot-neu'
  const mine = me.value && presenceOf(me.value.id)
  const status = mine?.manual && mine.status
  return status === 'busy' ? 'dot-bad' : status === 'away' ? 'dot-warn' : ''
})

function badgeText(n: number): string {
  return n > 99 ? '99+' : String(n)
}

/** 当前页对应的导航项（公告算在工作台里；搜索页的左栏仍是会话列表，算在消息页里）。 */
const currentKey = computed(() =>
  view.value === 'search' ? 'messages' : view.value === 'notices' ? 'workbench' : view.value === 'settings' ? undefined : view.value,
)

function badgeClass(n?: number): string {
  return n !== undefined && n > 99 ? 'wide' : ''
}

/** 服务器不可达时用不了的入口：说明原因。 */
function offText(item: RailItem): string {
  return serverDown.value && item.key !== 'messages' && item.key !== 'contacts' ? needsServer(item.label) : ''
}

function onItem(item: RailItem): void {
  if (offText(item)) {
    toast(offText(item), 'warn')
    return
  }
  if (item.pending) {
    toast(`「${item.label}」还没有开放`)
    return
  }
  if (item.key === 'ai') {
    openAiEntry()
    return
  }
  // 搜索页里点“消息”回到消息页
  if (view.value === 'search' && item.key === 'messages') {
    view.value = 'messages'
    return
  }
  view.value = item.key
}
</script>

<template>
  <nav
    class="rail"
    aria-label="主导航"
  >
    <button
      v-for="item in items"
      :key="item.key"
      type="button"
      class="ri"
      :aria-current="currentKey === item.key ? 'page' : undefined"
      :aria-disabled="item.pending || offText(item) ? 'true' : undefined"
      :title="offText(item) ? offText(item) : item.pending ? `${item.label}（由「${item.pending}」交付后接入）` : item.label"
      @click="onItem(item)"
    >
      <ImIcon
        :name="item.icon"
        :size="22"
      />
      {{ item.label }}
      <span
        v-if="item.badge"
        class="bdg num"
        :class="badgeClass(item.badge)"
      >{{ badgeText(item.badge) }}</span>
    </button>
    <span class="fill" />
    <span
      v-if="canOpenAdmin && serverDown"
      class="ri"
      aria-disabled="true"
      :title="needsServer('管理后台')"
    >
      <ImIcon
        name="sliders"
        :size="22"
      />
      管理后台
    </span>
    <a
      v-else-if="canOpenAdmin"
      class="ri"
      :href="ADMIN_URL"
      target="_blank"
      rel="noopener"
      title="在新窗口打开管理后台"
      @click="onExternalClick($event, ADMIN_URL)"
      @auxclick="onExternalClick($event, ADMIN_URL)"
    >
      <ImIcon
        name="sliders"
        :size="22"
      />
      管理后台
    </a>
    <span
      class="conn"
      :class="connTone"
      role="status"
    >
      <i />{{ connectionLabel }}
    </span>
    <button
      type="button"
      class="ri me"
      :class="dotTone"
      :aria-current="view === 'settings' ? 'page' : undefined"
      aria-label="个人设置"
      title="个人设置"
      @click="view = 'settings'"
    >
      <ImFace
        :name="me?.display_name ?? '我'"
        :size="36"
        :user="me ? { id: me.id, avatar_ver: avatarOf(me.id) } : undefined"
      />
    </button>
  </nav>
</template>

<style scoped>
.ri {
  border: 0;
  cursor: pointer;
}
.ri[aria-disabled='true'] {
  opacity: 0.45;
  cursor: not-allowed;
}
.ri .bdg.wide {
  padding: 0 4px;
}
/* 本人头像的入口：胶囊里放头像 */
.ri.me {
  width: 56px;
  height: 56px;
}
.ri.me .im-face {
  box-shadow: none;
}
.ri.me[aria-current='page'] .im-face {
  box-shadow: 0 0 0 2px var(--pill);
}
/* 连接状态点：在线 ok、连接中 warn、断开 bad、未登录 neu */
.conn i {
  background: var(--neu);
  box-shadow: none;
}
.conn.is-online i {
  background: var(--ok);
  box-shadow: 0 0 0 3px var(--ok-ring);
}
.conn.is-warn i {
  background: var(--warn);
}
.conn.is-direct {
  color: var(--warn-tx);
}
.conn.is-direct i {
  background: var(--warn);
  box-shadow: 0 0 0 3px var(--warn-bg);
}
.conn.is-bad i {
  background: var(--bad);
}
</style>
