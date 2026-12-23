<script setup lang="ts">
/**
 * 资料字段可见范围（原型 AdminVisibility 最下面的卡片）：每个字段对全员的范围，以及对个别人的单独设置。
 * 保存接口整份替换，所以按“字段 → 每个人的范围”和最新的合并（见 api/merge.ts），别人刚加的不会丢。
 * 放宽范围要先确认：能改回来，但看过的人已经看到了。
 */
import { ApiError } from '@im/core'
import type { AdminFieldOverride, AdminFieldVisibilityList, UserRef } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { changedByOthers, merge } from '../../api/merge'
import { getFields, putFields } from '../../api/visibility'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import PeoplePicker from './PeoplePicker.vue'
import PersonCell from './PersonCell.vue'
import { people } from './rules'

const OVERRIDES_MAX = 200
const FIELDS: Record<string, string> = { phone: '手机号', extension: '分机', office: '办公室' }
const nameOf = (f: string): string => FIELDS[f] ?? f
const SCOPES = [{ value: 'all', label: '全员' }, { value: 'same_dept', label: '仅本部门' }, { value: 'nobody', label: '不公开' }]
const scopeName = (v: string): string => SCOPES.find((s) => s.value === v)?.label ?? v
const columns: ColumnDef[] = [
  { prop: 'field', label: '字段', width: 200, slot: true },
  { prop: 'scope', label: '可见范围', width: 280, slot: true, tooltip: false },
  { prop: 'note', label: '单独设置', minWidth: 240, slot: true },
  { prop: 'ops', label: '操作', width: 128, align: 'right', slot: true, tooltip: false },
]

const data = ref<AdminFieldVisibilityList>({ items: [], overrides: [] })
const loading = ref(false)
const failed = ref(false)
/** 正在改单独设置的字段，和还没保存的名单。 */
const field = ref('')
const draft = ref<AdminFieldOverride[]>([])

const refOf = (o: AdminFieldOverride): UserRef => ({ id: o.user_id, display_name: o.display_name ?? `人员 ${o.user_id}` })
const note = (f: string): string =>
  SCOPES.map((s) => ({ s, list: data.value.overrides.filter((o) => o.field === f && o.scope === s.value) }))
    .filter((g) => g.list.length)
    .map((g) => `${people(g.list.map(refOf))}：${g.s.label}`)
    .join('；')
const room = computed(() => OVERRIDES_MAX - data.value.overrides.filter((o) => o.field !== field.value).length - draft.value.length)

async function run(work: () => Promise<void>): Promise<boolean> {
  loading.value = true
  try {
    await work()
    return true
  } catch (e) {
    failResult(e)
    return false
  } finally {
    loading.value = false
  }
}
async function load(): Promise<boolean> {
  const ok = await run(async () => void (data.value = await getFields()))
  failed.value = !ok && !data.value.items.length
  return ok
}
onMounted(load)

/** 一个字段的设置：ALL 是对全员的范围，其余是“人员 ID → 范围”。 */
type Scopes = Record<string, string>
const ALL = 'all'
const scopesOf = (d: AdminFieldVisibilityList, f: string): Scopes => ({
  [ALL]: d.items.find((i) => i.field === f)?.scope ?? 'all', ...Object.fromEntries(d.overrides.filter((o) => o.field === f).map((o) => [o.user_id, o.scope])),
})
const listOf = (f: string, scopes: Scopes, names: Map<number, string | undefined>): AdminFieldOverride[] =>
  Object.entries(scopes).filter(([id]) => id !== ALL).map(([id, scope]) => ({ user_id: Number(id), display_name: names.get(Number(id)), field: f, scope }))

/** 有人能看到更多了：说清楚谁会看到什么，确认后才保存。 */
async function confirmWider(f: string, base: Scopes, mine: Scopes, names: Map<number, string | undefined>): Promise<boolean> {
  const rank = (s: Scopes, id: string): number => SCOPES.findIndex((x) => x.value === (s[id] ?? s[ALL]))
  const wider = (id: string): boolean => rank(mine, id) < rank(base, id)
  const lines = wider(ALL) ? [mine[ALL] === 'all' ? `改完后全单位都能看到所有人的${nameOf(f)}` : `改完后同在一个部门的人能互相看到${nameOf(f)}`] : []
  const users = [...new Set([...Object.keys(base), ...Object.keys(mine)])].filter((id) => id !== ALL && base[id] !== mine[id] && wider(id))
  for (const [scope, who] of [['all', '全单位'], ['same_dept', '和他同部门的人']]) {
    const list = users.filter((id) => (mine[id] ?? mine[ALL]) === scope).map((id) => ({ id: Number(id), display_name: names.get(Number(id)) ?? `人员 ${id}` }))
    if (list.length) lines.push(`改完后${who}都能看到${people(list, 10)}的${nameOf(f)}`)
  }
  if (!lines.length) return true
  return confirmDanger(`${lines.join('；')}。`, {
    title: '放宽可见范围', confirmText: '确认放宽',
    detail: `${wider(ALL) && Object.keys(mine).length > 1 ? '单独设置过的人仍按单独设置。' : ''}以后可以改回来，但看过的人已经看到了。该操作会写入操作日志。`,
  })
}

/** 保存一个字段的设置；别人刚改了同一项时不提交，换成最新的，返回合并后的结果供接着改。 */
async function save(f: string, mine: Scopes, done: string): Promise<{ saved: boolean; next?: Scopes }> {
  const base = scopesOf(data.value, f)
  const names = new Map([...data.value.overrides, ...draft.value].map((o) => [o.user_id, o.display_name]))
  if (!(await confirmWider(f, base, mine, names))) return { saved: false }
  let result: { saved: boolean; next?: Scopes } = { saved: false }
  await run(async () => {
    const latest = await getFields()
    for (const o of latest.overrides) names.set(o.user_id, o.display_name)
    const now = scopesOf(latest, f)
    const merged = merge(base, mine, now)
    const { next, clash } = merged
    // 对全员的范围变了，刚才确认的“谁能看到”也就不准了
    if (clash.length || now[ALL] !== base[ALL]) {
      data.value = latest
      result = { saved: false, next }
      return failResult(changedByOthers(`${nameOf(f)}的可见范围`, merged, (k) => (k === ALL ? '对全员的范围' : (names.get(Number(k)) ?? `人员 ${k}`))))
    }
    const overrides = [...latest.overrides.filter((o) => o.field !== f), ...listOf(f, next, names)]
    if (overrides.length > OVERRIDES_MAX) throw new ApiError(0, 'too_many', `三个字段合计最多单独设置 ${OVERRIDES_MAX} 条，请移除几条再保存`)
    data.value = await putFields({ items: latest.items.map((i) => (i.field === f ? { ...i, scope: next[ALL]! } : i)), overrides })
    result = { saved: true }
    okResult(done)
  })
  return result
}

const setScope = (f: string, scope: string): Promise<unknown> => save(f, { ...scopesOf(data.value, f), [ALL]: scope }, `${nameOf(f)}的可见范围已改为“${scopeName(scope)}”`)

/** 名单从最新的设置开始改。 */
async function open(f: string): Promise<void> {
  if (!(await load())) return
  field.value = f
  draft.value = data.value.overrides.filter((o) => o.field === f).map((o) => ({ ...o }))
}
function add(list: UserRef[]): void {
  const u = list.at(-1)
  if (!u || draft.value.some((o) => o.user_id === u.id)) return
  draft.value = [...draft.value, { user_id: u.id, display_name: u.display_name, field: field.value, scope: 'nobody' }]
}
async function saveOverrides(): Promise<void> {
  const f = field.value
  const mine = { [ALL]: scopesOf(data.value, f)[ALL]!, ...Object.fromEntries(draft.value.map((o) => [o.user_id, o.scope])) }
  const { saved, next } = await save(f, mine, `${nameOf(f)}的单独设置已保存`)
  if (saved) field.value = ''
  else if (next) draft.value = listOf(f, next, new Map([...draft.value, ...data.value.overrides].map((o) => [o.user_id, o.display_name])))
}
</script>

<template>
  <AdminCard
    title="资料字段可见范围"
    sub="人能看到，但个别字段只对部分人显示；范围外显示“按单位规定不公开”"
  >
    <AdminTable
      :columns="columns"
      :rows="data.items"
      :loading="loading"
      :empty-text="failed ? '可见范围没有取到' : undefined"
      row-key="field"
      class="fields"
    >
      <template
        v-if="failed && !loading"
        #actions
      >
        <div class="retry">
          <el-button @click="load">
            重新加载
          </el-button>
        </div>
      </template>
      <template #cell-field="{ row }">
        <b class="name">{{ nameOf(row.field) }}</b>
      </template>
      <template #cell-scope="{ row }">
        <el-select
          :model-value="row.scope"
          :aria-label="`${nameOf(row.field)}可见范围`"
          :disabled="loading"
          style="width: 220px"
          @change="(v: string) => setScope(row.field, v)"
        >
          <el-option
            v-for="s in SCOPES"
            :key="s.value"
            v-bind="s"
          />
        </el-select>
      </template>
      <template #cell-note="{ row }">
        <span class="soft">{{ note(row.field) || '—' }}</span>
      </template>
      <template #cell-ops="{ row }">
        <el-button
          link
          type="primary"
          :disabled="loading"
          @click="open(row.field)"
        >
          单独设置
        </el-button>
      </template>
    </AdminTable>
    <template #foot>
      <span class="tip"><MenuIcon
        name="info"
        :size="14"
      />“仅本部门”是和他同在一个部门的人，不含上级和下级部门；“不公开”只有本人能看到。修改后写入操作日志。</span>
    </template>

    <el-dialog
      :model-value="!!field"
      :title="`单独设置${nameOf(field)}的可见范围`"
      width="480px"
      align-center
      append-to-body
      destroy-on-close
      :close-on-click-modal="false"
      :before-close="(done: () => void) => loading || done()"
      @update:model-value="field = ''"
    >
      <p class="lead">
        名单里的人按这里的范围显示，不看上面对全员的设置。
      </p>
      <PeoplePicker
        v-if="room > 0"
        :model-value="[]"
        label="添加人员"
        placeholder="输入姓名或工号，添加人员"
        :disabled="loading"
        @update:model-value="add"
      />
      <p
        v-else
        class="lead"
      >
        三个字段合计最多单独设置 {{ OVERRIDES_MAX }} 条，已经满了。
      </p>
      <ul
        class="list"
        :inert="loading || undefined"
      >
        <li
          v-for="o in draft"
          :key="o.user_id"
        >
          <PersonCell :name="refOf(o).display_name" />
          <el-select
            v-model="o.scope"
            :aria-label="`${refOf(o).display_name}的可见范围`"
            style="width: 120px"
          >
            <el-option
              v-for="s in SCOPES"
              :key="s.value"
              v-bind="s"
            />
          </el-select>
          <el-button
            link
            :aria-label="`移除${refOf(o).display_name}`"
            @click="draft = draft.filter((x) => x !== o)"
          >
            <MenuIcon
              name="close"
              :size="14"
            />
          </el-button>
        </li>
        <li
          v-if="!draft.length"
          class="none"
        >
          没有单独设置的人
        </li>
      </ul>
      <template #footer>
        <el-button
          :disabled="loading"
          @click="field = ''"
        >
          取消
        </el-button>
        <el-button
          type="primary"
          :loading="loading"
          @click="saveOverrides"
        >
          保存
        </el-button>
      </template>
    </el-dialog>
  </AdminCard>
</template>

<style scoped>
.fields :deep(.el-table td.el-table__cell) { height: 60px; }
.retry { padding-bottom: 24px; text-align: center; }
.name { font-weight: 500; }
.soft { color: var(--ink2); }
.tip { display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.lead { margin: 0 0 12px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.list { max-height: 320px; margin: 12px 0 0; padding: 0; overflow: auto; list-style: none; }
.list li { min-height: 48px; display: flex; align-items: center; gap: 8px; border-top: 1px solid var(--hl); }
.list li > :first-child { flex: 1; }
.none { justify-content: center; font-size: 13px; color: var(--ink3); text-align: center; }
</style>
