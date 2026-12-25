<script setup lang="ts">
/**
 * 已读名单（原型 ChatActions 的 .rdp）：已读 / 未读两段；已读是 4 列头像格，
 * 未读带在线状态，可以“单独提醒未读的人”，勾了几个就只提醒这几个（convs.md：3 天内的消息、30 分钟一次）。
 */
import { computed, ref } from 'vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSeg from '../components/ImSeg.vue'
import { presenceOf, presenceText, usePresence } from '../im/presence'

const props = defineProps<{
  read: number[]
  unread: number[]
  nameOf: (id: number) => string | undefined
  avatarOf: (userId: number) => number | undefined
  /** 这条消息发出去超过 3 天就不能再提醒。 */
  canRemind: boolean
}>()

const emit = defineEmits<{ remind: [userIds?: number[]]; close: [] }>()

const tab = ref<'read' | 'unread'>(props.unread.length ? 'unread' : 'read')

const options = computed(() => [
  { value: 'read', label: '已读', count: props.read.length },
  { value: 'unread', label: '未读', count: props.unread.length },
])

const chosen = ref<number[]>([])
/** 勾选的人；名单开着时读过了的不再算，都读过了就回到“提醒全部未读的人”，由用户再点。 */
const picked = computed(() => props.unread.filter((id) => chosen.value.includes(id)))

usePresence(() => props.unread)

/** 未读的人的状态文字（设计规范的 .tx-*）。 */
function toneClass(id: number): string {
  switch (presenceOf(id)?.status) {
    case 'online':
      return 'tx-ok'
    case 'away':
      return 'tx-warn'
    case 'busy':
      return 'tx-bad'
    default:
      return ''
  }
}
</script>

<template>
  <div
    class="rdp"
    role="dialog"
    aria-label="已读名单"
  >
    <ImSeg
      v-model="tab"
      class="rdt"
      :options="options"
      aria-label="已读 / 未读"
    />
    <div
      v-if="tab === 'read'"
      class="rgrid"
      role="tabpanel"
      :aria-label="`已读 ${read.length} 人`"
    >
      <span
        v-for="id in read"
        :key="id"
        class="rp"
      >
        <ImFace
          :name="nameOf(id) ?? '某同事'"
          :size="24"
          :user="{ id, avatar_ver: avatarOf(id) }"
        />
        <span class="ell">{{ nameOf(id) ?? '某同事' }}</span>
      </span>
      <span
        v-if="!read.length"
        class="rp"
      >还没有人读过</span>
    </div>
    <div
      v-else
      class="ul"
      role="tabpanel"
      :aria-label="`未读 ${unread.length} 人`"
    >
      <label
        v-for="id in unread"
        :key="id"
        class="ck ur"
      >
        <input
          v-model="chosen"
          type="checkbox"
          :value="id"
          :disabled="!canRemind"
        ><i />
        <ImFace
          :name="nameOf(id) ?? '某同事'"
          :size="28"
          :user="{ id, avatar_ver: avatarOf(id) }"
        />
        <span>{{ nameOf(id) ?? '某同事' }}</span>
        <small :class="toneClass(id)">{{ presenceText(id) }}</small>
      </label>
      <span
        v-if="!unread.length"
        class="ur"
      >所有人都已读</span>
    </div>
    <p
      v-if="tab === 'read'"
      class="rnote"
    >
      按成员顺序排列 · 应读 {{ read.length + unread.length }} 人
    </p>
    <template v-else>
      <button
        type="button"
        class="btn btn-sm rmd"
        :disabled="!unread.length || !canRemind"
        :title="canRemind ? undefined : '发出超过 3 天的消息不能再提醒'"
        @click="picked.length ? emit('remind', picked) : emit('remind')"
      >
        <ImIcon
          name="remind"
          :size="14"
        />
        {{ picked.length ? `提醒选中的 ${picked.length} 人` : '单独提醒未读的人' }}
      </button>
      <p class="rnote">
        30 分钟内同一条消息只提醒一次
      </p>
    </template>
  </div>
</template>

<style scoped>
.rdp {
  width: 368px;
  max-width: calc(100vw - 16px);
  padding: 12px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.rdt {
  display: grid;
  grid-template-columns: 1fr 1fr;
}
.rdt > :deep(button) {
  justify-content: center;
}
.rgrid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
  max-height: 300px;
  overflow-y: auto;
}
.rp {
  min-width: 0;
  height: 28px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.rnote {
  margin: 0;
  padding-top: 12px;
  border-top: 1px solid var(--hl);
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ul {
  display: flex;
  flex-direction: column;
  max-height: 300px;
  overflow-y: auto;
}
.ur {
  height: 44px;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
/* 不能再提醒时名单照样要看得清 */
.ur:has(input:disabled) {
  color: var(--ink);
  cursor: default;
}
.ur + .ur {
  border-top: 1px solid var(--hl);
}
.ur small {
  margin-left: auto;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rmd {
  align-self: flex-start;
}
</style>
