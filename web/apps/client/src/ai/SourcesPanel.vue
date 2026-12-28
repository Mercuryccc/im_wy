<script setup lang="ts">
/** AI 助手页右侧的“本次回答的出处”（原型 AI 的 .srcs）：文件名、空间、页码、片段，打开预览时照常校验权限。 */
import { onMounted, ref, watch } from 'vue'
import { fileBadge } from '@im/core'
import type { AISource } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import { spaceName, spaces } from '../files/space-names'
import { loadSpaces } from '../files/state'

const props = defineProps<{
  sources: AISource[]
  /** 正在看哪个出处；没有选时是 0。 */
  current: number
}>()
const emit = defineEmits<{ open: [source: AISource]; close: [] }>()

const body = ref<HTMLElement>()
const show = () => body.value?.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest' })
onMounted(show)
// 本人的个人空间写“我的文件”，要知道是哪一个
onMounted(() => !spaces.value.length && void loadSpaces())
const nameOf = (s: AISource) => spaceName(s.space_id, s.space_name)
watch(() => props.current, show, { flush: 'post' })
</script>

<template>
  <aside
    class="info srcs"
    aria-label="本次回答的出处"
  >
    <div class="inh">
      <h2>本次回答的出处<small class="num">{{ sources.length }}</small></h2>
      <button
        type="button"
        class="ib"
        aria-label="收起出处"
        title="收起出处"
        @click="emit('close')"
      >
        <ImIcon
          name="collapse"
          :size="20"
        />
      </button>
    </div>
    <div
      ref="body"
      class="ibody"
    >
      <section
        v-for="s in sources"
        :key="s.no"
        class="card sec src"
        :aria-current="s.no === current ? 'true' : undefined"
        :aria-label="`出处 ${s.no}`"
      >
        <div class="srh">
          <span class="cno num">{{ s.no }}</span>
          <span
            class="ft"
            :class="fileBadge(s.file_name).cls || 'oth'"
            aria-hidden="true"
          >{{ fileBadge(s.file_name).label }}</span>
          <span class="srn">
            <b
              class="ell"
              :title="s.file_name"
            >{{ s.file_name }}</b>
            <small
              class="ell num"
              :title="nameOf(s)"
            >{{ nameOf(s) }}{{ s.page ? ` · 第 ${s.page} 页` : '' }}</small>
          </span>
        </div>
        <p class="exc">
          {{ s.snippet }}
        </p>
        <button
          type="button"
          class="lnk"
          @click="emit('open', s)"
        >
          打开预览<ImIcon
            name="chevron-right"
            :size="14"
          />
        </button>
      </section>
      <div class="note">
        <ImIcon
          name="shield-check"
          :size="16"
        />
        <span>只检索你有权限查看的文件；打开出处时会再次校验权限。文件库里找不到依据时，AI 会直接说明，不会编造。</span>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.inh h2 {
  display: flex;
  align-items: baseline;
  gap: 8px;
}
.inh small {
  font-size: 12px;
  line-height: 18px;
  font-weight: 400;
  color: var(--ink3);
}
.ibody {
  overflow-y: auto;
}
.src {
  flex: none;
  gap: 10px;
  padding-top: 14px;
}
.src[aria-current] {
  border-color: var(--link);
  box-shadow: 0 0 0 1px var(--link), var(--sel-sh);
}
.srh {
  display: flex;
  align-items: center;
  gap: 10px;
}
.srh .cno {
  flex: none;
}
.srn {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.srn b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
}
.srn small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.exc {
  margin: 0;
  padding: 0 0 0 10px;
  border-left: 2px solid var(--qt-ln);
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
  overflow-wrap: anywhere;
}
.lnk {
  position: relative;
  align-self: flex-start;
  padding: 0;
  border: 0;
  background: none;
  display: inline-flex;
  align-items: center;
  gap: 2px;
  font: inherit;
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--link);
}
.lnk::after {
  content: '';
  position: absolute;
  inset: -4px;
}
.note {
  flex: none;
  margin-top: 4px;
}
.note span {
  color: var(--ink2);
}
</style>
