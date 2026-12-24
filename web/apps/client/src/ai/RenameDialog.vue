<script setup lang="ts">
/** 重命名 AI 对话：1 到 30 个字。 */
import { computed, nextTick, onMounted, ref } from 'vue'
import type { StoredConversation } from '@im/core'
import ImDialog from '../components/ImDialog.vue'
import { TITLE_MAX, renameChat, titleProblem } from './chats'

const props = defineProps<{ conv: StoredConversation }>()
const emit = defineEmits<{ close: [] }>()

const old = props.conv.title ?? ''
const title = ref(old)
const refused = ref<string>()
const busy = ref(false)
const input = ref<HTMLInputElement>()
const problem = computed(() => refused.value ?? (title.value ? titleProblem(title.value) : undefined))
const ready = computed(() => !titleProblem(title.value) && title.value.trim() !== old)

onMounted(() => void nextTick(() => input.value?.select()))

async function submit(): Promise<void> {
  if (!ready.value || busy.value) return
  busy.value = true
  refused.value = await renameChat(props.conv.id, title.value)
  busy.value = false
  if (!refused.value) emit('close')
}
</script>

<template>
  <ImDialog
    title="重命名"
    confirm-text="保存"
    size="sm"
    :disabled="!ready"
    :busy="busy"
    @confirm="submit"
    @cancel="emit('close')"
  >
    <div class="fld">
      <label
        class="flb"
        for="ai-title"
      >对话名称</label>
      <input
        id="ai-title"
        ref="input"
        v-model="title"
        class="ipt"
        :class="{ 'is-err': problem }"
        autocomplete="off"
        :aria-invalid="!!problem"
        aria-describedby="ai-title-help"
        @input="refused = undefined"
        @keydown.enter.prevent="submit"
      >
      <span
        id="ai-title-help"
        class="help"
        :class="{ errt: problem }"
        :role="problem ? 'alert' : undefined"
      >{{ problem ?? `最多 ${TITLE_MAX} 个字` }}</span>
    </div>
  </ImDialog>
</template>
