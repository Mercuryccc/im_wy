<script setup lang="ts">
/** 公告详情（原型 NoticeDetail）：正文、附件、“我已阅读”；发布人可以看接收人看到的弹窗。 */
import { computed, ref } from 'vue'
import { fileBadge, formatFileSize, noticeScopeLabel, noticeScopeText, type MessageFile } from '@im/core'
import type { NoticeAttachment } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'
import { fileTime } from '../files/rows'
import { downloadFile } from '../im/transfers'
import { openPreview } from '../preview/state'
import NoticeBody from './NoticeBody'
import NoticePopup from './NoticePopup.vue'
import { go } from './route'
import { ack, detail, loadDetail } from './state'

const notice = computed(() => detail.value?.notice)
const busy = ref(false)
const problem = ref('')
const asRecipient = ref(false)

const files = computed(() =>
  (notice.value?.attachments ?? []).map((a) => ({
    a,
    badge: fileBadge(a.file.name, a.file.mime),
    line: [formatFileSize(a.file.size ?? 0) || '0 B', a.source].filter(Boolean).join(' · '),
  })),
)
const needAck = computed(() => !!notice.value?.important && !!notice.value.is_recipient && !notice.value.recalled_at)

async function onAck(): Promise<void> {
  if (!notice.value) return
  busy.value = true
  problem.value = (await ack(notice.value.id)) ?? ''
  busy.value = false
}

function preview(a: NoticeAttachment): void {
  openPreview({ file: a.file, info: `公告附件 · ${notice.value?.title ?? ''}` })
}

function download(a: NoticeAttachment): void {
  const file: Pick<MessageFile, 'id' | 'name' | 'size'> = { id: a.file.id, name: a.file.name ?? '附件', size: a.file.size ?? 0 }
  void downloadFile(file)
}
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2>公告详情</h2>
        <p class="crb">
          <button
            type="button"
            class="cl0"
            @click="go({ at: 'list', tab: notice?.published_by_me ? 'published' : 'all' })"
          >
            公告
          </button> / 公告详情
        </p>
      </div>
      <div class="act">
        <template v-if="notice && detail?.status === 'ready'">
          <span
            v-if="notice.published_by_me && notice.important && !notice.recalled_at"
            class="rcv"
          >
            <span id="rcv-l">以接收人身份查看</span>
            <ImSwitch
              v-model="asRecipient"
              aria-labelledby="rcv-l"
            />
          </span>
          <span
            v-if="needAck && notice.acked_at"
            class="done num"
          ><ImIcon
            name="check-circle"
            :size="16"
          />已阅 · {{ fileTime(notice.acked_at) }}</span>
          <button
            v-else-if="needAck"
            type="button"
            class="btn btn-p"
            :disabled="busy"
            @click="onAck"
          >
            我已阅读
          </button>
          <slot name="actions" />
        </template>
      </div>
    </header>
    <div class="pnb">
      <p
        v-if="problem"
        class="note s-bad"
        role="alert"
      >
        <ImIcon
          name="info"
          :size="16"
        /><span>{{ problem }}</span>
      </p>
      <p
        v-if="!detail || detail.status === 'loading'"
        class="ld"
        role="status"
      >
        正在读取…
      </p>
      <div
        v-else-if="!notice"
        class="emp"
        role="status"
      >
        <span class="empi"><ImIcon
          :name="detail.status === 'gone' ? 'lock' : 'info'"
          :size="28"
        /></span>
        <b>{{ detail.error }}</b>
        <button
          type="button"
          class="btn"
          @click="detail.status === 'gone' ? go({ at: 'list', tab: 'all' }) : loadDetail(detail.id)"
        >
          {{ detail.status === 'gone' ? '返回公告列表' : '重试' }}
        </button>
      </div>
      <article
        v-else
        class="card art"
        aria-labelledby="nt-h"
      >
        <div class="aw">
          <p
            v-if="notice.recalled_at"
            class="note wdn"
          >
            <ImIcon
              name="info"
              :size="16"
            /><span>这条公告已于{{ fileTime(notice.recalled_at) }} 撤回。接收人的公告列表和会话通知里都不再显示。</span>
          </p>
          <div class="tags">
            <span
              v-if="notice.recalled_at"
              class="st s-neu"
            ><i />已撤回</span>
            <span
              v-else-if="notice.important"
              class="st s-bad"
            ><i />重要公告</span>
            <span class="tg">{{ noticeScopeLabel(notice.scope_kind) }}</span>
          </div>
          <h1 id="nt-h">
            {{ notice.title }}
          </h1>
          <p class="meta num">
            <span>发布部门 {{ notice.publish_dept.name }}</span>
            <span>发布人 {{ notice.publisher.display_name }}</span>
            <span>{{ fileTime(notice.published_at) }}</span>
            <span>发布范围 {{ noticeScopeText(notice.scope_kind, notice.recipient_count) }}</span>
          </p>
          <NoticeBody :html="notice.body_html" />
          <div
            v-if="files.length"
            class="atf"
          >
            <span class="lb">附件 {{ files.length }} 个</span>
            <div
              v-for="f in files"
              :key="f.a.file.id"
              class="atc"
            >
              <span
                class="fi"
                :class="f.badge.cls || 'oth'"
                aria-hidden="true"
              >{{ f.badge.label }}</span>
              <span class="att">
                <b
                  class="ell"
                  :title="f.a.file.name"
                >{{ f.a.file.name }}</b>
                <small class="num ell">{{ f.line }}</small>
              </span>
              <button
                type="button"
                class="btn"
                @click="preview(f.a)"
              >
                <ImIcon
                  name="eye"
                  :size="16"
                />预览
              </button>
              <button
                type="button"
                class="btn"
                @click="download(f.a)"
              >
                <ImIcon
                  name="download"
                  :size="16"
                />下载
              </button>
            </div>
          </div>
        </div>
      </article>
    </div>
    <NoticePopup
      v-if="asRecipient && notice"
      :notice="{ ...notice, attachment_count: files.length }"
      preview
      @close="asRecipient = false"
    />
  </main>
</template>

<style scoped>
.cl0 {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: var(--ink3);
}
.cl0:hover {
  color: var(--link);
}
.rcv {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-right: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.done {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--ok-tx);
}
.note {
  flex: none;
  margin: 0;
}
.art {
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.aw {
  max-width: 760px;
  margin: 0 auto;
  padding: 40px 24px 32px;
}
.wdn {
  margin: 0 0 20px;
}
.tags {
  display: flex;
  align-items: center;
  gap: 8px;
}
.art h1 {
  margin: 16px 0 8px;
  font-size: 26px;
  line-height: 36px;
  font-weight: 700;
  letter-spacing: 0.01em;
  overflow-wrap: anywhere;
}
.meta {
  margin: 0;
  padding-bottom: 20px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  flex-wrap: wrap;
  gap: 4px 20px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.abody {
  padding: 24px 0 8px;
  font-size: 15px;
  line-height: 28px;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.abody :deep(p),
.abody :deep(ul),
.abody :deep(ol),
.abody :deep(blockquote),
.abody :deep(table) {
  margin: 0 0 12px;
}
.abody :deep(ul),
.abody :deep(ol) {
  padding-left: 1.6em;
}
.abody :deep(h2),
.abody :deep(h3),
.abody :deep(h4) {
  margin: 20px 0 8px;
  font-size: 18px;
  line-height: 28px;
  font-weight: 700;
}
.abody :deep(h3) {
  font-size: 16px;
}
.abody :deep(h4) {
  font-size: 15px;
}
.abody :deep(blockquote) {
  padding-left: 16px;
  border-left: 3px solid var(--hl);
  color: var(--ink2);
}
.abody :deep(hr) {
  margin: 20px 0;
  border: 0;
  border-top: 1px solid var(--hl);
}
.abody :deep(a) {
  color: var(--link);
  text-decoration: underline;
}
.abody :deep(table) {
  display: block;
  overflow-x: auto;
  border-collapse: collapse;
}
.abody :deep(th),
.abody :deep(td) {
  padding: 6px 12px;
  border: 1px solid var(--card-ln);
  text-align: left;
  vertical-align: top;
  font-size: 14px;
  line-height: 22px;
}
.abody :deep(th) {
  background: var(--row-hv);
  font-weight: 500;
}
.atf {
  margin-top: 16px;
  padding-top: 20px;
  border-top: 1px solid var(--hl);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.atc {
  height: 64px;
  padding: 0 12px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-ctl);
  background: var(--row-hv);
  display: flex;
  align-items: center;
  gap: 12px;
}
.att {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.att b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.att small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.atc .btn svg {
  color: var(--ink3);
}
.ld {
  margin: 0;
  padding: 48px 0;
  text-align: center;
  font-size: 13px;
  color: var(--ink3);
}
</style>
