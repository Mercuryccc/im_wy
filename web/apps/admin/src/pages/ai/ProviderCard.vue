<script setup lang="ts">
/** 模型提供方：列表、添加、编辑、测试连接、启停、删除。原型只画了“编辑”，其余放在“…”菜单里。 */
import type { AIProvider } from '@im/protocol'
import { onMounted, ref } from 'vue'
import { deleteProvider, listProviders, testProvider, updateProvider } from '../../api/ai'
import { AdminCard, AdminTable, StatusTag, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import ProviderDrawer from './ProviderDrawer.vue'
import { confirmSwitch, noteOf, stateOf, usedBy } from './providers'

const columns: ColumnDef[] = [
  { prop: 'name', label: '名称', width: 220, slot: true },
  { prop: 'kind', label: '类型', width: 112, slot: true, tooltip: false },
  { prop: 'base_url', label: '接口地址', minWidth: 220, slot: true },
  { prop: 'models', label: '可用模型', minWidth: 180, slot: true },
  { prop: 'max_concurrency', label: '并发上限', width: 104, align: 'right' },
  { prop: 'status', label: '状态', width: 136, slot: true, tooltip: false },
  { prop: 'ops', label: '操作', width: 136, align: 'right', fixed: 'right', slot: true, tooltip: false },
]

const rows = ref<AIProvider[]>([])
const loading = ref(false)
const failed = ref(false)
const testing = ref(0)
const drawer = ref<InstanceType<typeof ProviderDrawer>>()

async function load(): Promise<void> {
  loading.value = true
  failed.value = false
  try {
    rows.value = await listProviders()
  } catch (e) {
    failed.value = true
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

/** 列表可能是很久以前取的：先取最新的再做，已经被删掉的说一声。 */
async function withLatest(id: number, work: (p: AIProvider) => unknown): Promise<void> {
  try {
    rows.value = await listProviders()
    const p = rows.value.find((r) => r.id === id)
    if (p) await work(p)
    else failResult('这个提供方已经被别人删除')
  } catch (e) {
    failResult(e)
  }
}

async function test(p: AIProvider): Promise<void> {
  testing.value = p.id
  try {
    const { ok, model, latency_ms, err } = await testProvider(p.id)
    if (ok) okResult(`“${p.name}”连接正常：${model}，${latency_ms} 毫秒`)
    else failResult(`“${p.name}”连接失败：${err?.msg ?? '没有返回原因'}`)
    rows.value = await listProviders()
  } finally {
    testing.value = 0
  }
}

async function toggle(p: AIProvider): Promise<void> {
  const enabled = !p.enabled
  if (!(await confirmSwitch(p, enabled))) return
  const saved = await updateProvider(p.id, { enabled })
  rows.value = rows.value.map((r) => (r.id === p.id ? saved : r))
  okResult(`“${p.name}”已${enabled ? '启用' : '停用'}`)
}

async function remove(p: AIProvider): Promise<void> {
  if (!(await confirmDanger(`删除“${p.name}”？`, { title: '删除提供方', detail: '接口地址和密钥一起删除，不能恢复；用量统计里还有它。', confirmText: '删除' }))) return
  try {
    await deleteProvider(p.id)
  } catch (e) {
    return failResult(usedBy(e) ? `“${p.name}”还在给${usedBy(e)}用，先在“能力路由”里换掉` : e)
  }
  rows.value = rows.value.filter((r) => r.id !== p.id)
  okResult(`“${p.name}”已删除`)
}
const ACTIONS = { test, toggle, remove }
</script>

<template>
  <AdminCard
    class="providers"
    title="模型提供方"
    :sub="rows.length ? `${rows.length} 个 · 都走 OpenAI 兼容接口` : ''"
  >
    <template #head>
      <el-button
        size="small"
        @click="drawer?.show()"
      >
        <MenuIcon
          name="plus"
          :size="14"
        />添加提供方
      </el-button>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      :empty-text="failed ? '没有取到模型提供方，请刷新页面重试' : '还没有模型提供方，AI 功能都不可用'"
    >
      <template #cell-name="{ row }">
        <span class="who"><i><MenuIcon
          :name="row.kind === 'public' ? 'globe' : 'server'"
          :size="16"
        /></i><b>{{ row.name }}</b></span>
      </template>
      <template #cell-kind="{ row }">
        <StatusTag
          :text="row.kind === 'public' ? '公网' : '内网平台'"
          :dot="false"
        />
      </template>
      <template #cell-base_url="{ row }">
        <code>{{ row.base_url }}</code>
        <small
          v-if="noteOf(row)"
          :title="noteOf(row)"
        >{{ noteOf(row) }}</small>
      </template>
      <template #cell-models="{ row }">
        <code class="dim">{{ row.models.join('、') || '—' }}</code>
      </template>
      <template #cell-status="{ row }">
        <StatusTag
          v-if="testing === row.id"
          kind="info"
          text="测试中"
        />
        <StatusTag
          v-else
          v-bind="stateOf(row)"
        />
      </template>
      <template #cell-ops="{ row }">
        <el-button
          link
          type="primary"
          size="small"
          :aria-label="`编辑 ${row.name}`"
          @click="withLatest(row.id, (p) => drawer?.show(p))"
        >
          编辑
        </el-button>
        <el-dropdown
          trigger="click"
          placement="bottom-end"
          @command="(key: keyof typeof ACTIONS) => withLatest(row.id, ACTIONS[key])"
        >
          <button
            type="button"
            class="more"
            :aria-label="`${row.name}的更多操作`"
          >
            <MenuIcon
              name="more"
              :size="16"
            />
          </button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item
                command="test"
                :disabled="testing > 0"
              >
                <MenuIcon
                  name="link"
                  :size="16"
                />测试连接
              </el-dropdown-item>
              <el-dropdown-item command="toggle">
                <MenuIcon
                  :name="row.enabled ? 'lock' : 'check'"
                  :size="16"
                />{{ row.enabled ? '停用' : '启用' }}
              </el-dropdown-item>
              <el-dropdown-item
                command="remove"
                class="is-danger"
              >
                <MenuIcon
                  name="trash"
                  :size="16"
                />删除
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
      </template>
    </AdminTable>
    <ProviderDrawer
      ref="drawer"
      @saved="load"
    />
  </AdminCard>
</template>

<style scoped>
.providers :deep(.el-table td.el-table__cell) { height: 60px; }
.who { display: flex; align-items: center; gap: 12px; }
.who i { flex: none; width: 32px; height: 32px; border-radius: var(--r-ctl-sm); background: var(--gs); color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; }
.who b { overflow: hidden; text-overflow: ellipsis; font-weight: 500; }
code { font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 13px; }
.dim { color: var(--ink2); }
small { display: block; overflow: hidden; text-overflow: ellipsis; font-size: 12px; line-height: 18px; color: var(--ink3); }
.more { width: 32px; height: 32px; margin: 0 -8px 0 4px; padding: 0; border: 0; border-radius: var(--r-ctl-sm); background: none; color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; cursor: pointer; }
.more:hover { background: var(--hv); }
</style>
