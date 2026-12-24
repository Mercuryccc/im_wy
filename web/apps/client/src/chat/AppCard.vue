<script setup lang="ts">
/**
 * 应用、机器人发的卡片和链接（原型 AppMessages 的 .card.apc）：标题和状态、字段、底部“来自 …”和最多 3 个链接按钮。
 * 链接消息原型没有画（待确认）：同样的外框，标题、描述和右边的配图。
 */
import { computed, watchEffect } from 'vue'
import type { AppView } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage } from '../im/images'

const props = defineProps<{
  view: Exclude<AppView, { kind: 'markdown' }>
  /** 底部“来自 …”：应用名称，或者机器人的说明。 */
  from: string
}>()
const emit = defineEmits<{ open: [e: MouseEvent, href: string] }>()

const imageId = computed(() => (props.view.kind === 'link' ? props.view.imageId : undefined))
/** 配图取不到时不占位置。 */
const image = computed(() => (imageId.value ? imageEntry('thumb', imageId.value) : undefined))
watchEffect(() => {
  if (imageId.value && !image.value) loadImage('thumb', imageId.value)
})

const actions = computed(() => {
  const v = props.view
  return v.kind === 'card' ? v.buttons : v.href ? [{ text: '打开链接', href: v.href }] : []
})
</script>

<template>
  <div class="card apc">
    <div
      v-if="view.kind === 'card'"
      class="apb"
    >
      <span class="aph">
        <span
          v-if="view.status"
          class="st"
          :class="`s-${view.status.tone}`"
        ><i />{{ view.status.text }}</span>
        <b>{{ view.title }}</b>
      </span>
      <dl
        v-if="view.fields.length"
        class="kv"
      >
        <template
          v-for="(f, i) in view.fields"
          :key="i"
        >
          <dt>{{ f.label }}</dt>
          <dd class="num">
            {{ f.value }}
          </dd>
        </template>
      </dl>
    </div>
    <div
      v-else
      class="apb lkb"
    >
      <span class="lkt">
        <b>{{ view.title }}</b>
        <span
          v-if="view.desc"
          class="ds"
        >{{ view.desc }}</span>
      </span>
      <img
        v-if="image?.url"
        :src="image.url"
        alt=""
      >
    </div>
    <div class="acf">
      <span class="ell">来自 {{ from }}</span>
      <span class="acs">
        <a
          v-for="(b, i) in actions"
          :key="i"
          :href="b.href"
          :title="b.href"
          target="_blank"
          rel="noopener noreferrer"
          @click="emit('open', $event, b.href)"
          @auxclick="emit('open', $event, b.href)"
        >{{ b.text }}<ImIcon
          name="chevron-right"
          :size="14"
        /></a>
      </span>
    </div>
  </div>
</template>

<style scoped>
.apc {
  width: 440px;
  max-width: 100%;
  overflow: hidden;
}
.apb {
  padding: 12px 16px 14px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.aph {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
}
.apb b {
  min-width: 0;
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
  overflow-wrap: anywhere;
}
/* 字段名一般 2 到 4 个字，长的（最多 16 个字）按实际宽度 */
.kv {
  margin: 0;
  display: grid;
  grid-template-columns: minmax(48px, max-content) minmax(0, 1fr);
  column-gap: 12px;
  row-gap: 2px;
  font-size: 13px;
  line-height: 20px;
}
.kv dt {
  color: var(--ink3);
}
.kv dd {
  margin: 0;
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.lkb {
  flex-direction: row;
  align-items: flex-start;
  gap: 12px;
}
.lkt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.lkb b,
.ds {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  overflow: hidden;
}
.ds {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  overflow-wrap: anywhere;
}
.lkb img {
  flex: none;
  width: 64px;
  height: 64px;
  border-radius: var(--r-ctl-sm);
  object-fit: cover;
}
.acf {
  min-height: 40px;
  padding: 0 12px 0 16px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
/* 按钮放不下一行时换行 */
.acs {
  flex: 0 1 auto;
  min-width: 0;
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  column-gap: 12px;
}
.acf a {
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
  min-height: 28px;
  font-size: 13px;
  font-weight: 500;
  color: var(--link);
  overflow-wrap: anywhere;
}
.acf a:hover {
  text-decoration: underline;
}
</style>
