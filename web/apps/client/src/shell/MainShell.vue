<script setup lang="ts">
/**
 * 主界面外壳（原型 frames.html 的桌面窗口）：标题栏 + 导航栏 + 二级栏 + 工作区（.sheet）。
 * 这里把 session 接到各部分：会话列表 → 聊天区；通讯录；工作台；文件库；AI 助手；个人设置；搜索页（左栏仍是会话列表）。
 * 弹窗、抽屉都在工作区或窗口内部（原型：遮罩盖住工作区，不盖导航栏）。
 */
import { nextTick, onBeforeUnmount, onMounted, ref, watch, watchEffect } from 'vue'
import AiNav from '../ai/AiNav.vue'
import AiPane from '../ai/AiPane.vue'
import { askable, askOpen } from '../ai/file-ask'
import FileAsk from '../ai/FileAsk.vue'
import { summarize } from '../ai/summary'
import ChatPane from '../chat/ChatPane.vue'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import ContactsPane from '../contacts/ContactsPane.vue'
import ContactsTree from '../contacts/ContactsTree.vue'
import PersonCard from '../contacts/PersonCard.vue'
import ConversationList from '../conversations/ConversationList.vue'
import FilesNav from '../files/FilesNav.vue'
import FilesView from '../files/FilesView.vue'
import GroupCreateDialog from '../groups/GroupCreateDialog.vue'
import GroupSettingsDrawer from '../groups/GroupSettingsDrawer.vue'
import { APP_VERSION, im } from '../client'
import { aiProblem, aiStatus, mayUsePublic, PUBLIC_NOTE } from '../im/ai'
import { blockedOffline, groupOnline, needsServer, reachCount, serverDown, waiting } from '../im/direct'
import { logout } from '../im/session'
import { imageViewerOpen, transferPanelReachable } from '../im/transfers'
import { serverHost } from '../pages/server'
import SettingsNav, { type SettingsSection } from '../settings/SettingsNav.vue'
import SettingsPane from '../settings/SettingsPane.vue'
import SearchPane from '../search/SearchPane.vue'
import WorkbenchView from '../workbench/WorkbenchView.vue'
import ConnectionBar from './ConnectionBar.vue'
import DirectBar from './DirectBar.vue'
import FeedbackHost from './FeedbackHost.vue'
import NoticePopup from '../notices/NoticePopup.vue'
import NoticesView from '../notices/NoticesView.vue'
import { popup, unacked } from '../notices/state'
import FilePreview from '../preview/FilePreview.vue'
import { target as previewing } from '../preview/state'
import NavRail from './NavRail.vue'
import TitleBar from './TitleBar.vue'
import { tier } from './tier'
import {
  activeConvId,
  activeConversation,
  avatarOf,
  book,
  bookTick,
  closeSearch,
  connection,
  connectionLabel,
  convDisplay,
  convEntries,
  hideConversation,
  meId,
  openAiEntry,
  openConversation,
  openDirect,
  openSearch,
  openSelfConv,
  setMuted,
  setPinned,
  settingsSection,
  unlistedGroups,
  view,
} from '../im/session'

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))

/** Ctrl / Cmd K 打开搜索页（标题栏搜索框的快捷键）；浏览器默认把它交给地址栏，先拦下来。 */
function onKeydown(e: KeyboardEvent): void {
  if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    openSearch()
  }
}

const groupCreateOpen = ref(false)
function createGroup(): void {
  if (!blockedOffline(needsServer('建群'))) groupCreateOpen.value = true
}
/** 打开着的群设置：从聊天标题栏、群信息栏或会话列表打开，不一定是当前的会话。 */
const settingsFor = ref<{ convId: number; tab?: 'members' | 'robots' | 'settings' }>()
const drawer = ref<InstanceType<typeof GroupSettingsDrawer>>()
const confirmingLogout = ref(false)

/** 面板开着时标题栏不放按钮：焦点跟着换过去，收起时换回来。 */
function showAsk(open: boolean): void {
  askOpen.value = open
  void nextTick(() => document.getElementById(open ? 'file-ask' : 'ask-file')?.focus())
}

/** 会话列表的搜索框里列出通讯录命中的人（给出“发消息”入口）。 */
function searchContacts(q: string) {
  void bookTick.value
  return book.search(q)
}

async function confirmLogout(): Promise<void> {
  confirmingLogout.value = false
  await logout()
}

function openGroupSettings(convId: number, tab?: 'members' | 'robots' | 'settings'): void {
  const open = () => (settingsFor.value = { convId, tab })
  if (!drawer.value) open()
  else if (settingsFor.value?.convId !== convId) drawer.value.close(open)
}
// 遮罩不盖会话列表和导航栏：换会话、换页面时一起关
watch([view, activeConvId], () => drawer.value?.close())
watchEffect(() => {
  transferPanelReachable.value = view.value === 'messages' && !!activeConversation.value && !previewing.value && !imageViewerOpen.value
})
</script>

<template>
  <div
    class="win"
    :class="{ t2k: tier === 'wide', tnr: tier === 'narrow' }"
  >
    <TitleBar />
    <ConnectionBar />
    <DirectBar />
    <div class="wbody">
      <NavRail />

      <ConversationList
        v-if="view === 'messages' || view === 'search'"
        :entries="convEntries"
        :unlisted-groups="unlistedGroups"
        :active-id="activeConvId"
        :display="convDisplay"
        :avatar-of="avatarOf"
        :me-id="meId"
        :search-contacts="searchContacts"
        :offline="serverDown ? { online: reachCount.total, groupOnline, waiting } : undefined"
        :summary="aiStatus || serverDown ? { problem: aiProblem('summary'), note: mayUsePublic('summary') ? PUBLIC_NOTE : undefined } : undefined"
        @select="$event.conv.id ? openConversation($event.conv.id) : openAiEntry()"
        @summarize="(id, range) => summarize(id, range, () => openConversation(id))"
        @open-direct="openDirect"
        @open-self="openSelfConv"
        @create-group="createGroup"
        @pin="setPinned"
        @mute="setMuted"
        @group-settings="openGroupSettings"
        @hide="hideConversation"
        @search-messages="openSearch({ keyword: $event })"
      />
      <ContactsTree
        v-else-if="view === 'contacts'"
        @create-group="createGroup"
      />
      <FilesNav v-else-if="view === 'files'" />
      <AiNav v-else-if="view === 'ai'" />
      <SettingsNav
        v-else-if="view === 'settings'"
        :section="settingsSection as SettingsSection"
        :version="APP_VERSION"
        :connection-label="connectionLabel"
        :server="connection === 'online' ? serverHost(im) : ''"
        @select="settingsSection = $event"
        @logout="confirmingLogout = true"
      />

      <div class="sheet">
        <template v-if="view === 'messages'">
          <ChatPane
            v-if="activeConversation"
            :settings-open="!!settingsFor"
            @group-settings="openGroupSettings"
          />
          <main
            v-else
            class="pane"
          >
            <div class="emp pane-empty">
              <span class="empi"><ImIcon
                name="chat"
                :size="28"
              /></span>
              <b>选择一个会话</b>
              <p>从左边的列表打开一个会话，或者到通讯录里找人发消息</p>
            </div>
          </main>
        </template>
        <SearchPane
          v-else-if="view === 'search'"
          @close="closeSearch"
        />
        <ContactsPane v-else-if="view === 'contacts'" />
        <WorkbenchView v-else-if="view === 'workbench'" />
        <FilesView v-else-if="view === 'files'" />
        <AiPane v-else-if="view === 'ai'" />
        <NoticesView v-else-if="view === 'notices'" />
        <SettingsPane v-else />

        <FilePreview v-if="previewing">
          <template
            v-if="askable && !askOpen"
            #tools
          >
            <button
              id="ask-file"
              type="button"
              class="btn btn-ai"
              @click="showAsk(true)"
            >
              <ImIcon
                name="spark"
                :size="16"
              />问这份文件
            </button>
          </template>
          <template
            v-if="askable && askOpen"
            #ask
          >
            <FileAsk
              :key="previewing.file.id"
              :file-id="previewing.file.id"
              @close="showAsk(false)"
            />
          </template>
        </FilePreview>

        <!-- 遮罩不盖会话列表，开着时能再点别的群：换群要整个重建，否则界面还是原来的群、操作却落到新的群 -->
        <GroupSettingsDrawer
          v-if="settingsFor"
          :key="settingsFor.convId"
          ref="drawer"
          :conv-id="settingsFor.convId"
          :initial-tab="settingsFor.tab"
          @close="settingsFor = undefined"
        />

        <ImDialog
          v-if="confirmingLogout"
          title="退出登录"
          body="退出后要重新输入工号和密码才能回到工作台。"
          confirm-text="退出登录"
          danger
          @confirm="confirmLogout"
          @cancel="confirmingLogout = false"
        />
      </div>

      <GroupCreateDialog
        v-if="groupCreateOpen"
        @close="groupCreateOpen = false"
      />
      <NoticePopup
        v-if="popup"
        :notice="popup"
        :more="unacked.length - 1"
      />
    </div>
    <PersonCard />
    <FeedbackHost />
  </div>
</template>

<style scoped>
.pane-empty {
  flex: 1;
  align-items: center;
  justify-content: center;
}
</style>
