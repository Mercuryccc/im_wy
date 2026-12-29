<script setup lang="ts">
/**
 * 群设置抽屉（原型 GroupSettings）：贴着工作区右边，480（2K 560），遮罩盖住聊天区和群信息栏。
 * 成员 / 群机器人 / 设置 三页。
 * 入口按本人在群里的身份显示（convs.md「角色与权限」，部门群另见「部门群」）：
 * - 普通成员：添加成员；没有改名、移人、设管理员、全员禁言、退群以外的管理入口；
 * - 群管理员：移出普通成员、改名、改公告、全员禁言、退出群聊；
 * - 群主：另可设 / 取消管理员、转让群主、解散群聊；退出群聊要先转让。
 * - 部门群：成员由组织架构决定，不显示拉人、移人、设管理员、退群、解散。
 * 群机器人页在 RobotPanel.vue；它有还没复制的地址时，关抽屉前先问一句。
 * 抽屉自己取会话资料和成员列表，所以从会话列表打开不在当前页的群也可以。
 */
import { computed, onBeforeUnmount, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import {
  conversationCaps,
  conversationTitle,
  isConvActive,
  primaryMembership,
  readonlyText,
  type ConvCaps,
  type StoredConversation,
} from '@im/core'
import type { ConvMember } from '@im/protocol'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'
import { toast, toastError } from '../im/notify'
import {
  addMembers,
  avatarOf,
  book,
  dissolveGroup,
  editNotice,
  engine,
  leaveGroup,
  meId,
  removeMember,
  renameGroup,
  setAdminRole,
  setMuteAll,
  setMuted,
  setPinned,
  transferOwner,
} from '../im/session'
import VirtualList from '../chat/VirtualList.vue'
import { togglePerson } from '../contacts/card'
import { openGroupSpace, useGroupSpace } from '../files/group'
import MemberPicker from './MemberPicker.vue'
import { recentIds } from './recent'
import RobotPanel from './RobotPanel.vue'

type Tab = 'members' | 'robots' | 'settings'

const props = defineProps<{ convId: number; initialTab?: Tab }>()
const emit = defineEmits<{ close: [] }>()

const tab = ref<Tab>(props.initialTab ?? 'members')
const conv = shallowRef<StoredConversation>()
const members = ref<ConvMember[]>([])
const loading = ref(true)

const caps = computed<ConvCaps | undefined>(() => (conv.value ? conversationCaps(conv.value, meId.value) : undefined))
const roleLabel = computed(() => {
  if (!caps.value) return ''
  // 已退出、被移出、已解散：不再有身份，只说明现状
  if (!caps.value.active) return readonlyText(caps.value.readonlyReason) ?? ''
  if (caps.value.isDeptGroup) return '部门群'
  if (caps.value.isOwner) return '你是群主'
  if (caps.value.isAdmin) return '你是群管理员'
  return '你是群成员'
})
/** 标题下的一行：在群里时是“人数 · 身份”；已退出、被移出、已解散时人数没有意义，只说明现状。 */
const headLine = computed(() => (caps.value?.active ? `${members.value.length} 人 · ${roleLabel.value}` : roleLabel.value))

async function load(): Promise<void> {
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  try {
    const c = await im.convs.get(props.convId)
    if (epoch !== engine.epoch) return // 途中退出登录：不能写进下一个账号的数据里
    await engine.putConversation(c, since)
    await followSettings()
    conv.value = c
    // 已退出、被移出、已解散：不再是成员，取不到成员列表（403），抽屉只说明现状
    if (isConvActive(c)) members.value = (await im.convs.members(props.convId)).items
  } catch (e) {
    toastError(e, '打不开群设置')
    emit('close')
  } finally {
    loading.value = false
  }
}

// 免打扰、置顶跟着本地库变：会话列表或别的终端也会改。只更新这两个，整个换掉 conv 会重置没保存的群名、公告
const muted = ref(false)
const pinned = ref(false)
async function followSettings(): Promise<void> {
  const c = await engine.getConversation(props.convId)
  if (!c) return
  muted.value = !!c.muted
  pinned.value = !!c.pinned
}
onUnmounted(engine.onConversations(() => void followSettings()))

onMounted(() => {
  window.addEventListener('keydown', onKey)
  void load()
})

// ---- 键盘：打开后焦点进抽屉，Esc 关闭，关闭后焦点回到打开它的按钮 ----

const box = ref<HTMLElement>()
const opener = document.activeElement
watch(box, (el) => el?.focus({ preventScroll: true }), { flush: 'post' })

/** 抽屉上面的确认弹窗自己处理 Esc，不会传到这里。 */
function onKey(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || e.isComposing) return
  if (adding.value) adding.value = false
  else if (tab.value !== 'robots' || !robots.value?.back()) close()
}

const robots = ref<InstanceType<typeof RobotPanel>>()
/** 正在问要不要关；确定以后做什么。 */
const closing = shallowRef<() => void>()

/** 关抽屉，或换成别的群（then）；有还没复制的地址时先问一句。会话失效时外壳整个换掉，不经过这里。 */
function close(then: () => void = () => emit('close')): void {
  if (!robots.value?.unsaved) return then()
  robots.value.stay()
  closing.value = then
}

/** 回到显示地址的地方；在选人页时也退出来，已经选的人留着。 */
function backToCopy(): void {
  closing.value = undefined
  adding.value = false
  tab.value = 'robots'
}

defineExpose({ close })

onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
onUnmounted(() => {
  if (opener instanceof HTMLElement && opener.isConnected) opener.focus({ preventScroll: true })
})

/** 改动了群资料或成员：抽屉和本地缓存都换成最新的。 */
async function refresh(): Promise<void> {
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  const c = await im.convs.get(props.convId).catch(() => undefined)
  if (epoch !== engine.epoch) return
  if (c) {
    conv.value = c
    await engine.putConversation(c, since)
  }
  const res = await im.convs.members(props.convId).catch(() => undefined)
  if (res) members.value = res.items
  void robots.value?.load() // 身份可能变了
}

// ---- 群空间 ----

const { space, status: spaceStatus, reload: reloadSpace } = useGroupSpace(() => props.convId)
const openingSpace = ref(false)
const spaceBusy = ref(false)

async function confirmOpenSpace(): Promise<void> {
  spaceBusy.value = true
  const problem = await openGroupSpace(props.convId)
  spaceBusy.value = false
  openingSpace.value = false
  toast(problem ?? '群空间已开启', problem ? 'bad' : 'ok')
  void reloadSpace()
}

// ---- 成员页 ----

const query = ref('')
const adding = ref(false)
const toAdd = ref<number[]>([])
const removing = ref<ConvMember>()
const transferring = ref(false)
const newOwner = ref<number>()

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return members.value
  return members.value.filter((m) => m.user.display_name.toLowerCase().includes(q))
})

function isMe(userId: number): boolean {
  return userId === meId.value
}

function jobTitle(m: ConvMember): string {
  const user = book.user(m.user.id)
  if (m.disabled) return '账号已停用'
  const membership = user ? primaryMembership(user) : undefined
  if (membership?.title) return membership.title
  return membership ? (book.dept(membership.dept_id)?.name ?? '') : ''
}

/** 能对这名成员做什么：设 / 取消管理员只有群主；移出按群主或群管理员。 */
function canSetAdmin(m: ConvMember): boolean {
  return !!caps.value?.canSetAdmins && m.role === 'member' && !m.disabled
}

function canUnsetAdmin(m: ConvMember): boolean {
  return !!caps.value?.canSetAdmins && m.role === 'admin'
}

function canRemove(m: ConvMember): boolean {
  if (!caps.value?.canRemoveMembers || isMe(m.user.id) || m.role === 'owner') return false
  return caps.value.isOwner || m.role === 'member'
}

async function toggleAdmin(m: ConvMember): Promise<void> {
  if (await setAdminRole(props.convId, m.user.id, m.role !== 'admin')) await refresh()
}

async function confirmRemove(): Promise<void> {
  const target = removing.value
  if (!target) return
  if (await removeMember(props.convId, target.user.id)) {
    toast(`已把 ${target.user.display_name} 移出群聊`, 'ok')
    removing.value = undefined
    await refresh()
  }
}

const transferable = computed(() => members.value.filter((m) => !m.disabled && !isMe(m.user.id)))

async function confirmTransfer(): Promise<void> {
  if (newOwner.value === undefined) return
  if (await transferOwner(props.convId, newOwner.value)) {
    transferring.value = false
    newOwner.value = undefined
    await refresh()
  }
}

async function confirmAdd(): Promise<void> {
  if (!toAdd.value.length) return
  if (await addMembers(props.convId, toAdd.value)) {
    toAdd.value = []
    adding.value = false
    await refresh()
  }
}

// ---- 设置页 ----

const nameDraft = ref('')
const noticeDraft = ref('')
const nameSaving = ref(false)
const noticeSaving = ref(false)
const leaving = ref(false)
const dissolving = ref(false)

const noticeOf = (c: StoredConversation | undefined) => (c?.notice as { text?: string } | undefined)?.text ?? ''
// 保存一项会整个换掉 conv：没改过的、刚保存好的跟着换，另一项写了一半的留着
watch(conv, (c, was) => {
  const next = (draft: string, old: string, now: string) => (draft === old || draft.trim() === now.trim() ? now : draft)
  nameDraft.value = next(nameDraft.value, was?.name ?? '', c?.name ?? '')
  noticeDraft.value = next(noticeDraft.value, noticeOf(was), noticeOf(c))
})

const nameChanged = computed(() => nameDraft.value.trim() !== (conv.value?.name ?? '') && nameDraft.value.trim().length > 0)
const noticeText = computed(() => noticeOf(conv.value))
const noticeChanged = computed(() => noticeDraft.value !== noticeText.value)

async function saveName(): Promise<void> {
  if (!nameChanged.value || nameSaving.value) return
  nameSaving.value = true
  const ok = await renameGroup(props.convId, nameDraft.value.trim())
  nameSaving.value = false
  if (ok) await refresh()
}

function resetNotice(): void {
  noticeDraft.value = noticeText.value
}

async function saveNotice(): Promise<void> {
  if (!noticeChanged.value || noticeSaving.value) return
  noticeSaving.value = true
  const ok = await editNotice(props.convId, noticeDraft.value.trim())
  noticeSaving.value = false
  if (ok) await refresh()
}

async function confirmLeave(): Promise<void> {
  if (await leaveGroup(props.convId)) {
    leaving.value = false
    emit('close')
  }
}

/** 开过群空间的写明文件以后谁还能看；没取到开没开过时带上“如果”。 */
const dissolveText = computed(() => {
  const files = '解散后只有你还能查看和下载群空间里的文件，其他人都打不开，请先通知大家另存。'
  const about = space.value ? files : spaceStatus.value === 'ready' ? '' : `如果开过群空间，${files}`
  return `解散“${conv.value ? conversationTitle(conv.value) : ''}”后所有成员都退出，聊天记录仍按保留期限存档。${about}这一操作不能撤销。`
})

async function confirmDissolve(): Promise<void> {
  if (await dissolveGroup(props.convId)) {
    dissolving.value = false
    emit('close')
  }
}

</script>

<template>
  <div
    class="scrim"
    aria-hidden="true"
    @click="close()"
  />
  <aside
    v-if="conv && caps"
    ref="box"
    class="drw gsd"
    tabindex="-1"
    role="dialog"
    aria-modal="true"
    aria-labelledby="gs-title"
  >
    <div class="drh">
      <ImFace
        :name="conversationTitle(conv)"
        shape="square"
        :size="40"
      />
      <div class="gtt">
        <h2 id="gs-title">
          {{ adding ? '添加成员' : '群设置' }} · {{ conversationTitle(conv) }}
        </h2>
        <p class="num">
          {{ headLine }}
        </p>
      </div>
      <button
        type="button"
        class="ib"
        aria-label="关闭"
        @click="close()"
      >
        <ImIcon
          name="close"
          :size="20"
        />
      </button>
    </div>

    <nav
      v-if="!adding"
      class="tabs gst"
      role="tablist"
      aria-label="群设置"
    >
      <button
        v-for="t in [
          { key: 'members', label: '成员', count: caps.active ? members.length : undefined },
          { key: 'robots', label: '群机器人', count: robots?.count },
          { key: 'settings', label: '设置', count: undefined },
        ]"
        :key="t.key"
        type="button"
        role="tab"
        :aria-selected="tab === t.key"
        @click="tab = t.key as Tab"
      >
        {{ t.label }}
        <span
          v-if="t.count !== undefined"
          class="bdg mt num"
        >{{ t.count }}</span>
      </button>
    </nav>

    <!-- 给群添加成员：选人（已在群里的不能选） -->
    <template v-if="adding">
      <div class="drb is-flex adding">
        <MemberPicker
          v-model="toAdd"
          mode="add"
          :me-id="meId"
          :book="book"
          :avatar-of="avatarOf"
          :recent-ids="recentIds"
          :groups="[]"
          :group-contacts="undefined"
          :group-loading="false"
          :exclude="members.map((m) => m.user.id)"
        />
      </div>
      <div class="drf">
        <button
          type="button"
          class="btn"
          @click="adding = false"
        >
          取消
        </button>
        <button
          type="button"
          class="btn btn-p"
          :disabled="!toAdd.length"
          @click="confirmAdd"
        >
          添加（{{ toAdd.length }} 人）
        </button>
      </div>
    </template>

    <div
      v-else-if="tab === 'members'"
      class="drb is-flex"
    >
      <div class="gsp">
        <div class="gsr">
          <label
            v-if="caps.active"
            class="srch"
          >
            <ImIcon
              name="search"
              :size="16"
            />
            <span class="sr">搜索群成员</span>
            <input
              v-model="query"
              type="search"
              placeholder="搜索群成员"
            >
          </label>
          <button
            v-if="caps.canAddMembers"
            type="button"
            class="btn"
            @click="adding = true"
          >
            <ImIcon
              name="add-member"
              :size="16"
            />
            添加成员
          </button>
        </div>
        <VirtualList
          :items="filtered"
          :item-key="(m: ConvMember) => String(m.user.id)"
          :estimate="56"
          :overscan="320"
          :stick-to-bottom="false"
          class="ml"
        >
          <template #default="{ item }">
            <div class="mr">
              <component
                :is="isMe(item.user.id) ? 'span' : 'button'"
                :type="isMe(item.user.id) ? undefined : 'button'"
                class="mp"
                @click="isMe(item.user.id) || togglePerson(item.user.id, item.user.display_name, $event.currentTarget as HTMLElement)"
              >
                <ImFace
                  :name="item.user.display_name"
                  :size="36"
                  :user="{ id: item.user.id, avatar_ver: avatarOf(item.user.id) }"
                />
                <span class="mn">
                  <span class="mnt">
                    <b>{{ item.user.display_name }}<template v-if="isMe(item.user.id)">（我）</template></b>
                    <span
                      v-if="item.role === 'owner'"
                      class="tg"
                    ><ImIcon
                      name="crown"
                      :size="12"
                    />群主</span>
                    <span
                      v-else-if="item.role === 'admin'"
                      class="tg"
                    >群管理员</span>
                  </span>
                  <small>{{ jobTitle(item) }}</small>
                </span>
              </component>
              <span
                v-if="canSetAdmin(item) || canUnsetAdmin(item) || canRemove(item)"
                class="ma"
              >
                <button
                  v-if="canSetAdmin(item) || canUnsetAdmin(item)"
                  type="button"
                  class="btn btn-sm"
                  @click="toggleAdmin(item)"
                >
                  {{ item.role === 'admin' ? '取消管理员' : '设为管理员' }}
                </button>
                <button
                  v-if="canRemove(item)"
                  type="button"
                  class="btn btn-sm btn-g rmv"
                  @click="removing = item"
                >
                  移出
                </button>
              </span>
            </div>
          </template>
        </VirtualList>
        <div
          v-if="!filtered.length"
          class="gcs"
        >
          {{ loading ? '正在读取成员…' : caps.active ? '没有匹配的成员' : '不在群里时不显示成员' }}
        </div>
        <div class="note">
          <ImIcon
            name="info"
            :size="16"
          />
          <span class="fill">
            {{ !caps.active ? '不在群里时不显示成员，也不能再改动群资料。' : caps.isDeptGroup ? '部门群的成员随组织架构自动调整。' : caps.isAdmin ? '群主可设置群管理员、转让群主；群主和管理员可以移出成员、撤回任何人的消息。' : '群里的成员都可以添加成员；群主和管理员可以移出成员、撤回任何人的消息。' }}
          </span>
          <button
            v-if="caps.canTransferOwner"
            type="button"
            class="btn btn-sm"
            @click="transferring = true"
          >
            <ImIcon
              name="transfer"
              :size="14"
            />
            转让群主…
          </button>
        </div>
      </div>
    </div>

    <div
      v-else-if="tab === 'settings'"
      class="drb"
    >
      <div class="gsp">
        <label
          v-if="caps.canRename"
          class="fld"
        >
          <span class="flb">群名称</span>
          <div class="gsr">
            <input
              v-model="nameDraft"
              class="ipt"
              type="text"
              maxlength="30"
              :disabled="nameSaving"
            >
            <button
              type="button"
              class="btn"
              :disabled="!nameChanged || nameSaving"
              @click="saveName"
            >
              保存
            </button>
          </div>
        </label>

        <label
          v-if="caps.canEditNotice"
          class="fld"
        >
          <span class="flb">群公告</span>
          <textarea
            v-model="noticeDraft"
            class="ipt"
            rows="3"
            maxlength="1000"
            :disabled="noticeSaving"
          />
          <span class="help">修改后通知全体成员</span>
          <div
            v-if="noticeChanged"
            class="gsr"
          >
            <button
              type="button"
              class="btn btn-sm btn-p"
              :disabled="noticeSaving"
              @click="saveNotice"
            >
              保存公告
            </button>
            <button
              type="button"
              class="btn btn-sm"
              :disabled="noticeSaving"
              @click="resetNotice"
            >
              撤销
            </button>
          </div>
        </label>

        <section class="card sts">
          <div
            v-if="caps.canMuteAll"
            class="str"
          >
            <span class="stt">
              <span id="gs-mute-all">全员禁言</span>
              <small>开启后只有群主和群管理员可以发言</small>
            </span>
            <ImSwitch
              :model-value="!!conv.mute_all"
              aria-labelledby="gs-mute-all"
              :disabled="!caps.active"
              @update:model-value="setMuteAll(convId, $event).then((ok) => { if (ok) return refresh() })"
            />
          </div>
          <div
            v-if="caps.active"
            class="str"
          >
            <span class="stt">
              <span id="gs-space">开启群空间</span>
              <small v-if="caps.isDeptGroup">部门群自动使用{{ space?.name ?? '部门空间' }}</small>
              <small v-else>群成员在群空间里共享文件，开启后不能关闭</small>
            </span>
            <ImSwitch
              v-if="caps.isDeptGroup || space || (caps.isOwner && spaceStatus === 'ready')"
              :model-value="caps.isDeptGroup || !!space"
              aria-labelledby="gs-space"
              :disabled="caps.isDeptGroup || !!space"
              :title="caps.isDeptGroup ? '部门群固定开启' : space ? '开启后不能关闭' : undefined"
              @update:model-value="openingSpace = true"
            />
            <span
              v-else
              class="sysr"
            >{{ spaceStatus === 'loading' ? '正在读取…' : spaceStatus === 'failed' ? '没有取到' : '由群主开启' }}</span>
          </div>
          <div class="str">
            <span class="stt">
              <span>@所有人</span>
              <small>仅群主和群管理员可以使用</small>
            </span>
            <span class="sysr"><ImIcon
              name="shield"
              :size="14"
            />系统规则</span>
          </div>
          <div class="str">
            <span class="stt">
              <span id="gs-mute">消息免打扰</span>
              <small>不弹通知，@我的消息仍然提醒</small>
            </span>
            <ImSwitch
              :model-value="muted"
              aria-labelledby="gs-mute"
              @update:model-value="setMuted(convId, $event)"
            />
          </div>
          <div class="str">
            <span class="stt">
              <span id="gs-pin">置顶会话</span>
              <small>在消息列表里固定在最上面</small>
            </span>
            <ImSwitch
              :model-value="pinned"
              aria-labelledby="gs-pin"
              @update:model-value="setPinned(convId, $event)"
            />
          </div>
        </section>

        <div
          v-if="caps.canLeave || caps.canDissolve"
          class="dz"
        >
          <button
            v-if="caps.canLeave"
            type="button"
            class="btn"
            @click="leaving = true"
          >
            <ImIcon
              name="leave"
              :size="16"
            />
            退出群聊
          </button>
          <button
            v-if="caps.canDissolve"
            type="button"
            class="btn btn-d"
            @click="dissolving = true"
          >
            <ImIcon
              name="trash"
              :size="16"
            />
            解散群聊
          </button>
        </div>
        <p
          v-if="caps.canLeave || caps.canDissolve"
          class="help dzn"
        >
          群主要先转让群主才能退出；解散后聊天记录仍按保留期限存档。
        </p>
      </div>
    </div>

    <!-- 换页时不拆掉：地址只显示一次，切走再回来还要在 -->
    <div
      v-show="!adding && tab === 'robots'"
      class="drb"
    >
      <RobotPanel
        v-if="caps.active"
        ref="robots"
        :conv-id="convId"
        :manager="caps.isOwner || caps.isAdmin"
        :me="meId"
        @lost="refresh"
      />
      <div
        v-else
        class="note"
      >
        <ImIcon
          name="info"
          :size="16"
        />
        <span>不在群里时不显示群机器人。</span>
      </div>
    </div>

    <ImDialog
      v-if="closing"
      title="还没有复制"
      body="机器人的地址或密钥只显示这一次，关掉以后不能再查看，只能重置。"
      confirm-text="仍然关闭"
      cancel-text="回去复制"
      danger
      @confirm="closing()"
      @cancel="backToCopy"
    />
    <ImDialog
      v-if="removing"
      title="移出成员"
      :body="`把“${removing.user.display_name}”移出群聊后，对方不能再在群里发消息，也看不到之后的消息；以后重新加入，也不能再从服务器取回移出前的聊天记录。`"
      confirm-text="移出"
      danger
      @confirm="confirmRemove"
      @cancel="removing = undefined"
    />
    <ImDialog
      v-if="openingSpace"
      title="开启群空间"
      body="群成员都能在群空间里上传和修改文件，你是空间管理员。开启后不能关闭。"
      confirm-text="开启"
      :busy="spaceBusy"
      @confirm="confirmOpenSpace"
      @cancel="openingSpace = false"
    />
    <ImDialog
      v-if="leaving"
      title="退出群聊"
      :body="`${robots?.unsaved ? '机器人的新地址或密钥还没有复制，退出后不能再查看，也不能自己重置。' : ''}退出后不再收到这个群的消息，聊天记录仍按保留期限存档。`"
      confirm-text="退出"
      danger
      @confirm="confirmLeave"
      @cancel="leaving = false"
    />
    <ImDialog
      v-if="dissolving"
      title="解散群聊"
      :body="dissolveText"
      confirm-text="解散"
      danger
      @confirm="confirmDissolve"
      @cancel="dissolving = false"
    />
    <ImDialog
      v-if="transferring"
      title="转让群主"
      confirm-text="转让"
      :disabled="newOwner === undefined"
      @confirm="confirmTransfer"
      @cancel="transferring = false"
    >
      <div class="tfo">
        <p class="help">
          转让后你成为普通成员；新群主如果原来是群管理员，不再算群管理员。
        </p>
        <div class="tfl">
          <button
            v-for="m in transferable"
            :key="m.user.id"
            type="button"
            class="tf"
            :aria-pressed="newOwner === m.user.id"
            @click="newOwner = m.user.id"
          >
            <ImFace
              :name="m.user.display_name"
              :size="28"
              :user="{ id: m.user.id, avatar_ver: avatarOf(m.user.id) }"
            />
            <span class="ell">{{ m.user.display_name }}</span>
            <ImIcon
              v-if="newOwner === m.user.id"
              name="check"
              :size="16"
            />
          </button>
        </div>
      </div>
    </ImDialog>
  </aside>
  <div
    v-else
    class="drw gsd"
    aria-busy="true"
  >
    <div class="drh">
      <h2>群设置</h2>
      <button
        type="button"
        class="ib"
        aria-label="关闭"
        @click="emit('close')"
      >
        <ImIcon
          name="close"
          :size="20"
        />
      </button>
    </div>
  </div>
</template>

<style scoped>
.gsd {
  max-width: 100%;
  outline: none;
}
.gsd .drh {
  gap: 12px;
}
.gtt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.gtt h2 {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.gtt p {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.gst {
  flex: none;
  padding: 0 24px;
}
.gst .bdg {
  margin-left: 2px;
}
.gsd .drb {
  padding: 20px 24px;
}
.drb.is-flex {
  overflow: hidden;
  padding: 20px 0 16px;
}
.drb.is-flex.adding {
  padding: 0;
}
/* 成员页里列表通到抽屉两边，其余内容留出左右边距 */
.is-flex > .gsp > :not(.ml) {
  margin-left: 24px;
  margin-right: 24px;
}
.drb.is-flex > :deep(.gcb) {
  margin-left: 0;
  margin-right: 0;
}
.gsp {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
/* 成员 */
.gsr {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: none;
}
.gsr .srch {
  flex: 1;
  height: var(--h-md);
}
.gsr .btn > :first-child {
  color: var(--ink2);
}
.ml {
  flex: 1;
  min-height: 0;
}
.gsp .ml :deep(.vl-item) {
  padding: 0 24px;
}
.mr {
  height: 56px;
  display: flex;
  align-items: center;
  gap: 12px;
  border-bottom: 1px solid var(--hl);
}
/* 点头像、姓名弹出小资料卡；本人的不能点 */
.mp {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  text-align: left;
}
.mn {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.mnt {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
}
.mnt b {
  font-weight: 500;
}
.mnt .tg {
  gap: 2px;
}
.mn small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ma {
  flex: none;
  display: flex;
  gap: 8px;
}
.rmv {
  color: var(--bad-tx);
}
.gcs {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
  padding: 12px 0;
}
.gsd .note {
  flex: none;
  align-items: center;
}
.gsd .note > :first-child {
  margin-top: 0;
}
.note .btn {
  flex: none;
}
/* 设置 */
.gsd textarea.ipt {
  min-height: 88px;
}
.fld .gsr {
  width: 100%;
}
.sts {
  padding: 4px 16px;
}
.str {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 16px;
  border-bottom: 1px solid var(--hl);
  font-size: 14px;
  line-height: 22px;
}
.str:last-child {
  border-bottom: 0;
}
.stt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.stt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sysr {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.dz {
  display: flex;
  gap: 8px;
}
.dzn {
  margin: -8px 0 0;
}
/* 转让群主 */
.tfo {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.tfo .help {
  margin: 0;
}
.tfl {
  max-height: 300px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}
.tf {
  height: 44px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 14px;
  color: var(--ink);
  text-align: left;
}
.tf:hover {
  background: var(--row-hv);
}
.tf > .ell + * {
  margin-left: auto;
  color: var(--link);
}
</style>
