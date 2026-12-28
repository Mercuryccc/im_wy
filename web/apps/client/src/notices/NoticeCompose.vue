<script setup lang="ts">
/**
 * 发布公告（原型 NoticeCompose）：左边标题、正文、附件，右边的设置见 ComposeSide.vue。
 * 最右边是“AI 起草”，见 ComposeAi.vue。
 */
import { onBeforeUnmount, onMounted, ref, shallowRef, toRaw } from 'vue'
import { fileBadge, formatFileSize } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { fileTime } from '../files/rows'
import { aiProblem, aiStatus } from '../im/ai'
import { book } from '../im/session'
import { resumeUpload } from '../im/transfers'
import {
  FILES_MAX,
  TITLE_MAX,
  addFiles,
  busy,
  dirty,
  fileState,
  form,
  loadError,
  open,
  publish,
  removeFile,
  saveDraft,
  status,
} from './compose'
import type { Drafted, Picked } from './body'
import ComposeAi from './ComposeAi.vue'
import ComposeSide from './ComposeSide.vue'
import LibraryDialog from './LibraryDialog.vue'
import NoticeEditor from './NoticeEditor.vue'
import NoticePreview from './NoticePreview.vue'
import { go, route } from './route'
import { toWorkbench } from './to-workbench'
import { composeOptions } from './state'

const problem = ref('')
const dialog = ref<'' | 'library' | 'preview'>('')
const input = ref<HTMLInputElement>()
const editor = ref<InstanceType<typeof NoticeEditor>>()
const picked = shallowRef<Picked>()
const drafted = shallowRef<Drafted>()
/** 窗口窄时“AI 起草”平时收起。 */
const aiOpen = ref(false)

/** 换了草稿就重建编辑框；存草稿后草稿 ID 变了，还是同一份内容，不重建。 */
const ids = new WeakMap<object, number>()
let nextId = 1
function editorKey(f: object): number {
  const raw = toRaw(f)
  if (!ids.has(raw)) ids.set(raw, nextId++)
  return ids.get(raw)!
}

async function onSave(): Promise<void> {
  problem.value = (await saveDraft()) ?? ''
}
async function onPublish(): Promise<void> {
  problem.value = (await publish()) ?? ''
}

function onPick(e: Event): void {
  const el = e.target as HTMLInputElement
  void addFiles([...(el.files ?? [])])
  el.value = ''
}

/** 刷新、关闭页面会丢掉没保存的内容，请浏览器先问一句。 */
function onLeave(e: BeforeUnloadEvent): void {
  if (dirty.value) e.preventDefault()
}
onMounted(() => window.addEventListener('beforeunload', onLeave))
onBeforeUnmount(() => window.removeEventListener('beforeunload', onLeave))
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2>发布公告</h2>
        <p>
          <button
            type="button"
            class="cl0"
            @click="toWorkbench"
          >
            工作台
          </button> / <button
            type="button"
            class="cl0"
            @click="go({ at: 'list', tab: 'all' })"
          >
            公告
          </button> / 发布公告
        </p>
      </div>
      <div
        v-if="form"
        class="act"
      >
        <span
          class="svd num"
          role="status"
        >{{ dirty ? '有没保存的修改' : form.savedAt ? `草稿保存于 ${fileTime(form.savedAt)}` : '' }}</span>
        <button
          v-if="aiStatus || aiProblem('writing')"
          type="button"
          class="btn btn-ai ait"
          :aria-expanded="aiOpen"
          @click="aiOpen = !aiOpen"
        >
          <ImIcon
            name="spark"
            :size="16"
          />AI 起草
        </button>
        <button
          type="button"
          class="btn btn-g"
          :disabled="busy !== ''"
          @click="onSave"
        >
          {{ busy === 'save' ? '正在保存…' : '存草稿' }}
        </button>
        <button
          type="button"
          class="btn"
          @click="dialog = 'preview'"
        >
          <ImIcon
            name="eye"
            :size="16"
          />预览
        </button>
        <button
          type="button"
          class="btn btn-p"
          :disabled="busy !== ''"
          @click="onPublish"
        >
          <ImIcon
            name="send-file"
            :size="16"
          />{{ busy === 'publish' ? '正在发布…' : '发布' }}
        </button>
      </div>
    </header>

    <div
      v-if="!composeOptions || !form"
      class="pnb"
    >
      <div
        class="emp"
        role="status"
      >
        <span class="empi"><ImIcon
          :name="composeOptions ? 'info' : 'lock'"
          :size="28"
        /></span>
        <b>{{ !composeOptions ? '只有系统管理员和部门管理员可以发布公告' : status === 'failed' ? loadError : '正在读取…' }}</b>
        <button
          v-if="composeOptions && status === 'failed'"
          type="button"
          class="btn"
          @click="route.at === 'compose' && open(route.draftId)"
        >
          重试
        </button>
      </div>
    </div>
    <div
      v-else
      class="pnb nc"
    >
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
      <div class="cg">
        <section
          class="card edc"
          aria-label="公告内容"
        >
          <label class="fld">
            <span class="fl">标题</span>
            <span class="ipt ipw ipt-lg ttl"><input
              v-model="form.title"
              type="text"
              :maxlength="TITLE_MAX"
              placeholder="一句话说明公告内容"
            ><span class="cnt num">{{ form.title.length }} / {{ TITLE_MAX }}</span></span>
          </label>
          <div class="fld grow">
            <span class="fl">正文</span>
            <NoticeEditor
              ref="editor"
              :key="editorKey(form)"
              v-model="form.body"
              :placeholder="aiStatus && !aiProblem('writing') ? '在右侧让 AI 起草，或直接在这里输入正文…' : '在这里输入正文…'"
              @pick="picked = $event"
              @drafted="drafted = $event"
            />
            <p
              v-if="drafted"
              class="aicap"
            >
              <ImIcon
                name="spark"
                :size="14"
              />已插入 AI 起草内容（底色标出的部分），发布前请核对。
            </p>
          </div>
          <div class="fld">
            <span class="fl">附件</span>
            <div class="atr">
              <span
                v-for="(f, i) in form.files"
                :key="f.uploadId ?? f.fileId"
                class="atc"
              >
                <span
                  class="ft"
                  :class="fileBadge(f.name, f.mime).cls || 'oth'"
                  aria-hidden="true"
                >{{ fileBadge(f.name, f.mime).label }}</span>
                <span class="att">
                  <b
                    class="ell"
                    :title="f.name"
                  >{{ f.name }}</b>
                  <small
                    class="num ell"
                    :class="{ 'tx-bad': fileState(f).bad }"
                  >{{ formatFileSize(f.size) || '0 B' }} · {{ fileState(f).text }}</small>
                </span>
                <button
                  v-if="fileState(f).retry && f.uploadId"
                  type="button"
                  class="btn btn-t btn-sm"
                  @click="resumeUpload(f.uploadId)"
                >继续</button>
                <button
                  type="button"
                  class="ib sm"
                  :aria-label="`移除附件${f.name}`"
                  @click="removeFile(i)"
                ><ImIcon
                  name="close"
                  :size="14"
                /></button>
              </span>
              <template v-if="form.files.length < FILES_MAX">
                <button
                  type="button"
                  class="btn"
                  @click="input?.click()"
                >
                  <ImIcon
                    name="clip"
                    :size="16"
                  />添加附件
                </button>
                <button
                  type="button"
                  class="btn btn-t"
                  @click="dialog = 'library'"
                >
                  <ImIcon
                    name="folder"
                    :size="16"
                  />从文件库选择
                </button>
              </template>
              <span
                v-else
                class="help"
              >附件最多 {{ FILES_MAX }} 个</span>
              <input
                ref="input"
                type="file"
                multiple
                hidden
                @change="onPick"
              >
            </div>
          </div>
        </section>

        <ComposeSide :value="form" />
      </div>
    </div>
    <template v-if="form">
      <LibraryDialog
        v-if="dialog === 'library'"
        @close="dialog = ''"
      />
      <NoticePreview
        v-else-if="dialog === 'preview'"
        :form="form"
        :dept="book.dept(form.publishDeptId)?.name ?? ''"
        :publisher="book.me?.display_name ?? ''"
        @close="dialog = ''"
      />
    </template>
  </main>
  <ComposeAi
    v-if="composeOptions && form"
    :key="editorKey(form)"
    :open="aiOpen"
    :picked="picked"
    :drafted="drafted"
    :insert="(text, apart) => editor?.insertDraft(text, apart)"
    :replace="(target, text) => editor?.replacePicked(target, text)"
    @close="aiOpen = false"
  />
</template>

<style scoped>
.cl0 {
  margin: -5px -4px;
  padding: 5px 4px;
  border: 0;
  background: none;
  font: inherit;
  color: var(--ink3);
}
.cl0:hover {
  color: var(--link);
}
.svd {
  margin-right: 4px;
  font-size: 12px;
  color: var(--ink3);
}
.aicap {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--am-tx);
}
.ait {
  display: none;
}
.nc {
  overflow: hidden;
}
.nc > .note {
  flex: none;
  margin: 0;
}
.cg {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: minmax(0, 1fr) 400px;
  gap: 16px;
}
.edc {
  min-height: 0;
  padding: 20px 24px 24px;
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.fld {
  flex: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.fld.grow {
  flex: 1;
  min-height: 0;
}
.fl {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink2);
}
.ttl input {
  font-size: 18px;
  font-weight: 700;
}
.cnt {
  flex: none;
  font-size: 12px;
  color: var(--ink3);
}
.atr {
  max-height: 160px;
  overflow-y: auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.atc {
  max-width: 320px;
  height: 48px;
  padding: 0 4px 0 8px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-ctl);
  background: var(--card);
  display: flex;
  align-items: center;
  gap: 10px;
}
.att {
  min-width: 0;
  margin-right: 8px;
  display: flex;
  flex-direction: column;
}
.att b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
}
.att small {
  font-size: 12px;
  line-height: 16px;
  color: var(--ink3);
}
.att small.tx-bad {
  color: var(--bad-tx);
}
@media (max-width: 1700px) {
  .cg {
    grid-template-columns: minmax(0, 1fr) 320px;
  }
}
@media (max-width: 1500px) {
  .ait {
    display: inline-flex;
  }
}
</style>
