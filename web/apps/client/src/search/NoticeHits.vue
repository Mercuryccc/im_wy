<script setup lang="ts">
/**
 * 搜到的公告：标题、重要标记、正文里的命中片段、发布人和发布时间，点一条打开公告详情。
 * 提示（没有结果、暂不可用）和翻页在 SearchPane 里。
 */
import { computed } from 'vue'
import type { SearchNoticeHit } from '@im/protocol'
import { formatResultTime, splitHighlight } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { openNotices } from '../files/links'
import { names } from '../im/session'
import HighlightText from './HighlightText.vue'

const props = defineProps<{ hits: SearchNoticeHit[]; now: number }>()

const rows = computed(() =>
  props.hits.map((hit) => ({
    id: hit.notice_id,
    important: hit.important,
    title: splitHighlight(hit.title_highlight || hit.title),
    body: (hit.body_highlights ?? []).map(splitHighlight),
    // 发布人不在自己能看到的通讯录里时没有名字，只写时间
    meta: [names.value.nameOf(hit.publisher_id), formatResultTime(Date.parse(hit.published_at), props.now)].filter(Boolean).join(' · '),
  })),
)
</script>

<template>
  <div
    class="nhs"
    role="list"
    aria-label="公告"
  >
    <div
      v-for="row in rows"
      :key="row.id"
      role="listitem"
    >
      <button
        type="button"
        class="nhr"
        @click="openNotices({ at: 'detail', id: row.id })"
      >
        <span class="ic"><ImIcon
          name="notice-horn"
          :size="20"
        /></span>
        <span class="tx">
          <span class="hd">
            <b class="ell"><HighlightText :parts="row.title" /></b>
            <span
              v-if="row.important"
              class="st s-bad"
            ><i />重要公告</span>
          </span>
          <span
            v-for="(text, i) in row.body"
            :key="i"
            class="bd ell"
          ><HighlightText :parts="text" /></span>
          <small class="num">{{ row.meta }}</small>
        </span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.nhs {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.nhr {
  width: 100%;
  min-height: 68px;
  padding: 8px 12px;
  border: 0;
  border-radius: var(--r-card);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.nhr:hover {
  background: var(--row-hv);
}
.ic {
  flex: none;
  width: 40px;
  height: 40px;
  border-radius: var(--r-card);
  background: var(--gs);
  color: var(--ink2);
  display: grid;
  place-items: center;
}
.tx {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.hd {
  display: flex;
  align-items: center;
  gap: 8px;
}
.hd b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
}
.hd .st {
  flex: none;
}
.bd {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
