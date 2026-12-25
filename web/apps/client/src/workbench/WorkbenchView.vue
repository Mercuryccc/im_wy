<script setup lang="ts">
/**
 * 工作台（原型 Workbench）：问候语与“问文件库”、我的应用、公告栏、文件库。
 * 原型里的考勤、待办和发起审批是 V2 功能，不显示；“应用消息”的内容都来自 V2 的助手，V1 不做。
 * “问文件库”新建一个 AI 对话，切到知识库模式直接问；用不了时输入框换成原因。
 */
import { computed, onBeforeUnmount, ref } from 'vue'
import { aiModelSource, noticeScopeLabel, primaryMembership, quotaView } from '@im/core'
import { askFiles } from '../ai/chats'
import { QUESTION_MAX, warnPasteOver } from '../ai/question'
import ImIcon from '../components/ImIcon.vue'
import { fileTime, recentRow } from '../files/rows'
import { go as goFiles } from '../files/state'
import { aiProblem, aiStatus, mayUsePublic, pickedOption, PUBLIC_NOTE, useAiStatus } from '../im/ai'
import { book, bookTick, me, meProfile } from '../im/session'
import { go as goNotices } from '../notices/route'
import { composeOptions } from '../notices/state'
import AppsCard from './AppsCard.vue'
import { greeting, todayText } from './greeting'
import { files, loadFiles, loadNotices, notices } from './state'
import WorkbenchCard from './WorkbenchCard.vue'

/** 页面一直开着时，过了中午或过了零点文字要跟着变。 */
const now = ref(new Date())
const timer = setInterval(() => (now.value = new Date()), 60_000)
onBeforeUnmount(() => clearInterval(timer))

const dept = computed(() => {
  void bookTick.value
  const main = meProfile.value && primaryMembership(meProfile.value)
  return main ? book.dept(main.dept_id)?.name : undefined
})
const headline = computed(() => [dept.value, todayText(now.value)].filter(Boolean).join(' · '))
const recent = computed(() => files.value.data.recent.map((item) => ({ ...recentRow(item), space: item.space_name })))

// ---- 问文件库 ----

/** 原型第二个是“年假还剩几天，怎么请？”：剩几天要等 V2 的考勤和审批，文件库里没有，只留后半句。 */
const SAMPLES = ['出差报销需要哪些材料？', '年假怎么请？', '机房巡检的流程是什么？']
useAiStatus(false)
const problem = computed(() => aiProblem('kb'))
// 在 AI 助手页选过别的模型的，从这里提问也用它
const model = computed(() => pickedOption('kb') ?? aiStatus.value?.features.find((f) => f.feature === 'kb')?.model)
const question = ref('')

function submit(): void {
  if (question.value.trim()) askFiles(question.value.trim())
}
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2>工作台</h2>
        <p class="num">
          {{ headline }}
        </p>
      </div>
      <div class="act">
        <button
          v-if="composeOptions"
          type="button"
          class="btn"
          @click="goNotices({ at: 'compose', draftId: 0 })"
        >
          <ImIcon
            name="notice-horn"
            :size="16"
          />发布公告
        </button>
      </div>
    </header>
    <div class="pnb">
      <div class="wb">
        <div class="col">
          <section
            class="card ask"
            aria-labelledby="wb-ask"
          >
            <div class="askh">
              <span
                class="sq aiav"
                aria-hidden="true"
              ><ImIcon
                name="spark"
                :size="24"
              /></span>
              <div class="askt">
                <h2 id="wb-ask">
                  {{ [greeting(now), me?.display_name].filter(Boolean).join('，') }}
                </h2>
                <p>
                  有问题直接问文件库：AI 助手按你有权限看的文件回答，并附上出处<span
                    v-if="model"
                    class="tg am"
                  >{{ aiModelSource(model) }}</span>
                </p>
              </div>
            </div>
            <p
              v-if="problem"
              class="askoff"
              role="status"
            >
              <ImIcon
                name="info"
                :size="16"
              />{{ problem }}
            </p>
            <template v-else>
              <form
                class="askb"
                @submit.prevent="submit"
              >
                <label class="ipt ipw ipt-lg"><ImIcon
                  name="search"
                  :size="16"
                /><span class="sr">问文件库</span><input
                  v-model="question"
                  type="text"
                  autocomplete="off"
                  placeholder="问文件库，例如：出差报销需要哪些材料？"
                  :maxlength="QUESTION_MAX"
                  @paste="warnPasteOver($event, QUESTION_MAX)"
                ></label>
                <button
                  type="submit"
                  class="btn btn-p btn-lg"
                  :disabled="!question.trim()"
                >
                  提问
                </button>
              </form>
              <div class="sug">
                <span class="lb">试试问</span>
                <button
                  v-for="s in SAMPLES"
                  :key="s"
                  type="button"
                  class="btn btn-soft"
                  @click="askFiles(s)"
                >
                  {{ s }}
                </button>
              </div>
              <span
                v-if="mayUsePublic('kb')"
                class="help"
              >{{ PUBLIC_NOTE }}</span>
            </template>
          </section>
          <AppsCard />
        </div>

        <div class="col">
          <WorkbenchCard
            title="公告"
            :sub="notices.status === 'ready' && notices.data.items.length ? (notices.data.unread ? `${notices.data.unread} 条未读` : '都已读') : undefined"
            more="全部公告"
            :status="notices.status"
            @more="goNotices({ at: 'list', tab: 'all' })"
            @retry="loadNotices"
          >
            <div class="rows">
              <button
                v-for="n in notices.data.items"
                :key="n.id"
                type="button"
                class="row"
                @click="goNotices({ at: 'detail', id: n.id })"
              >
                <span :class="n.important ? 'st s-bad' : 'tg'">{{ n.important ? '重要' : noticeScopeLabel(n.scope_kind) }}</span>
                <span class="rt"><b class="ell">{{ n.title }}</b><small class="ell num">{{ n.publish_dept.name }} · {{ fileTime(n.published_at) }}</small></span>
                <span
                  class="rs"
                  :class="{ un: !n.read_at }"
                ><i
                  v-if="!n.read_at"
                  class="bdg dt"
                />{{ n.read_at ? '已读' : '未读' }}</span>
              </button>
              <p
                v-if="!notices.data.items.length"
                class="none"
              >
                还没有收到公告
              </p>
            </div>
          </WorkbenchCard>

          <WorkbenchCard
            title="文件库"
            more="全部空间"
            :status="files.status"
            @more="goFiles({ at: 'home' })"
            @retry="loadFiles"
          >
            <div class="qts">
              <div
                v-for="s in files.data.spaces"
                :key="s.id"
              >
                <div class="qtl">
                  <b class="ell">{{ s.name }}</b><span class="num">{{ quotaView(s.used_bytes, s.quota_bytes).text }}</span>
                </div>
                <div
                  class="prog"
                  :class="quotaView(s.used_bytes, s.quota_bytes).tone"
                  role="img"
                  :aria-label="`${s.name}已用 ${quotaView(s.used_bytes, s.quota_bytes).percent}%`"
                >
                  <i :style="{ width: `${quotaView(s.used_bytes, s.quota_bytes).percent}%` }" />
                </div>
              </div>
            </div>
            <span class="lb">最近使用</span>
            <div class="rows">
              <button
                v-for="f in recent"
                :key="f.key"
                type="button"
                class="row file"
                @click="goFiles({ at: 'entry', spaceId: f.spaceId, entryId: f.entryId })"
              >
                <span
                  class="ft"
                  :class="f.badge.cls"
                  aria-hidden="true"
                >{{ f.badge.label }}</span>
                <span class="rt"><b class="ell">{{ f.name }}</b><small class="ell num">{{ f.space }} · {{ f.at }}</small></span>
              </button>
              <p
                v-if="!recent.length"
                class="none"
              >
                还没有文件
              </p>
            </div>
          </WorkbenchCard>
        </div>
      </div>
    </div>
  </main>
</template>

<style scoped>
/* 原型是三列，去掉 V2 的卡片后左边两列放提问和应用，右边一列放公告和文件库 */
.wb {
  flex: none;
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(0, 1fr);
  gap: 16px;
}
.col {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.ask {
  padding: 16px 24px 16px 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.askh {
  display: flex;
  align-items: center;
  gap: 16px;
}
.ask .sq {
  width: 44px;
  height: 44px;
}
.askt {
  min-width: 0;
}
.askt h2 {
  margin: 0;
  font-size: 18px;
  line-height: 24px;
  font-weight: 700;
}
.askt p {
  margin: 2px 0 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.askt .tg {
  margin-left: 8px;
}
.askb {
  display: flex;
  align-items: center;
  gap: 8px;
}
.askb .ipt {
  flex: 1;
}
.askb .btn {
  width: 96px;
}
.sug {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sug .lb {
  padding: 0;
  margin-right: 4px;
}
.sug .btn {
  color: var(--ink2);
}
.askoff {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--ink2);
}
.askoff svg {
  flex: none;
  color: var(--ink3);
}
.rows {
  display: flex;
  flex-direction: column;
  padding: 0 8px 8px;
}
.row {
  width: 100%;
  min-height: 64px;
  padding: 11px 12px;
  border: 0;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.row + .row:not(.file) {
  box-shadow: 0 -1px 0 var(--hl);
}
.row:hover {
  background: var(--hv);
}
.row.file {
  min-height: 48px;
  padding: 0 12px;
}
.row .st,
.row .tg {
  flex: none;
  min-width: 40px;
  justify-content: center;
}
.rt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.rt b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.rt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rs {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rs.un {
  color: var(--link);
  font-weight: 500;
}
.qts {
  padding: 0 20px 4px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.qtl {
  margin-bottom: 6px;
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
}
.qtl b {
  font-weight: 500;
}
.qtl span {
  flex: none;
  color: var(--ink2);
}
.lb {
  padding: 16px 20px 4px;
}
.none {
  margin: 0;
  padding: 16px 12px 24px;
  text-align: center;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
</style>
