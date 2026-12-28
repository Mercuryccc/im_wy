<script setup lang="ts">
/** 移动到同一个空间的另一个文件夹。被共享的人只能在共享的文件夹里移动。 */
import { ref } from 'vue'
import { plainName, spaceTitle } from '@im/core'
import type { SpaceEntry } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import { meId } from '../im/session'
import DirPicker from './DirPicker.vue'
import { move } from './actions'
import { listing, route, spaces } from './state'

const props = defineProps<{ entry: SpaceEntry }>()
const emit = defineEmits<{ close: [] }>()

const start = props.entry.parent_id
const space = spaces.value.find((s) => s.id === props.entry.space_id)
// 从正在看的目录开始时，它的路径已经有了
const startPath = route.value.at === 'dir' && route.value.dirId === start ? listing.value.path : undefined
const dirId = ref<number>()
const busy = ref(false)
const problem = ref('')

async function submit(): Promise<void> {
  if (dirId.value === undefined) return
  busy.value = true
  problem.value = (await move(props.entry, dirId.value))?.problem ?? ''
  busy.value = false
}
</script>

<template>
  <ImDialog
    :title="`移动“${plainName(entry.name)}”`"
    confirm-text="移到这里"
    :disabled="dirId === undefined || dirId === start"
    :busy="busy"
    @cancel="emit('close')"
    @confirm="submit"
  >
    <DirPicker
      v-model="dirId"
      :space-id="entry.space_id"
      :start="start"
      :start-path="startPath"
      :root="space ? spaceTitle(space, meId) : ''"
      :self="entry.id"
    />
    <span
      v-if="problem"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
    <span
      v-else-if="dirId === start"
      class="help"
    >它现在就在这个文件夹里，请选别的文件夹</span>
  </ImDialog>
</template>
