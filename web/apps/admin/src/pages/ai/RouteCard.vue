<script setup lang="ts">
/** 能力路由：四项能力的首选和备选模型在表格里直接选，选了马上生效；用户可选的模型和公网开放范围点“编辑”改。 */
import type { AIProvider, AIRoute } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { listRoutes, putRoute } from '../../api/ai'
import { reasonOf } from '../../api/http'
import { AdminCard, AdminTable, failResult, okResult, type ColumnDef } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { useDepts } from '../org/useDepts'
import RouteDrawer from './RouteDrawer.vue'
import { FEATURES } from './providers'
import { NONE, NO_PICK, bodyOf, canPick, draftOf, fullOf, groupsOf, modelsOf, openTo, sourceOf } from './routes'

const props = defineProps<{ providers: AIProvider[] }>()
const depts = useDepts()

const columns: ColumnDef[] = [
  { prop: 'feature', label: '能力', width: 136, slot: true, tooltip: false },
  { prop: 'primary', label: '首选模型', minWidth: 224, slot: true, tooltip: false },
  { prop: 'fallback', label: '备选模型', minWidth: 224, slot: true, tooltip: false },
  { prop: 'selectable_models', label: '用户可选', minWidth: 160, slot: true, tooltip: false },
  { prop: 'allow_public', label: '允许公网', width: 96, slot: true, tooltip: false },
  { prop: 'public_scope', label: '开放范围', width: 128, slot: true },
  { prop: 'ops', label: '操作', width: 80, align: 'right', fixed: 'right', slot: true, tooltip: false },
]
const MODELS = [{ key: 'primary', label: '首选模型' }, { key: 'fallback', label: '备选模型' }] as const
type Which = (typeof MODELS)[number]

const rows = ref<AIRoute[]>([])
const loading = ref(false)
const failed = ref(false)
/** 正在保存的能力：一次只改一处，保存完再改别的。 */
const saving = ref('')
const drawer = ref<InstanceType<typeof RouteDrawer>>()

const groups = computed(() => groupsOf(props.providers, rows.value.flatMap(modelsOf)))

async function load(): Promise<void> {
  loading.value = true
  failed.value = false
  try {
    rows.value = await listRoutes()
  } catch (e) {
    failed.value = true
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(() => Promise.all([load(), depts.load()]))
/** 提供方说还有能力在用、公网总开关变了时重新取，让人看得到最新的；正在保存的不取，免得旧的盖掉刚存的。 */
defineExpose({ reload: () => void (saving.value || load()) })

const otherOf = (key: Which['key']): Which['key'] => (key === 'primary' ? 'fallback' : 'primary')
/** 选项后面的说明：首选和备选不能是同一个，选了另一格正在用的就对调；没有备选时没有可以换过去的，不能选。 */
function noteOf(row: AIRoute, key: Which['key'], id: string): { text: string; off: boolean } {
  const [mine, other] = [row[key], draftOf(row)[otherOf(key)]]
  if (other !== id) return { text: '', off: false }
  return mine ? { text: `（和${key === 'primary' ? '备选' : '首选'}对调）`, off: false } : { text: '（已是首选）', off: true }
}

/** “用户可选”一格的文字：最多折两行，放不下的悬停看全文。 */
function pickText(row: AIRoute): string {
  const names = row.selectable_models.map(fullOf).join('、')
  if (canPick(row.feature)) return names || '不能选'
  return names ? `不起作用：${names}` : '—'
}

/** 换首选或备选。接口整份替换，所以先取最新的，只换这一项；和表格里的不是同一份，说明别人刚改过，不提交。 */
async function pick(row: AIRoute, { key, label }: Which, id: string): Promise<void> {
  const name = FEATURES[row.feature]
  saving.value = row.feature
  try {
    rows.value = await listRoutes()
    const now = rows.value.find((r) => r.feature === row.feature)!
    if (now.updated_at !== row.updated_at) return failResult(`“${name}”刚被别人改过，已换成最新的，请核对后再选`)
    const old = draftOf(now)
    const swap = old[otherOf(key)] === id
    const saved = await putRoute(row.feature, bodyOf({ ...old, ...(swap && { [otherOf(key)]: old[key] }), [key]: id }))
    rows.value = rows.value.map((r) => (r.feature === row.feature ? saved : r))
    if (swap) okResult(`“${name}”的首选和备选对调了：首选 ${fullOf(saved.primary!)}，备选 ${fullOf(saved.fallback!)}`)
    else okResult(saved[key] ? `“${name}”的${label}换成了 ${fullOf(saved[key])}` : `“${name}”不用备选模型了`)
  } catch (e) {
    failResult(reasonOf(e, { not_found: '模型已经被去掉了，请刷新页面后重新选' }))
  } finally {
    saving.value = ''
  }
}

const scopeOf = (r: AIRoute): string => (r.allow_public ? openTo(depts, r) || '没有选部门' : '—')
</script>

<template>
  <AdminCard
    class="routes"
    title="能力路由"
    sub="首选不可用时自动切换到备选"
  >
    <template #head>
      <span class="hint"><MenuIcon
        name="info"
        :size="14"
      />修改会写入操作日志</span>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      row-key="feature"
      :loading="loading"
      :empty-text="failed ? '没有取到能力路由，请刷新页面重试' : '没有能力路由'"
    >
      <template #cell-feature="{ row }">
        <span class="cap"><MenuIcon
          name="spark"
          :size="16"
        /><b>{{ FEATURES[row.feature] }}</b></span>
      </template>
      <template
        v-for="m in MODELS"
        :key="m.key"
        #[`cell-${m.key}`]="{ row }"
      >
        <el-select
          :model-value="draftOf(row)[m.key]"
          placeholder="未配置"
          :aria-label="`${FEATURES[row.feature]} ${m.label}`"
          :disabled="!!saving || (m.key === 'fallback' && !row.primary)"
          no-data-text="还没有可以选的模型，先添加提供方"
          @change="(id: string) => pick(row, m, id)"
        >
          <el-option
            v-if="m.key === 'fallback'"
            :value="NONE"
            label="—"
          />
          <el-option-group
            v-for="g in groups"
            :key="g.label"
            :label="g.label"
          >
            <el-option
              v-for="o in g.options"
              :key="o.value"
              :value="o.value"
              :label="o.label"
              :disabled="noteOf(row, m.key, o.value).off"
            >
              {{ o.label }}{{ noteOf(row, m.key, o.value).text }}
            </el-option>
          </el-option-group>
        </el-select>
        <template v-if="row[m.key]">
          <small
            v-for="s in [sourceOf(row[m.key]!, row, providers)]"
            :key="s.text"
            :class="{ warn: s.warn }"
            :title="`${row[m.key]!.model}（${s.text}）`"
          >{{ s.text }}</small>
        </template>
      </template>
      <template #cell-selectable_models="{ row }">
        <span
          class="dim two"
          :title="[pickText(row), canPick(row.feature) ? '' : NO_PICK].filter((t) => t && t !== '—').join('\n')"
        >{{ pickText(row) }}</span>
      </template>
      <template #cell-allow_public="{ row }">
        <span :class="{ dim: !row.allow_public }">{{ row.allow_public ? '允许' : '关闭' }}</span>
      </template>
      <template #cell-public_scope="{ row }">
        <span class="dim">{{ scopeOf(row) }}</span>
      </template>
      <template #cell-ops="{ row }">
        <el-button
          link
          type="primary"
          size="small"
          :aria-label="`编辑 ${FEATURES[row.feature]}`"
          :disabled="!!saving || !row.primary"
          :title="row.primary ? undefined : '先选首选模型'"
          @click="drawer?.show(row)"
        >
          编辑
        </el-button>
      </template>
    </AdminTable>
    <RouteDrawer
      ref="drawer"
      :providers="providers"
      :store="depts"
      @saved="load"
    />
  </AdminCard>
</template>

<style scoped>
.routes :deep(.el-table td.el-table__cell) { height: 60px; padding: 8px 0; }
.hint { display: inline-flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.cap { display: flex; align-items: center; gap: 8px; color: var(--am); }
.cap b { font-weight: 500; color: var(--ink); }
.dim { color: var(--ink2); }
.two { display: -webkit-box; overflow: hidden; -webkit-box-orient: vertical; -webkit-line-clamp: 2; line-height: 20px; }
.routes :deep(.el-table .el-select) { max-width: 320px; }
small { display: block; margin-top: 2px; overflow: hidden; text-overflow: ellipsis; font-size: 12px; line-height: 18px; color: var(--ink3); }
small.warn { color: var(--warn-tx); }
</style>
