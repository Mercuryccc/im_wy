<script setup lang="ts">
/**
 * 转发：左边选会话（搜索时也找联系人），右边是已选的目标和要转发的内容；一次最多 9 个。
 * 每个目标单独成功或失败：全部成功就关掉，有没发出去的留在这里说明原因，可以只重试这些。
 * 原型只有菜单项，没有画这个弹窗（待确认）；外形同“发到会话”。
 */
import { computed, ref, watch } from 'vue'
import { ConvForwardMaxTargets, type ConvForwardRequest } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { toast } from '../im/notify'
import { avatarOf } from '../im/session'
import { createForward, createSummaryForward, searchTargets, type ForwardTarget } from './forward'

const props = defineProps<{
  convId: number
  msgIds: string[]
  mode: ConvForwardRequest['mode']
  title: string
  /** 转发的是会话总结：任务 ID，这时没有 msgIds。 */
  summaryTask?: string
  /** 要转发的内容，一句话。 */
  brief: string
}>()
/** sent：至少有一个目标发出去了。 */
const emit = defineEmits<{ close: []; sent: [] }>()

const keyword = ref('')
const picked = ref<ForwardTarget[]>([])
const ids = ref([...props.msgIds])
const badIds = ref<string[]>([])
const problem = ref('')
const busy = ref(false)
/** 有没发出去的目标时，换成结果。 */
const results = ref<Array<{ target: ForwardTarget; problem?: string }>>()
const send = props.summaryTask ? createSummaryForward(props.summaryTask) : createForward(props.convId, props.mode)

const list = computed(() => searchTargets(keyword.value))
const pickedKeys = computed(() => new Set(picked.value.map((t) => t.key)))
const full = computed(() => picked.value.length >= ConvForwardMaxTargets)
const failed = computed(() => results.value?.filter((r) => r.problem) ?? [])
/** 去掉不能转发的之后还剩几条。 */
const rest = computed(() => ids.value.filter((id) => !badIds.value.includes(id)))

// 有不能转发的消息时，换目标也没用，说明一直留着
watch(picked, () => {
  if (!badIds.value.length) problem.value = ''
})

function toggle(t: ForwardTarget): void {
  if (pickedKeys.value.has(t.key)) picked.value = picked.value.filter((p) => p.key !== t.key)
  else if (!full.value && !t.blocked) picked.value = [...picked.value, t]
}

function face(t: ForwardTarget): { id: number; avatar_ver?: number } | undefined {
  return t.shape === 'person' && t.userId ? { id: t.userId, avatar_ver: avatarOf(t.userId) } : undefined
}

async function submit(): Promise<void> {
  const before = results.value
  const targets = before ? failed.value.map((r) => r.target) : picked.value
  if (busy.value || !targets.length) return
  busy.value = true
  problem.value = ''
  const out = await send(ids.value, targets)
  busy.value = false
  badIds.value = out.badIds ?? []
  if (!out.results) {
    problem.value = out.problem ?? ''
    return
  }
  const now = new Map(out.results.map((r) => [r.target.key, r]))
  const all = before ? before.map((r) => now.get(r.target.key) ?? r) : out.results
  if (out.results.some((r) => !r.problem)) emit('sent')
  if (all.some((r) => r.problem)) {
    results.value = all
    return
  }
  toast(all.length === 1 ? `已转发给“${all[0]!.target.name}”` : `已转发给 ${all.length} 个会话`, 'ok')
  emit('close')
}

function dropBad(): void {
  ids.value = rest.value
  badIds.value = []
  void submit()
}
</script>

<template>
  <ImDialog
    :title="results ? '转发结果' : title"
    size="lg"
    :confirm-text="busy ? '正在转发…' : results ? '重试没发出去的' : problem ? '重试' : '转发'"
    :cancel-text="results ? '关闭' : '取消'"
    :disabled="results ? !failed.length : !picked.length || badIds.length > 0"
    :busy="busy"
    @cancel="!busy && emit('close')"
    @confirm="submit"
  >
    <template v-if="results">
      <p
        class="sum"
        role="status"
      >
        {{ results.length - failed.length }} 个已转发，{{ failed.length }} 个没有发出去
      </p>
      <ul class="res">
        <li
          v-for="r in results"
          :key="r.target.key"
        >
          <ImFace
            :name="r.target.name"
            :size="32"
            :shape="r.target.shape"
            :user="face(r.target)"
            aria-hidden="true"
          />
          <span class="ell crn">{{ r.target.name }}</span>
          <span
            class="why"
            :class="r.problem ? 'tx-bad' : 'tx-ok'"
          >{{ r.problem ?? '已转发' }}</span>
        </li>
      </ul>
    </template>
    <div
      v-else
      class="cols"
    >
      <div class="pick">
        <label class="ipt ipw">
          <ImIcon
            name="search"
            :size="16"
          />
          <input
            v-model="keyword"
            type="search"
            placeholder="搜索会话或联系人"
            aria-label="搜索会话或联系人"
          >
        </label>
        <div
          class="cs"
          role="group"
          aria-label="会话和联系人"
        >
          <label
            v-for="t in list"
            :key="t.key"
            class="ck cr"
          >
            <ImFace
              :name="t.name"
              :size="32"
              :shape="t.shape"
              :user="face(t)"
              aria-hidden="true"
            />
            <span class="crn">
              <span class="ell">{{ t.name }}</span>
              <small
                v-if="t.blocked || t.sub"
                class="ell"
                :title="t.blocked"
              >{{ t.blocked ?? t.sub }}</small>
            </span>
            <input
              type="checkbox"
              :checked="pickedKeys.has(t.key)"
              :disabled="busy || !!t.blocked || (full && !pickedKeys.has(t.key))"
              @change="toggle(t)"
            ><i />
          </label>
          <p
            v-if="!list.length"
            class="none"
          >
            没有找到会话或联系人
          </p>
        </div>
      </div>
      <div class="side">
        <div class="sh">
          <b>已选</b>
          <span class="num">{{ picked.length }} / {{ ConvForwardMaxTargets }}</span>
          <span
            v-if="full"
            class="tx-warn"
          >最多 {{ ConvForwardMaxTargets }} 个</span>
        </div>
        <ul class="chosen">
          <li
            v-for="t in picked"
            :key="t.key"
          >
            <ImFace
              :name="t.name"
              :size="24"
              :shape="t.shape"
              :user="face(t)"
              aria-hidden="true"
            />
            <span class="ell crn">{{ t.name }}</span>
            <button
              type="button"
              class="ib sm"
              :aria-label="`移除${t.name}`"
              :disabled="busy"
              @click="toggle(t)"
            >
              <ImIcon
                name="close"
                :size="14"
              />
            </button>
          </li>
          <li
            v-if="!picked.length"
            class="help"
          >
            还没有选择会话
          </li>
        </ul>
        <p class="brief">
          <span>{{ brief }}</span>
        </p>
      </div>
    </div>
    <p
      v-if="problem"
      class="prob tx-bad"
      role="alert"
    >
      {{ problem }}
      <button
        v-if="badIds.length && rest.length"
        type="button"
        class="btn btn-sm"
        @click="dropBad"
      >
        去掉这 {{ badIds.length }} 条，转发其余 {{ rest.length }} 条
      </button>
    </p>
  </ImDialog>
</template>

<style scoped>
.cols {
  height: 376px;
  display: flex;
  gap: 24px;
}
.pick {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.cs {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.cr {
  flex: none;
  height: 48px;
  padding: 0 12px;
  border-radius: var(--r-ctl);
  gap: 12px;
}
.cr:hover {
  background: var(--hv);
}
/* 不能选的也要看得清名字和原因 */
.cr:has(input:disabled) {
  color: var(--ink3);
}
.crn {
  flex: 1;
  min-width: 0;
}
.crn .ell,
.crn small {
  display: block;
}
.crn small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.none {
  margin: auto;
  font-size: 13px;
  color: var(--ink3);
}
.side {
  width: 216px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.sh {
  height: 36px;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.sh b {
  font-weight: 500;
  color: var(--ink);
}
.chosen,
.res {
  margin: 0;
  padding: 0;
  list-style: none;
  overflow-y: auto;
}
.chosen {
  flex: 1;
  min-height: 0;
}
.chosen li {
  height: 32px;
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--ink);
}
.chosen li.help {
  color: var(--ink3);
}
.brief {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--r-ctl);
  background: var(--gs);
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
/* 截断写在里面一层：写在有内边距的那层，第 4 行会从下边露出一截 */
.brief span {
  overflow: hidden;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
}
.sum,
.prob {
  margin: 0;
}
.prob {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
}
.res {
  max-height: 400px;
}
.res li {
  height: 48px;
  display: flex;
  align-items: center;
  gap: 12px;
  color: var(--ink);
}
.why {
  max-width: 60%;
  font-size: 13px;
  line-height: 20px;
}
</style>
