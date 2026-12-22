<script setup lang="ts">
/** 选一个文件夹：一级一级点进去。在共享的文件夹里时，最上面一级是共享的文件夹本身。 */
import { computed, ref, watch } from 'vue'
import { spaceErrorText } from '@im/core'
import type { SpaceEntry, SpacePathItem } from '@im/protocol'
import { im } from '../client'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{
  spaceId: number
  /** 从哪个文件夹开始；0 为空间根目录。 */
  start: number
  /** 空间的名称；在共享的文件夹里时为空字符串。 */
  root: string
  /** 开始时已经知道的路径，先显示出来。 */
  startPath?: SpacePathItem[]
  /** 不能进去的文件夹：正在移动的那一个。 */
  self?: number
}>()
/** 选中的文件夹；正在读取或没有取到时是 undefined。 */
const model = defineModel<number | undefined>()

const path = ref<SpacePathItem[]>([])
const dirs = ref<SpaceEntry[]>([])
const loading = ref(false)
const problem = ref('')
let token = 0

const levels = computed(() => (props.root ? [{ id: 0, name: props.root }, ...path.value] : path.value))

async function open(id: number): Promise<void> {
  const mine = ++token
  loading.value = true
  problem.value = ''
  model.value = undefined
  try {
    const found: SpaceEntry[] = []
    let cursor: string | undefined
    let res
    // 文件夹排在文件前面：翻到出现文件或没有更多为止
    do {
      res = await im.spaces.entries(props.spaceId, { parent_id: id, sort: 'name', limit: 200, cursor })
      if (mine !== token) return
      found.push(...res.items.filter((e) => e.kind === 'dir'))
      cursor = res.next_cursor || undefined
    } while (cursor && res.items.every((e) => e.kind === 'dir'))
    path.value = res.path
    dirs.value = found
    model.value = id
  } catch (e) {
    if (mine === token) problem.value = spaceErrorText(e, '文件夹没有取到')
  } finally {
    if (mine === token) loading.value = false
  }
}

watch(
  () => [props.spaceId, props.start],
  () => {
    path.value = props.startPath ?? []
    dirs.value = []
    void open(props.start)
  },
  { immediate: true },
)
</script>

<template>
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
      :disabled="d.id === self"
      @click="open(d.id)"
    >
      <ImIcon
        name="folder"
        :size="18"
      /><span class="ell">{{ d.name }}</span>
      <small v-if="d.id === self">就是它自己</small>
      <ImIcon
        v-else
        name="chevron-right"
        :size="16"
      />
    </button>
    <p
      v-if="!dirs.length"
      class="none"
      :role="problem ? 'alert' : undefined"
    >
      {{ loading ? '正在读取…' : problem || '这里没有下一级文件夹' }}
    </p>
  </div>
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
