<script setup lang="ts">
/** 通讯录可见性规则（原型 AdminVisibility）：默认全员可见，这里维护例外；只有系统管理员能进。 */
import type { AdminVisibilityRule } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { reasonOf } from '../../api/http'
import { deleteRule, listRules, updateRule } from '../../api/visibility'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminPage, AdminTable, StatusTag, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import FieldScopes from './FieldScopes.vue'
import RuleForm from './RuleForm.vue'
import RulePreview from './RulePreview.vue'
import { RULE_ERRORS, kindOf, ruleEffect, ruleObject } from './rules'
import { useDepts } from './useDepts'

const store = useDepts()
const rules = ref<AdminVisibilityRule[]>([])
const loading = ref(false)
/** 取到过一次规则；没取到之前不能说“没有例外规则”。 */
const loaded = ref(false)
/** 正在处理的规则。 */
const busy = ref(0)
const editing = ref<AdminVisibilityRule>()
const form = ref<HTMLElement>()

const summary = computed(() => (!loaded.value ? '' : rules.value.length ? `${rules.value.length} 条，${rules.value.filter((r) => r.enabled).length} 条启用` : '没有例外规则'))
const columns: ColumnDef[] = [
  { prop: 'kind', label: '类型', width: 148, slot: true },
  { prop: 'object', label: '对象', width: 240, slot: true },
  { prop: 'effect', label: '效果', minWidth: 280, slot: true },
  { prop: 'enabled', label: '状态', width: 120, slot: true },
  { prop: 'ops', label: '操作', width: 184, align: 'right', fixed: 'right', slot: true, tooltip: false },
]

async function load(): Promise<void> {
  loading.value = true
  try {
    rules.value = await listRules()
    loaded.value = true
  } catch (e) {
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(() => {
  void load()
  void store.load().then(() => store.error.value && failResult(store.error.value))
})

/** 编辑、停用、删除都从最新的规则开始；列表可能是很久以前取的。部门也一起取：规则里可能有刚建的部门。 */
async function latest(r: AdminVisibilityRule): Promise<AdminVisibilityRule | undefined> {
  busy.value = r.id
  try {
    ;[rules.value] = await Promise.all([listRules(), store.load()])
    const found = rules.value.find((x) => x.id === r.id)
    if (!found) failResult('这条规则已被别人删除')
    return found
  } catch (e) {
    failResult(e)
    return undefined
  } finally {
    busy.value = 0
  }
}

async function edit(r: AdminVisibilityRule): Promise<void> {
  const now = await latest(r)
  if (!now) return
  editing.value = now
  form.value?.scrollIntoView?.({ behavior: 'smooth', block: 'center' })
}

async function run(r: AdminVisibilityRule, work: () => Promise<unknown>, done: string): Promise<void> {
  busy.value = r.id
  try {
    await work()
    okResult(done)
  } catch (e) {
    failResult(reasonOf(e, { ...RULE_ERRORS, 'dept_ids.nested': '两个部门现在是上下级，不能互相隔离，请先编辑或删除这条规则' }))
  } finally {
    busy.value = 0
  }
  if (editing.value?.id === r.id) editing.value = undefined
  await load() // 出错也重新取：可能别人刚改过、删过
}

/** 停用和删除都会让藏起来的人和部门重新出现，先确认。 */
async function stop(old: AdminVisibilityRule, remove: boolean): Promise<void> {
  const r = await latest(old)
  if (!r) return
  const verb = remove ? '删除' : '停用'
  const name = `${kindOf(r).label} · ${ruleObject(r)}`
  const effect = r.enabled ? `${verb}后立即失效：${name} 不再生效，相关人员恢复可见；仍被其他启用中的规则限制的除外。` : `${name} 已停用，${verb}后可见范围不变。`
  const ok = await confirmDanger(effect, {
    title: `${verb}规则`,
    detail: remove ? '删除后不能恢复，要用时重新新增。该操作会写入操作日志。' : '以后可以再启用。该操作会写入操作日志。',
    confirmText: `${verb}规则`,
  })
  if (ok) await run(r, () => (remove ? deleteRule(r.id) : updateRule(r.id, { enabled: false })), `规则已${verb}`)
}
const start = (r: AdminVisibilityRule): Promise<void> => run(r, () => updateRule(r.id, { enabled: true }), '规则已启用，1 分钟内在各终端生效')

function saved(rule?: AdminVisibilityRule): void {
  if (editing.value?.id === rule?.id) editing.value = undefined
  void load()
}
</script>

<template>
  <AdminPage
    title="通讯录可见性规则"
    desc="默认全员可见。下面的规则是例外，用来隔离部门或隐藏指定人员。"
  >
    <AdminCard padded>
      <div class="default">
        <span class="icon"><MenuIcon
          name="users"
          :size="20"
        /></span>
        <div class="text">
          <b>默认：全员可见</b>
          <span>任何人都能在通讯录里搜索到任何人，并直接发起单聊。</span>
          <span>同在一个群里时，群消息不受这些规则影响；从群成员列表发起单聊时，仍按规则判断。</span>
        </div>
        <StatusTag
          kind="ok"
          text="生效中"
        />
      </div>
    </AdminCard>

    <AdminCard
      title="例外规则"
      :sub="summary"
    >
      <template #head>
        <span class="tip"><MenuIcon
          name="info"
          :size="14"
        />修改后 1 分钟内在各终端生效，并写入操作日志</span>
      </template>
      <AdminTable
        :columns="columns"
        :rows="rules"
        :loading="loading"
        :empty-text="loaded ? '没有例外规则，所有人互相可见。需要隔离部门或隐藏人员时，在下方新增规则。' : '规则没有取到'"
      >
        <template
          v-if="!loaded && !loading"
          #actions
        >
          <div class="retry">
            <el-button @click="load">
              重新加载
            </el-button>
          </div>
        </template>
        <template #cell-kind="{ row }">
          <span class="kind"><MenuIcon
            :name="kindOf(row).icon"
            :size="16"
          />{{ kindOf(row).label }}</span>
        </template>
        <template #cell-object="{ row }">
          <b class="object">{{ ruleObject(row) }}</b>
        </template>
        <template #cell-effect="{ row }">
          <span class="soft">{{ ruleEffect(row) }}</span>
        </template>
        <template #cell-enabled="{ row }">
          <StatusTag v-bind="row.enabled ? { kind: 'ok', text: '启用' } : { kind: 'neutral', text: '已停用' }" />
        </template>
        <template #cell-ops="{ row }">
          <el-button
            link
            type="primary"
            :disabled="!!busy"
            @click="edit(row)"
          >
            编辑
          </el-button>
          <el-button
            link
            type="primary"
            :disabled="!!busy"
            @click="row.enabled ? stop(row, false) : start(row)"
          >
            {{ row.enabled ? '停用' : '启用' }}
          </el-button>
          <el-button
            link
            type="danger"
            :disabled="!!busy"
            @click="stop(row, true)"
          >
            删除
          </el-button>
        </template>
      </AdminTable>
    </AdminCard>

    <div
      ref="form"
      class="two"
    >
      <RuleForm
        :store="store"
        :rule="editing"
        @saved="saved"
        @stale="load(), store.load()"
        @cancel="editing = undefined"
      />
      <RulePreview :rules="rules" />
    </div>

    <FieldScopes />
  </AdminPage>
</template>

<style scoped>
.default { display: flex; align-items: flex-start; gap: 16px; }
.icon { flex: none; width: 40px; height: 40px; border-radius: var(--r-ctl-sm); background: var(--gs); color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; }
.text { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 2px; font-size: 13px; line-height: 20px; color: var(--ink2); }
.text b { margin-bottom: 2px; font-size: 15px; line-height: 22px; font-weight: 500; color: var(--ink); }
.tip { display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.kind { display: inline-flex; align-items: center; gap: 8px; }
.kind svg { color: var(--ink3); }
.object { font-weight: 500; }
.soft { color: var(--ink2); }
.retry { padding-bottom: 24px; text-align: center; }
.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 24px; }
@media (max-width: 1280px) {
  .two { grid-template-columns: minmax(0, 1fr); }
}
</style>
