<script setup lang="ts">
/** 从文件库选附件：能看到的空间和共享给我的文件夹里的文件，点一个加一个。 */
import { computed, onMounted, ref } from 'vue'
import { spaceTitle } from '@im/core'
import type { SpaceEntry, SpacePathItem } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import DirPicker from '../files/DirPicker.vue'
import { loadShared, loadSpaces, shared, spaces } from '../files/state'
import { meId } from '../im/session'
import { toast } from '../im/notify'
import { addLibraryFile } from './compose'

const emit = defineEmits<{ close: [] }>()

const places = computed(() => [
  ...spaces.value.map((s) => {
    const name = spaceTitle(s, meId.value)
    return { key: `s${s.id}`, name, root: name, spaceId: s.id, dirId: 0 }
  }),
  ...shared.value
    .filter((x) => x.entry.kind === 'dir')
    .map((x) => ({ key: `d${x.entry.id}`, name: `${x.entry.name}（${x.owner.display_name} 共享）`, root: '', spaceId: x.space_id, dirId: x.entry.id })),
])

const loading = ref(true)
const key = ref('')
const dirId = ref<number>()
const place = computed(() => places.value.find((p) => p.key === key.value))

onMounted(async () => {
  await Promise.all([loadSpaces(), loadShared()])
  key.value = places.value[0]?.key ?? ''
  loading.value = false
})

function pick(e: SpaceEntry, path: SpacePathItem[]): void {
  if (!e.file) return
  const source = [place.value?.root, ...path.map((p) => p.name)].filter(Boolean).join(' / ')
  const problem = addLibraryFile({ name: e.name, mime: e.file.mime, size: e.file.size ?? 0, fileId: e.file.id, source })
  if (problem) toast(problem, 'warn')
  else emit('close')
}
</script>

<template>
  <ImDialog
    title="从文件库选择"
    confirm-text="完成"
    @cancel="emit('close')"
    @confirm="emit('close')"
  >
    <template v-if="place">
      <span class="sel">
        <select
          v-model="key"
          class="ipt"
          aria-label="空间"
        >
          <option
            v-for="p in places"
            :key="p.key"
            :value="p.key"
          >{{ p.name }}</option>
        </select>
        <ImIcon
          name="chevron-down"
          :size="16"
        />
      </span>
      <DirPicker
        v-model="dirId"
        :space-id="place.spaceId"
        :start="place.dirId"
        :root="place.root"
        files
        @pick="pick"
      />
    </template>
    <p
      v-else
      class="help"
      role="status"
    >
      {{ loading ? '正在读取…' : '没有可以选的空间' }}
    </p>
    <span class="help">点文件名添加。公告附件另存一份，文件库里的文件以后修改或删除不影响公告</span>
  </ImDialog>
</template>
