<script setup lang="ts">
/** 问文件库的检索范围（原型 AI 输入区的“检索范围”）：默认是全部有权限的空间，可以只选几个。 */
import { computed, ref, useTemplateRef, watch } from 'vue'
import { spaceTitle } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'
import { loadSpaces, spaces, spacesStatus } from '../files/state'
import { meId } from '../im/session'
import { NO_SPACE_LEFT } from './range'

const props = defineProps<{
  /** 有权限的空间数；还不知道时没有。 */
  total?: number
}>()
const picked = defineModel<number[]>({ required: true })

const open = ref(false)
/** 空间列表是新取的，不认识的就是没有权限了。 */
const fresh = ref(false)
const known = (ids: number[]) => ids.filter((id) => spaces.value.some((s) => s.id === id))
/** 指定的都没有权限了：留着原来的，让人重选，不悄悄变成全部。 */
const lost = computed(() => fresh.value && !!picked.value.length && !known(picked.value).length)
const label = computed(() => {
  if (lost.value) return '原来的已没有权限，请重选'
  if (!picked.value.length) return `全部有权限的空间${props.total ? `（${props.total} 个）` : ''}`
  const only = picked.value.length === 1 && spaces.value.find((s) => s.id === picked.value[0])
  return only ? spaceTitle(only, meId.value) : `指定的 ${picked.value.length} 个空间`
})

// 打开菜单时取一次；以前指定过的要知道名字，已经没有权限的去掉
async function load(): Promise<void> {
  fresh.value = false
  fresh.value = await loadSpaces()
}
watch(open, (on) => on && void load())
watch(picked, (ids) => known(ids).length < ids.length && void load(), { immediate: true })
watch([spaces, fresh], () => {
  const left = known(picked.value)
  if (fresh.value && left.length && left.length < picked.value.length) picked.value = left
})

// 取到以后菜单变高，要重新摆位置，不然底下伸出窗口、盖住按钮
const pop = useTemplateRef('pop')
watch([spaces, spacesStatus, lost], () => pop.value?.position(), { flush: 'post' })

function toggle(id: number): void {
  picked.value = picked.value.includes(id) ? picked.value.filter((x) => x !== id) : [...known(picked.value), id]
}
</script>

<template>
  <ImPop
    ref="pop"
    :open="open"
    placement="top-start"
    role="menu"
    label="检索范围"
    focus-on-open
    @close="open = false"
  >
    <template #trigger>
      <button
        type="button"
        class="chip"
        aria-haspopup="menu"
        :aria-expanded="open"
        @click="open = !open"
      >
        <ImIcon
          name="folder"
          :size="16"
        /><span class="ell"><b>检索范围：</b>{{ label }}</span><ImIcon
          name="chevron-down"
          :size="16"
        />
      </button>
    </template>
    <div class="menu rmenu">
      <span class="lb mh">检索范围</span>
      <p
        v-if="lost"
        class="mf"
        role="status"
      >
        {{ NO_SPACE_LEFT }}
      </p>
      <button
        type="button"
        role="menuitemradio"
        :aria-checked="!picked.length"
        @click="picked = []"
      >
        <span class="ell nm">全部有权限的空间</span><ImIcon
          v-if="!picked.length"
          name="check"
          :size="16"
        />
      </button>
      <hr>
      <p
        v-if="spacesStatus !== 'ready'"
        class="mf"
        role="status"
      >
        {{ spacesStatus === 'loading' ? '正在取空间…' : '空间没有取到，请重新打开再试' }}
      </p>
      <button
        v-for="s in spaces"
        :key="s.id"
        type="button"
        role="menuitemcheckbox"
        :aria-checked="picked.includes(s.id)"
        @click="toggle(s.id)"
      >
        <span
          class="ell nm"
          :title="spaceTitle(s, meId)"
        >{{ spaceTitle(s, meId) }}</span><ImIcon
          v-if="picked.includes(s.id)"
          name="check"
          :size="16"
        />
      </button>
      <hr>
      <p class="mf">
        别人共享给你的文件夹不在检索范围里。
      </p>
    </div>
  </ImPop>
</template>

<style scoped>
.chip {
  max-width: 300px;
}
.chip svg:last-child {
  color: var(--ink3);
}
.chip[aria-expanded='true'] {
  border-color: var(--am-btn);
  background: var(--am-bg);
}
.rmenu {
  width: 300px;
  max-height: 60vh;
  overflow-y: auto;
}
.mh {
  padding: 8px 12px 4px;
}
.rmenu > button {
  flex: none;
}
.nm {
  flex: 1;
  text-align: left;
}
.rmenu > button > svg {
  color: var(--link);
}
.mf {
  margin: 0;
  padding: 4px 12px 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
