<script setup lang="ts">
/** 存入文件库：选一个空间，再选文件夹。 */
import { computed, onMounted, ref, watch } from 'vue'
import { plainName, type StoredConversation } from '@im/core'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import DirPicker from './DirPicker.vue'
import { defaultTarget, saveTargets, saveToSpace } from './save'
import { loadShared, loadSpaces } from './state'

const props = defineProps<{ file: { id: number; name: string }; conv: StoredConversation }>()
const emit = defineEmits<{ close: [] }>()

const loading = ref(true)
const key = ref('')
const dirId = ref<number>()
const busy = ref(false)
const problem = ref('')
const suggested = ref('')

const target = computed(() => saveTargets.value.find((t) => t.key === key.value))

watch([key, dirId], () => {
  problem.value = ''
  suggested.value = ''
})

onMounted(async () => {
  await Promise.all([loadSpaces(), loadShared()])
  key.value = defaultTarget(saveTargets.value, props.conv.id, props.conv.dept_id)?.key ?? ''
  loading.value = false
})

async function submit(): Promise<void> {
  if (!target.value || dirId.value === undefined) return
  busy.value = true
  const res = await saveToSpace(target.value, dirId.value, props.file.id, suggested.value || undefined)
  busy.value = false
  if (!res) return emit('close')
  problem.value = res.problem
  suggested.value = res.suggested ?? ''
}
</script>

<template>
  <ImDialog
    title="存入文件库"
    :confirm-text="suggested ? '换名存入' : '存到这里'"
    :disabled="!target || dirId === undefined"
    :busy="busy"
    @cancel="emit('close')"
    @confirm="submit"
  >
    <p class="fn">
      {{ plainName(file.name ?? '') }}
    </p>
    <template v-if="target">
      <span class="sel">
        <select
          v-model="key"
          class="ipt"
          aria-label="空间"
        >
          <option
            v-for="t in saveTargets"
            :key="t.key"
            :value="t.key"
          >{{ t.name }}</option>
        </select>
        <ImIcon
          name="chevron-down"
          :size="16"
        />
      </span>
      <DirPicker
        v-model="dirId"
        :space-id="target.spaceId"
        :start="target.dirId"
        :root="target.root"
      />
    </template>
    <p
      v-else
      class="help"
      role="status"
    >
      {{ loading ? '正在读取…' : '没有可以存入的空间' }}
    </p>
    <span
      v-if="problem"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
    <span
      v-else-if="target"
      class="help"
    >文件夹里有同名文件时，这个文件成为它的新版本</span>
  </ImDialog>
</template>

<style scoped>
.fn {
  margin: 0;
  font-weight: 500;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.sel select {
  width: 100%;
}
.help {
  margin: 0;
}
</style>
