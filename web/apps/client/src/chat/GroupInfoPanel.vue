<script setup lang="ts">
/**
 * 右侧群信息栏（原型 Main 的 .info）：群公告、成员、群文件（由 ChatPane 放进来）、群机器人（开放平台接入后放进来的位置）、
 * 本人的会话设置（消息免打扰、置顶会话）。只在群聊里显示。
 */
import { computed } from 'vue'
import type { ConvMember, ConvNotice } from '@im/protocol'
import { formatListTime, type ConvCaps, type StoredConversation } from '@im/core'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'
import { tier } from '../shell/tier'

const props = defineProps<{
  conv: StoredConversation
  caps: ConvCaps
  members: ConvMember[]
  nameOf: (id: number) => string | undefined
  avatarOf: (userId: number) => number | undefined
}>()

const emit = defineEmits<{
  close: []
  editNotice: []
  manage: []
  'update:muted': [muted: boolean]
  'update:pinned': [pinned: boolean]
  pending: [label: string]
}>()

const notice = computed(() => (props.conv.notice ? (props.conv.notice as ConvNotice) : undefined))
const noticeDate = computed(() => (notice.value ? formatListTime(Date.parse(notice.value.updated_at)) : ''))
/** 成员格显示两行（原型 .mem）：1K 每行 5 格，2K 每行 6 格；放不下时最后一格是“全部”。 */
const gridLimit = computed(() => {
  const cells = tier.value === 'wide' ? 12 : 10
  return props.members.length > cells ? cells - 1 : cells
})
const shown = computed(() => props.members.slice(0, gridLimit.value))
const rest = computed(() => Math.max(0, props.members.length - gridLimit.value))
</script>

<template>
  <aside
    class="info"
    aria-label="群信息"
  >
    <div class="inh">
      <h2>群信息</h2>
      <button
        type="button"
        class="ib"
        aria-label="收起群信息"
        title="收起群信息"
        @click="emit('close')"
      >
        <ImIcon
          name="collapse"
          :size="20"
        />
      </button>
    </div>
    <div class="ibody">
      <section class="card sec is">
        <div class="sech">
          <span class="lb">群公告</span>
          <button
            v-if="caps.canEditNotice"
            type="button"
            class="lk"
            @click="emit('editNotice')"
          >
            {{ notice ? '编辑' : '设置' }}
          </button>
        </div>
        <p
          v-if="notice"
          class="ip"
        >
          {{ notice.text }}
        </p>
        <p
          v-else
          class="ip c-ink3"
        >
          {{ caps.canEditNotice ? '还没有群公告' : '群主和群管理员可以设置群公告' }}
        </p>
        <span
          v-if="notice"
          class="by num"
        >
          <ImFace
            :name="notice.updated_by.display_name"
            :size="20"
            :user="{ id: notice.updated_by.id, avatar_ver: avatarOf(notice.updated_by.id) }"
          />
          {{ notice.updated_by.display_name }} · {{ noticeDate }}发布
        </span>
      </section>

      <section class="card sec is">
        <div class="sech">
          <span class="lb">成员<span
            v-if="caps.active"
            class="num"
          >{{ members.length }}</span></span>
          <button
            v-if="caps.active"
            type="button"
            class="lk"
            @click="emit('manage')"
          >
            {{ caps.canAddMembers || caps.canRemoveMembers ? '管理' : '查看全部' }}
          </button>
        </div>
        <!-- 已退出、被移出、已解散：不再是成员，取不到成员列表 -->
        <p
          v-if="!caps.active"
          class="ip c-ink3"
        >
          不在群里时不显示成员
        </p>
        <div
          v-else
          class="mem"
        >
          <span
            v-for="m in shown"
            :key="m.user.id"
            class="mm"
            :title="m.user.display_name"
          >
            <ImFace
              :name="m.user.display_name"
              :size="36"
              :user="{ id: m.user.id, avatar_ver: avatarOf(m.user.id) }"
            />
            <span class="ell">{{ m.user.display_name }}</span>
          </span>
          <button
            v-if="rest"
            type="button"
            class="mm"
            @click="emit('manage')"
          >
            <span class="more num face">+{{ rest }}</span>
            <span>全部</span>
          </button>
        </div>
      </section>

      <slot name="files" />

      <section class="card sec is">
        <div class="sech">
          <span class="lb">群机器人</span>
          <button
            v-if="caps.isAdmin && caps.active"
            type="button"
            class="lk"
            @click="emit('pending', '群机器人')"
          >
            添加机器人
          </button>
        </div>
        <p class="ip c-ink3">
          应用接入后，它放进群里的机器人会显示在这里
        </p>
      </section>

      <section class="card sec is">
        <div class="sech">
          <span class="lb">设置</span>
        </div>
        <div class="sets">
          <div class="setr">
            <span id="lb-mute">消息免打扰</span>
            <ImSwitch
              :model-value="!!conv.muted"
              aria-labelledby="lb-mute"
              @update:model-value="emit('update:muted', $event)"
            />
          </div>
          <div class="setr">
            <span id="lb-pin">置顶会话</span>
            <ImSwitch
              :model-value="!!conv.pinned"
              aria-labelledby="lb-pin"
              @update:model-value="emit('update:pinned', $event)"
            />
          </div>
        </div>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.ibody {
  overflow-y: auto;
}
.sech .lb .num {
  margin-left: 6px;
  letter-spacing: 0;
  color: var(--ink2);
}
.ip {
  margin: 0;
  font-size: 13px;
  line-height: 22px;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
/* 说明文字不保留模板里的空白，否则第一行会缩进一格 */
.ip.c-ink3 {
  white-space: normal;
}
.by {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  line-height: 20px;
  color: var(--ink3);
}
.mem {
  display: grid;
  grid-template-columns: repeat(5, 1fr);
  row-gap: 12px;
}
.t2k .mem {
  grid-template-columns: repeat(6, 1fr);
}
.mm {
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  font-size: 12px;
  line-height: 16px;
  color: var(--ink2);
}
.mm span:last-child {
  max-width: 100%;
}
.face {
  width: 36px;
  height: 36px;
  border-radius: 25%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.sets {
  display: flex;
  flex-direction: column;
}
.setr {
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.setr + .setr {
  border-top: 1px solid var(--hl);
}
</style>
