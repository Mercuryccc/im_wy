<script setup lang="ts">
/** 操作日志的查询条件（原型 AdminAudit 的查询条件卡片）：填好以后点“查询”才查，每查一次服务端都会记一条日志。 */
import type { AuditAction, UserRef } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { listActions } from '../../api/audit'
import { FilterBar, failResult } from '../../components/common'
import PeoplePicker from '../org/PeoplePicker.vue'
import { ROLES, blank, isPeople, type LogFilter } from './logs'

const props = defineProps<{ loading: boolean }>()
const emit = defineEmits<{ search: [] }>()
const filter = defineModel<LogFilter>({ required: true })

const actions = ref<AuditAction[]>([])
const getting = ref(false)
/** 按模块分组，每组第一项是整个模块。 */
const groups = computed(() => {
  const out = new Map<string, { label: string; prefix: string; items: AuditAction[] }>()
  for (const a of actions.value) {
    const prefix = `${a.action.split('.')[0]}.`
    if (!out.has(prefix)) out.set(prefix, { label: a.module, prefix, items: [] })
    out.get(prefix)!.items.push(a)
  }
  return [...out.values()]
})
/** 打开页面时取一次；没取到的，点开下拉框再取。 */
async function load(): Promise<void> {
  if (getting.value || actions.value.length) return
  getting.value = true
  try {
    actions.value = await listActions()
  } catch (e) {
    failResult(e)
  } finally {
    getting.value = false
  }
}
onMounted(load)

/** 系统、运维、应用不是人：换成或换掉这些身份时，原来的账号对不上了。 */
function setRole(role: string): void {
  if (!isPeople(role) || !isPeople(filter.value.role)) filter.value.people = []
  filter.value.role = role
}
function reset(): void {
  filter.value = blank()
  emit('search')
}
/** 输入法选字时按的回车不算；按住不放、上一次还没查完的也不算：每查一次都会写一条日志。 */
function onEnter(e: Event): void {
  const { isComposing, repeat } = e as KeyboardEvent
  if (!isComposing && !repeat && !props.loading) emit('search')
}
/** 对象说明只写到人或空间，查的其实可能只是其中一个终端或文件，所以编号也写上。 */
const targetText = computed(() => {
  const t = filter.value.target
  return t ? [...new Set([t.label, t.key])].join(' ') : ''
})
const future = (d: Date): boolean => d.getTime() > Date.now()
const ago = (days: number) => (): [Date, Date] => {
  const now = new Date()
  return [new Date(now.getFullYear(), now.getMonth(), now.getDate() - days), now]
}
const shortcuts = [{ text: '今天', value: ago(0) }, { text: '最近 7 天', value: ago(6) }, { text: '最近 30 天', value: ago(29) }]
/** 日历左右两个月：打开时是上个月和这个月，不是这个月和还没到的下个月。 */
const lastMonth = ((now) => new Date(now.getFullYear(), now.getMonth() - 1, 1))(new Date())
const setPeople = (v: UserRef[]): void => void (filter.value.people = v)
</script>

<template>
  <FilterBar
    :loading="loading"
    @submit="emit('search')"
    @reset="reset"
  >
    <div
      class="field"
      style="width: 200px"
    >
      <span>账号</span>
      <PeoplePicker
        :model-value="filter.people"
        label="账号"
        :placeholder="isPeople(filter.role) ? '姓名或工号' : '这种身份不用选人'"
        :disabled="!isPeople(filter.role)"
        single
        everyone
        @update:model-value="setPeople"
      />
    </div>
    <div
      class="field"
      style="width: 136px"
    >
      <span>角色</span>
      <el-select
        :model-value="filter.role"
        aria-label="角色"
        :empty-values="[null, undefined]"
        @update:model-value="setRole"
      >
        <el-option
          label="全部角色"
          value=""
        />
        <el-option
          v-for="(label, key) in ROLES"
          :key="key"
          :label="label"
          :value="key"
        />
      </el-select>
    </div>
    <div
      class="field"
      style="width: 232px"
    >
      <span>操作</span>
      <el-select
        v-model="filter.action"
        aria-label="操作"
        filterable
        :empty-values="[null, undefined]"
        :loading="getting"
        @visible-change="(open: boolean) => open && load()"
      >
        <el-option
          label="全部操作"
          value=""
        />
        <el-option
          v-if="!actions.length"
          label="操作列表没有取到，请重新点开"
          value="-"
          disabled
        />
        <el-option-group
          v-for="g in groups"
          :key="g.prefix"
          :label="g.label"
        >
          <el-option
            :label="`${g.label}：全部`"
            :value="g.prefix"
          />
          <el-option
            v-for="a in g.items"
            :key="a.action"
            :label="a.label"
            :value="a.action"
          />
        </el-option-group>
      </el-select>
    </div>
    <div
      class="field"
      style="width: 256px"
    >
      <span>时间</span>
      <el-date-picker
        v-model="filter.days"
        type="daterange"
        range-separator="至"
        start-placeholder="开始日期"
        end-placeholder="结束日期"
        :disabled-date="future"
        :shortcuts="shortcuts"
        :default-value="lastMonth"
        unlink-panels
      />
    </div>
    <div
      class="field"
      style="width: 200px"
    >
      <span>关键词</span>
      <el-input
        v-model="filter.q"
        placeholder="对象或说明里的文字"
        aria-label="关键词"
        maxlength="100"
        clearable
        @keydown.enter="onEnter"
      />
    </div>
    <div
      class="field"
      style="width: 152px"
    >
      <span>来源 IP</span>
      <el-input
        v-model="filter.ip"
        placeholder="完整的地址"
        aria-label="来源 IP"
        clearable
        @keydown.enter="onEnter"
      />
    </div>
    <div
      v-if="filter.target"
      class="field"
    >
      <span>对象</span>
      <el-tag
        class="target"
        type="info"
        closable
        disable-transitions
        :title="targetText"
        @close="filter.target = undefined"
      >
        {{ targetText }}
      </el-tag>
    </div>
  </FilterBar>
</template>

<style scoped>
.field { display: flex; flex-direction: column; gap: 6px; }
.field > span { font-size: 13px; line-height: 20px; font-weight: 500; color: var(--ink2); }
.target { height: 32px; max-width: 320px; }
.target :deep(.el-tag__content) { overflow: hidden; text-overflow: ellipsis; }
.field :deep(.el-date-editor) { width: 100%; box-sizing: border-box; }
</style>
