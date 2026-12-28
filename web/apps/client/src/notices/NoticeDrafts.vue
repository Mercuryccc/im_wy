<script setup lang="ts">
/** 我的公告草稿：存在服务器上，换一台电脑也能接着写。 */
import { onMounted, shallowRef, ref } from 'vue'
import { noticeErrorText, noticeScopeLabel } from '@im/core'
import type { NoticeDraftSummary } from '@im/protocol'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import { fileTime } from '../files/rows'
import { toast } from '../im/notify'
import { dropDraft } from './compose'
import { go } from './route'
import { summaryText } from './summary'

const items = shallowRef<NoticeDraftSummary[]>()
const error = ref('')
const removing = ref<NoticeDraftSummary>()
const busy = ref(false)

async function load(): Promise<void> {
  error.value = ''
  try {
    items.value = (await im.notices.drafts()).items
  } catch (e) {
    error.value = noticeErrorText(e, '草稿没有取到')
  }
}

async function remove(): Promise<void> {
  const draft = removing.value
  if (!draft) return
  busy.value = true
  try {
    await im.notices.removeDraft(draft.id)
    dropDraft(draft.id)
    items.value = items.value?.filter((d) => d.id !== draft.id)
    removing.value = undefined
    toast('草稿已删除', 'ok')
  } catch (e) {
    toast(noticeErrorText(e, '草稿没有删除，请重试'), 'bad', 4000)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div
    v-if="!items?.length"
    class="emp"
    role="status"
  >
    <span class="empi"><ImIcon
      :name="error ? 'info' : 'file'"
      :size="28"
    /></span>
    <b>{{ error || (items ? '还没有草稿' : '正在读取…') }}</b>
    <button
      v-if="error"
      type="button"
      class="btn"
      @click="load"
    >
      重试
    </button>
  </div>
  <section
    v-else
    class="card dl"
    aria-label="公告草稿"
  >
    <div
      v-for="d in items"
      :key="d.id"
      class="dr2"
    >
      <button
        type="button"
        class="dt"
        @click="go({ at: 'compose', draftId: d.id })"
      >
        <span class="dh"><b class="ell">{{ d.title || '（还没有标题）' }}</b><span
          v-if="d.important"
          class="st s-bad"
        ><i />重要公告</span><span
          v-if="d.scope_kind"
          class="tg"
        >{{ noticeScopeLabel(d.scope_kind) }}</span></span>
        <span class="ell ds">{{ summaryText(d.summary) || '（还没有正文）' }}</span>
        <small class="num">保存于 {{ fileTime(d.updated_at) }}<template v-if="d.attachment_count"> · 附件 {{ d.attachment_count }} 个</template></small>
      </button>
      <button
        type="button"
        class="btn"
        @click="removing = d"
      >
        删除
      </button>
    </div>
  </section>
  <ImDialog
    v-if="removing"
    title="删除这份草稿？"
    :body="`“${removing.title || '（还没有标题）'}”删除后不能恢复。`"
    confirm-text="删除"
    size="sm"
    danger
    :busy="busy"
    @cancel="removing = undefined"
    @confirm="remove"
  />
</template>

<style scoped>
.dl {
  overflow: hidden;
}
.dr2 {
  padding-right: 20px;
  border-bottom: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 12px;
}
.dr2:last-child {
  border-bottom: 0;
}
.dr2:hover {
  background: var(--row-hv);
}
.dt {
  flex: 1;
  min-width: 0;
  padding: 14px 0 14px 20px;
  border: 0;
  background: none;
  display: flex;
  flex-direction: column;
  gap: 2px;
  text-align: left;
  color: var(--ink);
}
.dh {
  display: flex;
  align-items: center;
  gap: 8px;
}
.dh b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
}
.ds {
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
