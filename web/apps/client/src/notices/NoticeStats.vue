<script setup lang="ts">
/** 阅读统计（原型 NoticeDetail 右侧 400 宽）：已读未读、按部门汇总的未读、已读名单、提醒未读、撤回。 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { nextRemindAt, readPercent, unreadNames } from '@im/core'
import type { NoticeDetail } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { fileTime } from '../files/rows'
import { toast } from '../im/notify'
import { avatarOf } from '../im/session'
import { useNoticeStats } from './stats'

const REFRESH_MS = 60_000

const props = defineProps<{ notice: NoticeDetail }>()

const { stats, error, readers, readersCursor, opened, reminded, load, loadReaders, toggleDept, remind, recall } = useNoticeStats(props.notice.id)

const tab = ref<'unread' | 'read'>('unread')
const busy = ref(false)
const asking = ref(false)
const problem = ref('')
const now = ref(Date.now())

const percent = computed(() => (stats.value ? readPercent(stats.value) : { read: 0, unread: 0 }))
const nextRemind = computed(() => nextRemindAt(stats.value?.last_reminded_at, now.value))
const remindedText = computed(() => {
  const at = stats.value?.last_reminded_at
  if (!at) return ''
  return reminded.value === undefined ? `已提醒过未读的人 · ${fileTime(at)}` : `已向 ${reminded.value} 人发送提醒 · ${fileTime(at)}`
})

async function onRemind(): Promise<void> {
  busy.value = true
  const failed = await remind()
  now.value = Date.now()
  busy.value = false
  if (failed) toast(failed, 'warn', 4000)
}

async function onRecall(): Promise<void> {
  busy.value = true
  problem.value = (await recall()) ?? ''
  busy.value = false
  if (problem.value) return
  asking.value = false
  toast('公告已撤回', 'ok')
}

watch(tab, (t) => t === 'read' && void loadReaders())

// 开着页面时每分钟更新一次；撤回后统计不再变
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  void load()
  timer = setInterval(() => {
    now.value = Date.now()
    if (!props.notice.recalled_at && document.visibilityState === 'visible') void load()
  }, REFRESH_MS)
})
onBeforeUnmount(() => clearInterval(timer))
</script>

<template>
  <aside
    class="info st4"
    aria-label="阅读统计"
  >
    <div class="inh">
      <h2>阅读统计</h2>
      <span
        v-if="stats"
        class="upd num"
      >更新于 {{ fileTime(stats.updated_at).replace('今天 ', '') }}</span>
    </div>
    <div class="ibody">
      <p
        v-if="!stats"
        class="lsf"
        role="status"
      >
        {{ error || '正在读取…' }}
      </p>
      <template v-else>
        <div class="kpis">
          <div class="kpi">
            <span class="lb kl"><i class="dot s-ok" />已读</span><b class="num">{{ stats.read_count }}</b><small class="num tx-ok">{{ percent.read }}%</small>
          </div>
          <div class="kpi">
            <span class="lb kl"><i class="dot s-neu" />未读</span><b class="num">{{ stats.unread_count }}</b><small class="num">{{ percent.unread }}%</small>
          </div>
          <div class="kpi">
            <span class="lb">发布范围</span><b class="num">{{ stats.recipient_count }}</b><small>人</small>
          </div>
        </div>
        <div
          class="sbar"
          role="img"
          :aria-label="`已读 ${stats.read_count} 人，占 ${percent.read}%；未读 ${stats.unread_count} 人，占 ${percent.unread}%`"
        >
          <i
            v-if="percent.read"
            class="d-ok"
            :style="{ width: `${percent.read}%` }"
          /><i
            v-if="percent.unread"
            class="d-neu"
            :style="{ width: `${percent.unread}%` }"
          />
        </div>
        <p
          v-if="notice.important"
          class="lsf acked num"
        >
          已点“我已阅读” {{ stats.acked_count }} 人
        </p>

        <p
          v-if="notice.recalled_at"
          class="note"
        >
          <ImIcon
            name="info"
            :size="16"
          /><span>已撤回 · {{ fileTime(notice.recalled_at) }}。统计停在撤回时刻。</span>
        </p>
        <div
          v-else
          class="acts"
        >
          <p
            v-if="nextRemind"
            class="note s-ok rmd"
            :title="`${fileTime(new Date(nextRemind).toISOString())} 后可以再提醒`"
          >
            <ImIcon
              name="check-circle"
              :size="16"
            /><span class="num">{{ remindedText }}</span>
          </p>
          <button
            v-else-if="stats.unread_count"
            type="button"
            class="btn btn-p"
            :disabled="busy"
            @click="onRemind"
          >
            <ImIcon
              name="bell"
              :size="16"
            />提醒未读（{{ stats.unread_count }} 人）
          </button>
          <p
            v-else
            class="note s-ok rmd"
          >
            <ImIcon
              name="check-circle"
              :size="16"
            /><span>所有人都已读</span>
          </p>
          <button
            type="button"
            class="btn btn-d"
            @click="problem = ''; asking = true"
          >
            <ImIcon
              name="recall"
              :size="16"
            />撤回公告
          </button>
        </div>

        <div
          class="tabs"
          role="tablist"
        >
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'unread'"
            @click="tab = 'unread'"
          >
            未读<span class="num tc">{{ stats.unread_count }}</span>
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'read'"
            @click="tab = 'read'"
          >
            已读<span class="num tc">{{ stats.read_count }}</span>
          </button>
        </div>

        <template v-if="tab === 'unread'">
          <ul class="lst">
            <li
              v-for="d in stats.unread_by_dept"
              :key="d.dept.id"
            >
              <button
                type="button"
                class="ug"
                :aria-expanded="opened.has(d.dept.id)"
                :title="opened.has(d.dept.id) ? '收起' : '看全部未读的人'"
                @click="toggleDept(d.dept.id)"
              >
                <ImFace
                  :name="d.dept.name"
                  :size="32"
                  shape="square"
                  aria-hidden="true"
                />
                <span class="ugt">
                  <b>{{ d.dept.name }}<span class="num">{{ d.count }} 人</span></b>
                  <small>{{ opened.get(d.dept.id)?.map((r) => r.user.display_name).join('、') ?? unreadNames(d) }}</small>
                </span>
              </button>
            </li>
          </ul>
          <p class="lsf num">
            {{ stats.unread_count ? `按部门汇总，共 ${stats.unread_count} 人` : '没有未读的人' }}
          </p>
        </template>
        <template v-else>
          <ul class="lst">
            <li
              v-for="r in readers"
              :key="r.user.id"
              class="rr"
            >
              <ImFace
                :name="r.user.display_name"
                :size="32"
                :user="{ id: r.user.id, avatar_ver: avatarOf(r.user.id) }"
                aria-hidden="true"
              />
              <span class="ugt"><b>{{ r.user.display_name }}</b><small>{{ r.dept?.name ?? '未分配部门' }}</small></span>
              <span class="rt num">{{ fileTime(r.read_at ?? undefined) }}</span>
            </li>
          </ul>
          <button
            v-if="readersCursor"
            type="button"
            class="btn btn-t btn-sm"
            @click="loadReaders(true)"
          >
            加载更多
          </button>
          <p class="lsf num">
            {{ stats.read_count ? `按阅读时间排序，共 ${stats.read_count} 人` : '还没有人读过' }}
          </p>
        </template>
        <p
          v-if="!notice.recalled_at"
          class="ain"
        >
          <ImIcon
            name="info"
            :size="14"
          /><span>提醒由“公告助手”发给未读的人。撤回后，接收人的公告列表和会话通知里都不再显示这条公告。</span>
        </p>
      </template>
    </div>
    <ImDialog
      v-if="asking"
      title="撤回这条公告？"
      confirm-text="撤回"
      size="sm"
      danger
      :busy="busy"
      @cancel="asking = false"
      @confirm="onRecall"
    >
      <p class="m0">
        撤回后，接收人的公告列表和会话通知里都不再显示“{{ notice.title }}”。已读记录会保留。
      </p>
      <p
        v-if="stats?.read_count"
        class="note s-warn"
      >
        <ImIcon
          name="info"
          :size="16"
        /><span>已经有 {{ stats.read_count }} 人读过，撤回不能收回他们已看到的内容。需要更正时，建议发一条更正公告。</span>
      </p>
      <span
        v-if="problem"
        class="help errt"
        role="alert"
      >{{ problem }}</span>
    </ImDialog>
  </aside>
</template>

<style scoped>
.st4 {
  position: static;
  flex-basis: 400px;
}
.upd,
.lsf,
.rt {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.st4 .ibody {
  gap: 16px;
  padding: 20px;
  overflow-y: auto;
}
.st4 .ibody > * {
  flex: none;
}
.kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}
.kpi {
  padding: 10px 12px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-ctl);
  background: var(--card);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.kpi b {
  font-size: 24px;
  line-height: 32px;
  font-weight: 700;
}
.kpi small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.kpi small.tx-ok {
  color: var(--ok-tx);
}
.kl {
  display: flex;
  align-items: center;
  gap: 6px;
}
.d-ok {
  color: var(--ok);
}
.d-neu {
  color: var(--neu);
}
.sbar {
  height: 8px;
  display: flex;
  gap: 2px;
}
.sbar i {
  display: block;
  height: 100%;
  border-radius: 4px;
  background: currentColor;
}
.acts {
  display: flex;
  gap: 8px;
}
.acts .btn {
  height: 36px;
}
.acts .btn-p {
  flex: 1;
}
.note,
.m0 {
  margin: 0;
}
.rmd {
  flex: 1;
  height: 36px;
  padding: 0 12px;
  align-items: center;
}
.rmd > svg {
  margin-top: 0;
}
.st4 .tabs {
  gap: 24px;
}
.tc {
  color: var(--ink3);
  font-weight: 400;
}
.lst {
  margin: -8px 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
}
.lsf {
  margin: -8px 0 0;
}
.ug,
.rr {
  width: 100%;
  min-height: 56px;
  padding: 8px 0;
  border: 0;
  border-bottom: 1px solid var(--hl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.ug:hover b {
  color: var(--link);
}
.ugt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.ugt b {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 20px;
  font-weight: 500;
}
.ugt b .num {
  font-size: 12px;
  font-weight: 400;
  color: var(--ink3);
}
.ugt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.rt {
  flex: none;
}
.ain {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ain svg {
  flex: none;
  margin-top: 2px;
}
</style>
