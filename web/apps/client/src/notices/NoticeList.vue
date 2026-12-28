<script setup lang="ts">
/**
 * 公告列表：我收到的（全部、未读）；能发布公告的人另有“我发布的”“草稿”和“发布公告”。
 * 草稿见 NoticeDrafts.vue。
 * 原型没有单独画公告列表页（待确认），行的写法按工作台公告栏。
 */
import { computed } from 'vue'
import { noticeScopeLabel, readPercent } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { fileTime } from '../files/rows'
import NoticeDrafts from './NoticeDrafts.vue'
import { go, type NoticeTab } from './route'
import { composeOptions, loadingMore, loadPublished, loadReceived, published, received, unreadCount } from './state'
import { summaryText } from './summary'

const props = defineProps<{ tab: NoticeTab }>()

const tabs = computed<Array<{ key: NoticeTab; label: string; count?: number }>>(() => [
  { key: 'all', label: '全部' },
  { key: 'unread', label: '未读', count: unreadCount.value },
  ...(composeOptions.value
    ? [
        { key: 'published' as const, label: '我发布的' },
        { key: 'drafts' as const, label: '草稿' },
      ]
    : []),
])
const mine = computed(() => props.tab === 'published')
const page = computed(() => (mine.value ? published.value : received.value))

const emptyText = computed(() => (mine.value ? '你还没有发布过公告' : props.tab === 'unread' ? '没有未读的公告' : '还没有收到公告'))

function reload(more = false): void {
  void (mine.value ? loadPublished(more) : loadReceived(more))
}
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2>公告</h2>
        <p>{{ mine ? '你发布的公告，点开看阅读统计' : tab === 'drafts' ? '草稿存在服务器上，换一台电脑也能接着写' : '发给你的公告，重要公告需要点“我已阅读”' }}</p>
      </div>
      <div class="act">
        <button
          v-if="composeOptions"
          type="button"
          class="btn btn-p"
          @click="go({ at: 'compose', draftId: 0 })"
        >
          <ImIcon
            name="notice-horn"
            :size="16"
          />发布公告
        </button>
      </div>
    </header>
    <div class="pnb">
      <div
        class="tabs"
        role="tablist"
        aria-label="公告"
      >
        <button
          v-for="t in tabs"
          :key="t.key"
          type="button"
          role="tab"
          :aria-selected="tab === t.key"
          @click="go({ at: 'list', tab: t.key })"
        >
          {{ t.label }}<span
            v-if="t.count"
            class="num c-ink3"
          >{{ t.count }}</span>
        </button>
      </div>

      <NoticeDrafts v-if="tab === 'drafts'" />
      <p
        v-else-if="page.status === 'loading'"
        class="ld"
        role="status"
      >
        正在读取…
      </p>
      <div
        v-else-if="page.status === 'failed'"
        class="emp"
        role="status"
      >
        <span class="empi"><ImIcon
          name="info"
          :size="28"
        /></span>
        <b>公告没有取到</b>
        <button
          type="button"
          class="btn"
          @click="reload()"
        >
          重试
        </button>
      </div>
      <div
        v-else-if="!page.items.length"
        class="emp"
      >
        <span class="empi"><ImIcon
          name="notice-horn"
          :size="28"
        /></span>
        <b>{{ emptyText }}</b>
      </div>
      <section
        v-else
        class="card nl"
        aria-label="公告列表"
      >
        <template v-if="mine">
          <button
            v-for="n in published.items"
            :key="n.id"
            type="button"
            class="nr"
            @click="go({ at: 'detail', id: n.id })"
          >
            <span class="nt">
              <span class="nh">
                <b class="ell">{{ n.title }}</b>
                <span
                  v-if="n.recalled_at"
                  class="st s-neu"
                ><i />已撤回</span>
                <span
                  v-else-if="n.important"
                  class="st s-bad"
                ><i />重要公告</span>
                <span class="tg">{{ noticeScopeLabel(n.scope_kind) }}</span>
              </span>
              <small class="num">{{ n.publish_dept.name }} · {{ fileTime(n.published_at) }}</small>
            </span>
            <span class="rd num">
              <b>{{ readPercent(n).read }}%</b>
              <small>已读 {{ n.read_count }} / {{ n.recipient_count }} 人</small>
            </span>
          </button>
        </template>
        <template v-else>
          <button
            v-for="n in received.items"
            :key="n.id"
            type="button"
            class="nr"
            :class="{ un: !n.read_at }"
            @click="go({ at: 'detail', id: n.id })"
          >
            <i
              class="ud"
              :aria-label="n.read_at ? undefined : '未读'"
              :role="n.read_at ? undefined : 'img'"
            />
            <span class="nt">
              <span class="nh">
                <b class="ell">{{ n.title }}</b>
                <span
                  v-if="n.important"
                  class="st s-bad"
                ><i />重要公告</span>
                <span class="tg">{{ noticeScopeLabel(n.scope_kind) }}</span>
              </span>
              <span class="ns ell">{{ summaryText(n.summary) }}</span>
              <small class="num">{{ n.publish_dept.name }} · {{ n.publisher.display_name }} · {{ fileTime(n.published_at) }}<template v-if="n.attachment_count"> · 附件 {{ n.attachment_count }} 个</template></small>
            </span>
            <span
              v-if="n.important"
              class="ak"
              :class="n.acked_at ? 'c-ink3' : 'todo'"
            >{{ n.acked_at ? '已阅' : '待阅' }}</span>
          </button>
        </template>
        <div
          v-if="page.cursor"
          class="nf"
        >
          <button
            type="button"
            class="btn btn-t btn-sm"
            :disabled="loadingMore"
            @click="reload(true)"
          >
            {{ loadingMore ? '正在读取…' : '加载更多' }}
          </button>
        </div>
      </section>
    </div>
  </main>
</template>

<style scoped>
.pnb > * {
  flex: none;
}
.nl {
  overflow: hidden;
}
.nr {
  width: 100%;
  padding: 14px 20px 14px 16px;
  border: 0;
  border-bottom: 1px solid var(--hl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.nr:last-child {
  border-bottom: 0;
}
.nr:hover {
  background: var(--row-hv);
}
.ud {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
.un .ud {
  background: var(--link);
}
.nt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.nh {
  display: flex;
  align-items: center;
  gap: 8px;
}
.nh b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
}
.un .nh b {
  font-weight: 700;
}
.ns {
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rd {
  flex: none;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
}
.rd b {
  font-size: 15px;
  line-height: 22px;
}
.ak {
  flex: none;
  font-size: 13px;
}
.todo {
  color: var(--alert);
}
.nf {
  padding: 8px 20px;
  text-align: right;
}
.ld {
  margin: 0;
  padding: 48px 0;
  text-align: center;
  font-size: 13px;
  color: var(--ink3);
}
</style>
