<script setup lang="ts">
/**
 * 群机器人全局设置（原型 AdminApps“群机器人”页签上面的卡片）。开关点了就生效，范围要点保存。
 * 保存接口整份替换：先取最新的，只换掉自己改的那一项（见 api/merge.ts）。
 */
import type { RobotSettings } from '@im/protocol'
import { computed, onMounted, ref, shallowRef } from 'vue'
import { reasonOf } from '../../api/http'
import { changedByOthers, merge, type Merged } from '../../api/merge'
import { getRobotSettings, putRobotSettings } from '../../api/open'
import { AdminCard, SegButtons, confirmDanger, failResult, okResult } from '../../components/common'
import DeptPicker from '../org/DeptPicker.vue'
import SettingRow from '../org/SettingRow.vue'
import type { DeptStore } from '../org/useDepts'
import { dropGone } from './draft'

interface Form {
  enabled: boolean
  range: { all: boolean; dept_ids: number[] }
}

const props = defineProps<{ store: DeptStore }>()
const RANGES = [{ key: true, label: '所有群' }, { key: false, label: '指定部门的群' }] as const
const NAMES: Record<keyof Form, string> = { enabled: '允许添加群机器人', range: '哪些群可以用' }
const GONE = '选的部门有的已经删除，请重新选'

const saved = shallowRef<RobotSettings>()
const form = ref<Form>()
const busy = ref(false)

/** 选部门的先后不算修改；所有群都可以用时，选过的部门不算。 */
const tidy = ({ enabled, range }: Form): Form => ({ enabled, range: { all: range.all, dept_ids: range.all ? [] : [...range.dept_ids].sort((a, b) => a - b) } })
const toForm = (s: RobotSettings): Form => tidy({ enabled: s.enabled, range: { all: s.scope === 'all', dept_ids: s.dept_ids } })
const compare = (latest: RobotSettings): Merged<Form> => merge(toForm(saved.value!), tidy(form.value!), toForm(latest))
const dirty = computed(() => !!saved.value && !!compare(saved.value).patch)

/** 换成最新的：正在改的留着，两边都改了的用最新的并说明；返回有没有冲突。 */
function sync(latest: RobotSettings): boolean {
  const merged = saved.value ? compare(latest) : undefined
  saved.value = latest
  form.value = merged?.next ?? toForm(latest)
  if (merged?.clash.length) failResult(changedByOthers('群机器人设置', merged, (k) => NAMES[k]))
  return !merged?.clash.length
}

async function run(work: () => Promise<void>): Promise<void> {
  busy.value = true
  try {
    await work()
  } catch (e) {
    const reason = reasonOf(e, { 'dept_ids.required': '至少选一个部门', 'dept_ids.not_found': GONE })
    failResult((reason === GONE && (await dropGone(form.value!.range, saved.value!.dept_ids, props.store))) || reason)
  } finally {
    busy.value = false
  }
}
const load = (): Promise<void> => run(async () => void sync(await getRobotSettings()))
onMounted(load)

/** 取最新的，换掉改的那一项再提交；别人也改了这一项时不提交。 */
const put = (change: Partial<Form>, done: string): Promise<void> => run(async () => {
  const latest = await getRobotSettings()
  if (!sync(latest)) return
  const { enabled, range } = { ...toForm(latest), ...change }
  sync(await putRobotSettings({ enabled, scope: range.all ? 'all' : 'depts', dept_ids: range.dept_ids }))
  okResult(done)
})

async function toggle(): Promise<void> {
  const on = !saved.value!.enabled
  if (!on && !(await confirmDanger('关闭后，所有群机器人立即停止推送，也不能再添加。', { title: '关闭群机器人', detail: '已有的配置都保留；重新开启后按各自的状态恢复。', confirmText: '全部停止' }))) return
  await put({ enabled: on }, on ? '群机器人已开启，按各自的状态恢复推送' : '群机器人已全部停止推送')
}

async function saveRange(): Promise<void> {
  const [old, { range }] = [toForm(saved.value!).range, tidy(form.value!)]
  if (!range.all && !range.dept_ids.length) return failResult('至少选一个部门')
  const narrower = !range.all && (old.all || old.dept_ids.some((id) => !range.dept_ids.includes(id)))
  if (narrower && !(await confirmDanger('只允许选中部门的群使用群机器人？', { title: '缩小范围', detail: '其他群里的机器人立即停止推送，也不能再添加；已有的配置都保留。', confirmText: '保存' }))) return
  await put({ range }, '范围已保存，立即生效')
}
</script>

<template>
  <AdminCard>
    <div
      v-if="!form || !saved"
      v-loading="busy"
      class="empty"
    >
      <template v-if="!busy">
        群机器人设置没有取到
        <el-button @click="load">
          重新加载
        </el-button>
      </template>
    </div>
    <template v-else>
      <SettingRow
        title="允许群主和群管理员添加群机器人"
        desc="关闭后所有群机器人停止推送，已有配置保留。"
        :warn="saved.enabled ? undefined : '群机器人已全部停止推送，配置都还在；重新开启后按各自的状态恢复。'"
      >
        <span class="state">{{ saved.enabled ? '已开启' : '已关闭' }}</span>
        <el-switch
          :model-value="saved.enabled"
          :disabled="busy"
          aria-label="允许群主和群管理员添加群机器人"
          @change="toggle"
        />
      </SettingRow>
      <SettingRow
        :title="NAMES.range"
        desc="部门群看是哪个部门的群，其他群看群主的主部门；含下级部门。"
      >
        <SegButtons
          v-model="form.range.all"
          :options="RANGES"
          :label="NAMES.range"
        />
        <div
          v-if="!form.range.all"
          class="depts"
        >
          <DeptPicker
            v-model="form.range.dept_ids"
            :store="store"
            :known="saved.depts?.map((d) => ({ id: d.id, name: d.name || '已删除的部门' }))"
            multiple
            placeholder="选择部门，含下级部门"
            label="可以用群机器人的部门"
          />
        </div>
        <el-button
          v-if="dirty"
          type="primary"
          :loading="busy"
          @click="saveRange"
        >
          保存范围
        </el-button>
      </SettingRow>
    </template>
  </AdminCard>
</template>

<style scoped>
.empty { min-height: 130px; display: flex; align-items: center; justify-content: center; gap: 12px; color: var(--ink3); }
.state { font-size: 13px; line-height: 20px; color: var(--ink2); }
.depts { width: 360px; }
</style>
