<script setup lang="ts">
/** 发布前看一眼接收人看到的公告。 */
import ImDialog from '../components/ImDialog.vue'
import { noticeScopeLabel } from '@im/core'
import type { ComposeForm } from './compose'
import NoticeBody from './NoticeBody'

defineProps<{ form: ComposeForm; dept: string; publisher: string }>()
const emit = defineEmits<{ close: [] }>()
</script>

<template>
  <ImDialog
    title="预览"
    size="xl"
    confirm-text="关闭"
    cancel-text=""
    @cancel="emit('close')"
    @confirm="emit('close')"
  >
    <article class="pv">
      <div class="tags">
        <span
          v-if="form.important"
          class="st s-bad"
        ><i />重要公告</span>
        <span class="tg">{{ noticeScopeLabel(form.kind) }}</span>
      </div>
      <h1>{{ form.title.trim() || '（还没有标题）' }}</h1>
      <p class="meta">
        <span v-if="dept">发布部门 {{ dept }}</span><span>发布人 {{ publisher }}</span>
      </p>
      <NoticeBody :html="form.body" />
      <p
        v-if="form.files.length"
        class="meta"
      >
        附件 {{ form.files.length }} 个：{{ form.files.map((f) => f.name).join('、') }}
      </p>
    </article>
  </ImDialog>
</template>

<style scoped>
.pv {
  max-height: 60vh;
  overflow: auto;
}
.tags {
  display: flex;
  align-items: center;
  gap: 8px;
}
h1 {
  margin: 12px 0 8px;
  font-size: 24px;
  line-height: 34px;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.meta {
  margin: 0;
  display: flex;
  gap: 20px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
  overflow-wrap: anywhere;
}
</style>
