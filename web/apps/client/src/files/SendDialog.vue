<script setup lang="ts">
/** 发到会话：从最近的会话里选一个。 */
import { computed, ref } from 'vue'
import { conversationTitle, formatFileSize, plainName, type StoredConversation } from '@im/core'
import type { FileRef } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { avatarOf } from '../im/session'
import { sendTargets, sendToConv } from './actions'

const props = defineProps<{ file: FileRef }>()
const emit = defineEmits<{ close: [] }>()

const keyword = ref('')
const picked = ref<StoredConversation>()

const list = computed(() => {
  const k = keyword.value.trim().toLowerCase()
  return k ? sendTargets.value.filter((c) => conversationTitle(c).toLowerCase().includes(k)) : sendTargets.value
})

function send(): void {
  if (!picked.value) return
  emit('close')
  void sendToConv(props.file, picked.value)
}
</script>

<template>
  <ImDialog
    title="发到会话"
    confirm-text="发送"
    :disabled="!picked"
    @cancel="emit('close')"
    @confirm="send"
  >
    <label class="ipt ipw">
      <ImIcon
        name="search"
        :size="16"
      />
      <input
        v-model="keyword"
        type="search"
        placeholder="搜索会话"
        aria-label="搜索会话"
      >
    </label>
    <div
      class="cs"
      role="radiogroup"
      aria-label="会话"
    >
      <label
        v-for="c in list"
        :key="c.id"
        class="ro cr"
      >
        <ImFace
          :name="conversationTitle(c)"
          :size="32"
          :shape="c.type === 'self' ? 'file' : c.type === 'group' ? 'square' : 'person'"
          :user="c.peer_user ? { id: c.peer_user.id, avatar_ver: avatarOf(c.peer_user.id) } : undefined"
          aria-hidden="true"
        />
        <span class="ell crn">{{ conversationTitle(c) }}</span>
        <input
          type="radio"
          name="send-to"
          :checked="picked?.id === c.id"
          @change="picked = c"
        ><i />
      </label>
      <p
        v-if="!list.length"
        class="none"
      >
        没有找到会话
      </p>
    </div>
    <p class="help ell">
      {{ plainName(props.file.name ?? '') }} · {{ formatFileSize(props.file.size ?? 0) || '0 B' }}
    </p>
  </ImDialog>
</template>

<style scoped>
.cs {
  height: 320px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cr {
  flex: none;
  height: 48px;
  padding: 0 12px;
  border-radius: var(--r-ctl);
  gap: 12px;
}
.cr:hover {
  background: var(--hv);
}
.crn {
  flex: 1;
  min-width: 0;
}
.none {
  margin: auto;
  font-size: 13px;
  color: var(--ink3);
}
.help {
  margin: 0;
}
</style>
