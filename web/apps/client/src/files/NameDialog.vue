<script setup lang="ts">
/** 新建文件夹、重命名：边输边检查名称，同名时给出服务端建议的名称。 */
import { computed, nextTick, onMounted, ref } from 'vue'
import { plainName, SPACE_NAME_MAX, spaceNameProblem, stemLength } from '@im/core'
import type { SpaceEntry } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import { mkdir, rename, type Refusal } from './actions'

const props = defineProps<{ target: { kind: 'mkdir'; spaceId: number; parentId: number } | { kind: 'rename'; entry: SpaceEntry } }>()
const emit = defineEmits<{ close: [] }>()

const old = props.target.kind === 'mkdir' ? '' : props.target.entry.name
const name = ref(plainName(old))
const busy = ref(false)
const refusal = ref<Refusal>()
const input = ref<HTMLInputElement>()

const problem = computed(() => refusal.value?.problem ?? (name.value ? spaceNameProblem(name.value) : undefined))
const ready = computed(() => !spaceNameProblem(name.value) && name.value.trim() !== old)

onMounted(() => {
  // 在弹窗把焦点给第一个控件之后：重命名文件时只选中扩展名之前的部分
  void nextTick(() => {
    input.value?.focus()
    if (props.target.kind !== 'mkdir') input.value?.setSelectionRange(0, stemLength({ ...props.target.entry, name: name.value }))
  })
})

async function submit(): Promise<void> {
  if (!ready.value || busy.value) return
  busy.value = true
  const text = plainName(name.value).trim()
  const { target } = props
  refusal.value = target.kind === 'mkdir' ? await mkdir(target.spaceId, target.parentId, text) : await rename(target.entry, text)
  busy.value = false
}

function onInput(): void {
  refusal.value = undefined
}

function useSuggested(): void {
  name.value = refusal.value?.suggested ?? name.value
  refusal.value = undefined
  input.value?.focus()
}
</script>

<template>
  <ImDialog
    :title="target.kind === 'mkdir' ? '新建文件夹' : '重命名'"
    :confirm-text="target.kind === 'mkdir' ? '新建' : '保存'"
    size="sm"
    :disabled="!ready"
    :busy="busy"
    @cancel="emit('close')"
    @confirm="submit"
  >
    <div class="fld">
      <label
        class="flb"
        for="files-name"
      >名称</label>
      <input
        id="files-name"
        ref="input"
        v-model="name"
        class="ipt"
        :class="{ 'is-err': problem }"
        autocomplete="off"
        :aria-invalid="!!problem"
        aria-describedby="files-name-help"
        @input="onInput"
        @keydown.enter.prevent="submit"
      >
      <span
        id="files-name-help"
        class="help"
        :class="{ errt: problem }"
        :role="problem ? 'alert' : undefined"
      >{{ problem ?? `最多 ${SPACE_NAME_MAX} 个字` }}
        <button
          v-if="refusal?.suggested"
          type="button"
          class="btn btn-t btn-sm"
          @click="useSuggested"
        >改用“{{ refusal.suggested }}”</button>
      </span>
    </div>
  </ImDialog>
</template>
