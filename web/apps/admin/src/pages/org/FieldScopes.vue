<script setup lang="ts">
/**
 * 资料字段可见范围（原型 AdminVisibility 最下面的卡片）：每个字段对全员的范围，以及对个别人的单独设置。
 * 保存接口整体替换，所以每次先取最新的再改，免得盖掉别人刚做的修改。
 */
import type { AdminFieldOverride, AdminFieldVisibilityList, UserRef } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { getFields, putFields } from '../../api/visibility'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, failResult, okResult, type ColumnDef } from '../../components/common'
import PeoplePicker from './PeoplePicker.vue'
import PersonCell from './PersonCell.vue'
import { people } from './rules'

const OVERRIDES_MAX = 200
const FIELDS: Record<string, string> = { phone: '手机号', extension: '分机', office: '办公室' }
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

async function run(work: () => Promise<AdminFieldVisibilityList>, done = ''): Promise<boolean> {
  loading.value = true
  try {
    data.value = await work()
    if (done) okResult(done)
    return true
  } catch (e) {
    failResult(e)
    return false
  } finally {
    loading.value = false
  }
}
onMounted(() => run(getFields))

const change = (edit: (d: AdminFieldVisibilityList) => AdminFieldVisibilityList, done: string): Promise<boolean> => run(async () => putFields(edit(await getFields())), done)

const setScope = (f: string, scope: string): Promise<boolean> =>
  change((d) => ({ ...d, items: d.items.map((i) => (i.field === f ? { ...i, scope } : i)) }), `${FIELDS[f] ?? f}的可见范围已改为“${scopeName(scope)}”`)

function open(f: string): void {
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
  if (await change((d) => ({ ...d, overrides: [...d.overrides.filter((o) => o.field !== f), ...draft.value] }), `${FIELDS[f] ?? f}的单独设置已保存`)) field.value = ''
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
      row-key="field"
      class="fields"
    >
      <template #cell-field="{ row }">
        <b class="name">{{ FIELDS[row.field] ?? row.field }}</b>
      </template>
      <template #cell-scope="{ row }">
        <el-select
          :model-value="row.scope"
          :aria-label="`${FIELDS[row.field] ?? row.field}可见范围`"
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
      :title="`单独设置${FIELDS[field] ?? ''}的可见范围`"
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
        @update:model-value="add"
      />
      <p
        v-else
        class="lead"
      >
        三个字段合计最多单独设置 {{ OVERRIDES_MAX }} 条，已经满了。
      </p>
      <ul class="list">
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
.name { font-weight: 500; }
.soft { color: var(--ink2); }
.tip { display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.lead { margin: 0 0 12px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.list { max-height: 320px; margin: 12px 0 0; padding: 0; overflow: auto; list-style: none; }
.list li { min-height: 48px; display: flex; align-items: center; gap: 8px; border-top: 1px solid var(--hl); }
.list li > :first-child { flex: 1; }
.none { justify-content: center; font-size: 13px; color: var(--ink3); text-align: center; }
</style>
