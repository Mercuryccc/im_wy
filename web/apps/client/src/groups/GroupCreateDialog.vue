<script setup lang="ts">
/**
 * 发起群聊（原型 GroupCreate）：在 .wbody 里的遮罩 + 1000 × 760 的弹窗。
 * 选人、群名称在这里，建群走 session.createGroup（建群人是群主），成功后关掉并打开新群。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { conversationTitle, isConvActive } from '@im/core'
import type { OrgContact } from '@im/protocol'
import { im } from '../client'
import ImIcon from '../components/ImIcon.vue'
import { toastError } from '../im/notify'
import { avatarOf, book, convEntries, createGroup, meId } from '../im/session'
import MemberPicker from './MemberPicker.vue'

const emit = defineEmits<{ close: [] }>()

const selected = ref<number[]>([])
const name = ref('')
const busy = ref(false)
const groupContacts = ref<OrgContact[] | undefined>()
const groupLoading = ref(false)
let loadedGroup = 0

const myGroups = computed(() =>
  convEntries.value
    .filter((e) => e.kind === 'conv' && e.conv.type === 'group' && isConvActive(e.conv))
    .map((e) => ({ id: e.conv.id, name: conversationTitle(e.conv) })),
)
const recentIds = computed(() =>
  convEntries.value
    .filter((e) => e.kind === 'conv' && e.conv.type === 'direct' && e.conv.peer_user)
    .map((e) => e.conv.peer_user!.id),
)

const myName = computed(() => book.me?.display_name ?? '我')
/** 不填群名时服务端用建群人和前两位成员的姓名（convs.md），这里只是提示。 */
const defaultName = computed(() =>
  [myName.value, ...selected.value.slice(0, 2).map((id) => book.userName(id) ?? '某同事')].join('、'),
)

async function loadGroup(groupId: number): Promise<void> {
  if (loadedGroup === groupId && groupContacts.value) return
  loadedGroup = groupId
  groupLoading.value = true
  try {
    const res = await im.convs.members(groupId)
    // 停用的、通讯录里看不到的人由选人组件过滤
    groupContacts.value = res.items.map((m) => book.user(m.user.id)).filter((u): u is OrgContact => !!u)
  } catch (e) {
    groupContacts.value = []
    toastError(e, '取不到这个群的成员')
  } finally {
    groupLoading.value = false
  }
}

async function submit(): Promise<void> {
  if (!selected.value.length || busy.value) return
  busy.value = true
  const conv = await createGroup(name.value, selected.value)
  busy.value = false
  if (conv) emit('close')
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape' && !busy.value) emit('close')
}

onMounted(() => document.addEventListener('keydown', onKey))
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <div
    class="scrim cen"
    @pointerdown.self="!busy && emit('close')"
  >
    <div
      class="mdl gc"
      role="dialog"
      aria-modal="true"
      aria-labelledby="gc-title"
    >
      <div class="mdh">
        <div class="gtt">
          <h2 id="gc-title">
            发起群聊
          </h2>
          <p>从组织架构里勾选成员，也可以直接搜索</p>
        </div>
        <button
          type="button"
          class="ib"
          aria-label="关闭"
          :disabled="busy"
          @click="emit('close')"
        >
          <ImIcon
            name="close"
            :size="20"
          />
        </button>
      </div>
      <MemberPicker
        v-model="selected"
        mode="create"
        :me-id="meId"
        :book="book"
        :avatar-of="avatarOf"
        :recent-ids="recentIds"
        :groups="myGroups"
        :group-contacts="groupContacts"
        :group-loading="groupLoading"
        :exclude="[]"
        @load-group="loadGroup"
      >
        <template #tail>
          <label class="fld gnm">
            <span class="flb">群名称（可不填）</span>
            <input
              v-model="name"
              class="ipt"
              type="text"
              maxlength="30"
              :placeholder="defaultName"
            >
            <span class="help">不填就用前三位成员的名字</span>
          </label>
        </template>
      </MemberPicker>
      <div class="mdf gcf">
        <span class="gfn">
          <ImIcon
            name="info"
            :size="16"
          />建群后你是群主，可以设置群管理员；单个群最多 500 人。
        </span>
        <span class="fill" />
        <button
          type="button"
          class="btn"
          :disabled="busy"
          @click="emit('close')"
        >
          取消
        </button>
        <button
          type="button"
          class="btn btn-p"
          :disabled="!selected.length || busy"
          @click="submit"
        >
          创建（{{ selected.length + 1 }} 人）
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mdl.gc {
  width: 1000px;
  height: 760px;
  max-height: calc(100% - 32px);
}
.t2k .mdl.gc {
  width: 1120px;
  height: 800px;
}
.gc .mdh {
  padding: 20px 20px 16px 24px;
  border-bottom: 1px solid var(--hl);
}
.gtt {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.gtt p {
  margin: 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.gnm {
  flex: none;
  padding: 16px;
  border-top: 1px solid var(--hl);
}
.gcf {
  align-items: center;
  border-top: 1px solid var(--hl);
}
.gfn {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.gfn > :first-child {
  flex: none;
  color: var(--ink3);
}
.fill {
  flex: 1;
}
</style>
