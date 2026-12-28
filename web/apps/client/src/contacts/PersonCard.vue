<script setup lang="ts">
/**
 * 小资料卡：点群信息栏的成员、群设置的成员行、消息里别人的头像弹出。
 * 姓名、职务和部门、在线状态、个性签名、按规则可见的联系方式，以及“发消息”。
 * 只有姓名的人（limited）、停用的人没有“发消息”；看不到的人只写原因。
 */
import { computed, nextTick, onUnmounted, ref, shallowRef, watch } from 'vue'
import { ApiError } from '@im/core'
import type { OrgContact } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import { usePresence } from '../im/presence'
import { activeConvId, avatarOf, book, bookTick, meId, openDirect, view } from '../im/session'
import { card } from './card'
import { deptNames, field, signatureOf, statusText, statusTone, titleOf } from './person'

const person = shallowRef<OrgContact>()
const problem = ref('')
const pop = ref<InstanceType<typeof ImPop>>()

/** 先用通讯录里的，再取最新的；看不到了就不留旧资料。 */
async function load(): Promise<void> {
  const target = card.value
  if (!target) return
  person.value = book.user(target.id)
  problem.value = ''
  try {
    const fresh = await im.org.user(target.id)
    if (card.value === target) person.value = fresh
  } catch (e) {
    if (card.value !== target) return
    if (e instanceof ApiError && e.code === 'not_found') {
      person.value = undefined
      problem.value = '现在看不到这个人的资料'
    } else if (!person.value) problem.value = '资料没有取到，请稍后再试'
  }
  await nextTick()
  pop.value?.position() // 内容变高后可能超出窗口
}

watch(card, load, { immediate: true })
watch(bookTick, load) // 开着时通讯录同步了：不公开的字段、停用跟着变
watch([view, activeConvId], () => (card.value = undefined))
onUnmounted(() => (card.value = undefined))
usePresence(() => (person.value && !person.value.limited ? [person.value.id] : []))

const name = computed(() => person.value?.display_name ?? card.value?.name ?? '')
const signature = computed(() => (person.value ? signatureOf(person.value) : ''))
const canMessage = computed(() => !!person.value && !person.value.limited && !person.value.disabled && person.value.id !== meId.value)

/** 收起后焦点回到点的地方。 */
function close(): void {
  card.value?.anchor.focus({ preventScroll: true })
  card.value = undefined
}

function message(): void {
  const id = card.value?.id
  card.value = undefined
  if (id) void openDirect(id)
}
</script>

<template>
  <ImPop
    ref="pop"
    :open="!!card"
    :anchor="card?.anchor"
    placement="bottom-start"
    label="成员资料"
    focus-on-open
    @close="close"
  >
    <div
      v-if="card"
      class="pcd"
    >
      <div class="pch">
        <ImFace
          :name="name"
          :size="44"
          :user="{ id: card.id, avatar_ver: avatarOf(card.id) }"
        />
        <div class="pcn">
          <b>{{ name }}</b>
          <template v-if="person && !person.limited">
            <span class="pcs">{{ [titleOf(person), deptNames(person)].filter(Boolean).join(' · ') || '—' }}</span>
            <span
              class="stx"
              :class="statusTone(person)"
            ><i />{{ statusText(person) }}</span>
          </template>
        </div>
      </div>
      <p
        v-if="signature"
        class="sig"
      >
        {{ signature }}
      </p>
      <p
        v-if="problem || person?.limited"
        class="pcx"
      >
        {{ problem || '不在你的通讯录可见范围内，只显示姓名' }}
      </p>
      <dl
        v-else-if="person"
        class="pck"
      >
        <dt>分机</dt>
        <dd class="num">
          {{ field(person, 'extension') }}
        </dd>
        <dt>手机</dt>
        <dd class="num">
          {{ field(person, 'phone') }}
        </dd>
        <dt>办公室</dt>
        <dd>{{ field(person, 'office') }}</dd>
      </dl>
      <button
        v-if="canMessage"
        type="button"
        class="btn btn-p"
        @click="message"
      >
        <ImIcon
          name="chat"
          :size="16"
        />
        发消息
      </button>
    </div>
  </ImPop>
</template>

<style scoped>
.pcd {
  width: 288px;
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.pch {
  display: flex;
  gap: 12px;
}
.pcn {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  justify-content: center;
}
.pcn b {
  font-size: 15px;
  line-height: 22px;
  overflow-wrap: anywhere;
}
.pcs,
.pcn .stx {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.pcn .stx {
  gap: 6px;
}
.pcn .stx i {
  width: 6px;
  height: 6px;
}
.sig,
.pcx {
  margin: 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
  overflow-wrap: anywhere;
}
.pcx {
  color: var(--ink3);
}
.pck {
  margin: 0;
  display: grid;
  grid-template-columns: 48px minmax(0, 1fr);
  gap: 6px 12px;
  font-size: 13px;
  line-height: 20px;
}
.pck dt {
  color: var(--ink3);
}
.pck dd {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
</style>
