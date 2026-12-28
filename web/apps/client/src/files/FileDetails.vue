<script setup lang="ts">
/**
 * 文件详情（原型 Files 右侧 360 宽的信息栏）：预览卡片、下载 / 发到会话 / 复制链接、
 * 大小、最后修改、版本、位置、AI 知识库。
 */
import { computed, watchEffect } from 'vue'
import { fileBadge, formatFileSize, kbView, plainName, previewKind, spaceTitle } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { imageEntry, loadImage } from '../im/images'
import { meId } from '../im/session'
import EntryMenu from './EntryMenu.vue'
import { copyLink, dialog, download, preview } from './actions'
import { fileTime } from './rows'
import { clearSelection, detail, openDir, shared, spaces } from './state'

const entry = computed(() => detail.value?.entry)
const file = computed(() => entry.value?.file)
const badge = computed(() => fileBadge(entry.value?.name, file.value?.mime))
const size = computed(() => formatFileSize(file.value?.size ?? 0) || '0 B')
const version = computed(() => `第 ${entry.value?.version ?? 1} 版`)
const kb = computed(() => kbView(entry.value?.kb_status))
const kind = computed(() => previewKind(entry.value?.name ?? ''))
const isZip = computed(() => /\.(zip|rar|7z|tar|gz)$/i.test(entry.value?.name ?? ''))

const thumb = computed(() => (kind.value === 'image' && file.value ? imageEntry('thumb', file.value.id) : undefined))
watchEffect(() => {
  if (kind.value === 'image' && file.value && !thumb.value) loadImage('thumb', file.value.id)
})

/** 位置：空间名 / 各级文件夹；被共享的人从共享的文件夹开始。 */
const place = computed(() => {
  const e = entry.value
  if (!e) return ''
  const space = spaces.value.find((s) => s.id === e.space_id)
  const owner = shared.value.find((x) => x.space_id === e.space_id)?.owner.display_name
  const root = space ? spaceTitle(space, meId.value) : owner ? `${owner} 共享的文件夹` : '共享给我'
  return [root, ...(e.path ?? []).map((p) => plainName(p.name))].join(' / ')
})
</script>

<template>
  <aside
    v-if="detail"
    class="info fdt"
    aria-label="文件详情"
  >
    <div class="inh">
      <h2>文件详情</h2>
      <span class="bgrp">
        <EntryMenu
          v-if="entry && detail.status === 'ready'"
          :entry="entry"
          :perm="entry.my_perm"
        />
        <button
          type="button"
          class="ib"
          aria-label="关闭文件详情"
          title="关闭"
          @click="clearSelection"
        >
          <ImIcon
            name="close"
            :size="18"
          />
        </button>
      </span>
    </div>

    <div
      v-if="detail.status === 'failed'"
      class="emp"
      role="status"
    >
      <span class="empi"><ImIcon
        name="lock"
        :size="28"
      /></span>
      <b>{{ detail.error }}</b>
    </div>

    <div
      v-else-if="entry && file"
      class="ibody"
    >
      <div class="fh">
        <span
          class="fi"
          :class="badge.cls || 'oth'"
          aria-hidden="true"
        >{{ badge.label }}</span>
        <span class="fht"><b>{{ plainName(entry.name) }}</b><small class="num">{{ version }} · {{ size }}</small></span>
      </div>

      <div
        v-if="kind === 'none'"
        class="pvw emp0"
      >
        <span class="empi"><ImIcon
          name="archive"
          :size="24"
        /></span>
        <b>{{ isZip ? '压缩包不支持在线预览' : '这种文件不支持在线预览' }}</b>
        <small>请下载后查看</small>
      </div>
      <div
        v-else
        class="pvw"
      >
        <div
          class="pv"
          :class="{ img: kind === 'image' }"
          aria-hidden="true"
        >
          <img
            v-if="thumb?.url"
            :src="thumb.url"
            alt=""
          >
          <div
            v-else-if="kind !== 'image'"
            class="pg"
          >
            <i class="h" /><i /><i /><i class="s" /><i /><i class="s" /><i /><i /><i class="s" />
          </div>
        </div>
        <div class="pvf">
          <button
            type="button"
            class="btn btn-p"
            @click="preview(entry)"
          >
            <ImIcon
              name="eye"
              :size="16"
            />在线预览
          </button>
          <small>{{ kind === 'office' ? '在服务器上转换后浏览，不下载到本机' : '直接浏览，不下载到本机' }}</small>
        </div>
      </div>

      <div class="fa">
        <button
          type="button"
          class="btn"
          @click="download(file)"
        >
          <ImIcon
            name="download"
            :size="16"
          />下载
        </button>
        <button
          type="button"
          class="btn"
          @click="dialog = { kind: 'send', file }"
        >
          <ImIcon
            name="send-file"
            :size="16"
          />发到会话
        </button>
        <button
          type="button"
          class="btn"
          @click="copyLink(entry)"
        >
          <ImIcon
            name="link"
            :size="16"
          />复制链接
        </button>
      </div>

      <dl class="kvs">
        <dt>大小</dt>
        <dd class="num">
          {{ size }}
        </dd>
        <dt>最后修改</dt>
        <dd class="num">
          {{ entry.updated_by.display_name }} · {{ fileTime(entry.updated_at) }}
        </dd>
        <dt>版本</dt>
        <dd class="num">
          {{ version }}<button
            type="button"
            class="lk"
            @click="dialog = { kind: 'versions', entry }"
          >
            历史版本
          </button>
        </dd>
        <dt>位置</dt>
        <dd>
          <button
            type="button"
            class="lk"
            title="打开所在的文件夹"
            @click="openDir(entry.space_id, entry.parent_id)"
          >
            {{ place }}
          </button>
        </dd>
        <template v-if="kb">
          <dt>AI 知识库</dt>
          <dd>
            <span
              class="stx"
              :class="kb.tone"
            ><i />{{ kb.text }}</span>
          </dd>
        </template>
      </dl>
      <p
        v-if="kb"
        class="ain"
      >
        <ImIcon
          name="info"
          :size="14"
        /><span>进入知识库的文件，只有能打开这个空间的人才能通过 AI 检索到。删除文件或移出空间后，知识库里的内容同步删除。</span>
      </p>
    </div>
  </aside>
</template>

<style scoped>
.fdt {
  flex-basis: 360px;
}
.tnr .fdt {
  flex-basis: 320px;
}
.fdt .ibody {
  gap: 16px;
  padding: 20px;
  overflow-y: auto;
}
.fdt .ibody > * {
  flex: none;
}
.fh {
  display: flex;
  align-items: center;
  gap: 12px;
}
.fht {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.fht b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 700;
  word-break: break-all;
}
.fht small,
.pvf small,
.emp0 small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.pvw {
  height: 268px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-card);
  background: var(--gs);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.pv {
  flex: 1;
  min-height: 0;
  padding: 16px 40px 0;
  display: flex;
  justify-content: center;
  overflow: hidden;
}
.pv.img {
  padding: 12px;
  align-items: center;
}
.pv img {
  max-width: 100%;
  max-height: 100%;
  border-radius: 6px;
  object-fit: contain;
}
.pg {
  width: 100%;
  padding: 20px 20px 0;
  border-radius: 6px 6px 0 0;
  background: var(--card);
  box-shadow: var(--card-sh);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.pg i {
  display: block;
  height: 6px;
  border-radius: 3px;
  background: var(--hl);
}
.pg i.h {
  width: 55%;
  height: 10px;
  margin-bottom: 6px;
  background: var(--fld-hv);
}
.pg i.s {
  width: 70%;
}
.pvf {
  flex: none;
  padding: 12px 16px;
  border-top: 1px solid var(--card-ln);
  background: var(--card);
  display: flex;
  align-items: center;
  gap: 12px;
}
.emp0 {
  align-items: center;
  justify-content: center;
  gap: 6px;
  text-align: center;
}
.emp0 .empi {
  margin-bottom: 4px;
  background: var(--card);
  box-shadow: 0 0 0 1px var(--card-ln);
}
.emp0 b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.fa {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}
.fa .btn {
  padding: 0 8px;
}
.fa .btn svg {
  color: var(--ink3);
}
.kvs {
  margin: 0;
  padding-top: 4px;
  display: grid;
  grid-template-columns: 72px minmax(0, 1fr);
  column-gap: 12px;
  row-gap: 10px;
  font-size: 13px;
  line-height: 20px;
}
.kvs dt {
  color: var(--ink3);
}
.kvs dd {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 12px;
}
.lk {
  padding: 0;
  border: 0;
  background: none;
  color: var(--link);
  text-align: left;
  overflow-wrap: anywhere;
}
.ain {
  margin: auto 0 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ain svg {
  margin-top: 2px;
}
</style>
