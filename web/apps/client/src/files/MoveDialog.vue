<script setup lang="ts">
/** 移动到同一个空间的另一个文件夹：一级一级点进去选。被共享的人只能在共享的文件夹里移动。 */
import { computed, onMounted, ref } from 'vue'
import { spaceErrorText, spaceTitle } from '@im/core'
import type { SpaceEntry, SpacePathItem } from '@im/protocol'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import { meId } from '../im/session'
import { move } from './actions'
import { listing, route, spaces } from './state'

const props = defineProps<{ entry: SpaceEntry }>()
const emit = defineEmits<{ close: [] }>()

const space = spaces.value.find((s) => s.id === props.entry.space_id)
const rootName = space ? spaceTitle(space, meId.value) : ''
const dirId = ref(props.entry.parent_id)
const path = ref<SpacePathItem[]>([])
const dirs = ref<SpaceEntry[]>([])
const loading = ref(false)
const busy = ref(false)
const problem = ref('')
let token = 0

/** 在共享的文件夹里时，最上面一级是共享的文件夹本身。 */
const levels = computed(() => (space ? [{ id: 0, name: rootName }, ...path.value] : path.value))

async function open(id: number): Promise<void> {
  const mine = ++token
  loading.value = true
  problem.value = ''
  try {
    const found: SpaceEntry[] = []
    let cursor: string | undefined
    let res
    // 文件夹排在文件前面：翻到出现文件或没有更多为止
    do {
      res = await im.spaces.entries(props.entry.space_id, { parent_id: id, sort: 'name', limit: 200, cursor })
      if (mine !== token) return
      found.push(...res.items.filter((e) => e.kind === 'dir'))
      cursor = res.next_cursor || undefined
    } while (cursor && res.items.every((e) => e.kind === 'dir'))
    dirId.value = id
    path.value = res.path
    dirs.value = found
  } catch (e) {
    if (mine === token) problem.value = spaceErrorText(e, '文件夹没有取到')
  } finally {
    if (mine === token) loading.value = false
  }
}

async function submit(): Promise<void> {
  busy.value = true
  problem.value = (await move(props.entry, dirId.value))?.problem ?? ''
  busy.value = false
}

onMounted(() => {
  // 从正在看的目录开始；它的路径已经有了，先显示
  if (route.value.at === 'dir' && route.value.dirId === dirId.value) path.value = listing.value.path
  void open(dirId.value)
})
</script>

<template>
  <ImDialog
    :title="`移动“${entry.name}”`"
    confirm-text="移到这里"
    :disabled="loading || dirId === entry.parent_id"
    :busy="busy"
    @cancel="emit('close')"
    @confirm="submit"
  >
    <nav
      class="crumb mvc"
      aria-label="目标文件夹"
    >
      <template
        v-for="(item, i) in levels"
        :key="item.id"
      >
        <ImIcon
          v-if="i"
          name="chevron-right"
          :size="14"
        />
        <span
          v-if="i === levels.length - 1"
          aria-current="location"
        >{{ item.name }}</span>
        <button
          v-else
          type="button"
          class="cb"
          @click="open(item.id)"
        >
          {{ item.name }}
        </button>
      </template>
    </nav>
    <div class="mvl">
      <button
        v-for="d in dirs"
        :key="d.id"
        type="button"
        class="mvr"
        :disabled="d.id === entry.id"
        @click="open(d.id)"
      >
        <ImIcon
          name="folder"
          :size="18"
        /><span class="ell">{{ d.name }}</span>
        <small v-if="d.id === entry.id">就是它自己</small>
        <ImIcon
          v-else
          name="chevron-right"
          :size="16"
        />
      </button>
      <p
        v-if="!dirs.length"
        class="none"
      >
        {{ loading ? '正在读取…' : '这里没有下一级文件夹' }}
      </p>
    </div>
    <span
      v-if="problem"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
    <span
      v-else-if="dirId === entry.parent_id"
      class="help"
    >它现在就在这个文件夹里，请选别的文件夹</span>
  </ImDialog>
</template>

<style scoped>
.mvc {
  flex-wrap: wrap;
  white-space: normal;
}
.cb {
  padding: 0;
  border: 0;
  background: none;
  color: var(--ink3);
}
.cb:hover {
  color: var(--link);
}
.mvl {
  height: 280px;
  overflow-y: auto;
  border: 1px solid var(--hl);
  border-radius: var(--r-ctl);
  padding: 4px;
  display: flex;
  flex-direction: column;
}
.mvr {
  flex: none;
  height: 40px;
  padding: 0 12px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  color: var(--ink);
  text-align: left;
}
.mvr:not(:disabled):hover {
  background: var(--hv);
}
.mvr:disabled {
  color: var(--ink4);
  cursor: default;
}
.mvr svg {
  color: var(--ink3);
}
.mvr .ell {
  flex: 1;
}
.none {
  margin: auto;
  font-size: 13px;
  color: var(--ink3);
}
</style>
