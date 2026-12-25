<script setup lang="ts">
/** 编辑一项能力：用户可选的模型、公网开放范围。首选和备选在表格里换。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIRoute } from '@im/protocol'
import { computed, ref, shallowRef } from 'vue'
import { listRoutes, putRoute } from '../../api/ai'
import { fieldErrors, reasonOf } from '../../api/http'
import { changedByOthers, merge, type Merged } from '../../api/merge'
import { SegButtons, confirmDanger, failResult, okResult } from '../../components/common'
import DeptPicker from '../org/DeptPicker.vue'
import SettingRow from '../org/SettingRow.vue'
import type { DeptStore } from '../org/useDepts'
import { FEATURES } from './providers'
import { DRAFT_NAMES, NO_PICK, bodyOf, canPick, deptOf, draftOf, groupsOf, modelsOf, tidy, within, type Opening, type RouteDraft } from './routes'

const props = defineProps<{ providers: AIProvider[]; store: DeptStore }>()
const emit = defineEmits<{ saved: [] }>()

const SELECTABLE_MAX = 10
/** 模型不存在的，首选、备选和可选的都这样说。 */
const REASONS = { not_found: '有的模型已经被去掉了，请刷新页面后重新选', 'public_dept_ids.not_found': '有的部门刚被删除，请关上重新打开' }
const SCOPES = [{ key: 'depts', label: '指定部门' }, { key: 'all', label: '全员' }]
const visible = ref(false)
const loading = ref(false)
const saving = ref(false)
const base = shallowRef<AIRoute>()
const draft = ref<RouteDraft>()
const errors = ref<Record<string, string>>({})
/** 不能选的能力，以前勾过的还要列出来，不然没有地方去掉，提供方那边也就去不掉这个模型。 */
const pickable = computed(() => canPick(base.value?.feature))
const showPicks = computed(() => pickable.value || !!base.value?.selectable_models.length)
/** 抽屉里取的比表格新，别人刚加的模型也要写得出名称；从 base 来，去掉的还能选回来。 */
const groups = computed(() => groupsOf(props.providers, base.value ? modelsOf(base.value) : []))

const latestOf = async (feature: string): Promise<AIRoute> => (await listRoutes()).find((r) => r.feature === feature)!
function fill(r: AIRoute): void {
  base.value = r
  draft.value = draftOf(r)
}

/** 每打开、关上一次加一：晚到的结果对不上就不要了。 */
let opened = 0
/** 先用列表里的打开并锁着，取到最新的才能改。 */
async function show(r: AIRoute): Promise<void> {
  const seq = ++opened
  fill(r)
  errors.value = {}
  visible.value = loading.value = true
  try {
    const [latest] = await Promise.all([latestOf(r.feature), props.store.load()])
    if (seq !== opened) return
    fill(latest)
    if (props.store.error.value) failResult('部门列表没有取到，要选部门请关上重新打开')
  } catch (e) {
    if (seq !== opened) return
    visible.value = false
    failResult(e)
  } finally {
    if (seq === opened) loading.value = false
  }
}
defineExpose({ show })

/**
 * 换成最新的，自己改过的留着。接口整份替换，所以别人改了什么都不能接着提交：说明一下，返回 undefined。
 * 选着的部门被删除时 updated_at 不变，只是不再列出，所以还要看 clash，不然自己对部门的修改会悄悄丢掉。
 */
async function sync(): Promise<Merged<RouteDraft> | undefined> {
  const [old, mine] = [base.value!, draft.value!]
  const latest = await latestOf(old.feature)
  const merged = merge(draftOf(old), tidy(mine, draftOf(old)), draftOf(latest))
  base.value = latest
  if (latest.updated_at === old.updated_at && !merged.clash.length) return merged
  draft.value = merged.next
  failResult(changedByOthers(`“${FEATURES[old.feature]}”`, merged, (k) => DRAFT_NAMES[k]))
}

/**
 * 确认新开放公网：给谁开放、会发出去什么。接口按部门的 ID 比，所以从全员改成指定部门、从上级改成下级部门也要确认；
 * 其实谁都没有新开放，要写清楚是收紧还是没有变化。
 */
function confirmOpening(next: RouteDraft, { allow_public, scope_all, added_dept_ids }: Opening): Promise<boolean> {
  const { feature, allow_public: was, public_scope, public_depts } = base.value!
  const [name, all, old, picked] = [`“${FEATURES[feature]}”`, public_scope === 'all', public_depts.map((d) => d.id), next.public_dept_ids]
  const depts = (ids: number[]): string => `${ids.map((id) => deptOf(props.store, public_depts, id)).join('、')}（含下级部门）`
  const fresh = all ? [] : added_dept_ids.filter((id) => !within(props.store, id, old))
  if (was && next.public_scope !== 'all' && !fresh.length) {
    const same = !all && old.every((id) => within(props.store, id, picked))
    return confirmDanger(same ? `调整${name}开放公网模型的部门？` : `${name}只对选中的部门开放公网模型？`, {
      title: same ? '调整开放范围' : '缩小开放范围',
      detail: [`${same ? '' : '只'}开放给：${depts(picked)}`, same ? '新选的部门本来就包含在内，保存后谁能用没有变化。' : `现在对${all ? '全员' : depts(old)}开放，保存后其他人不能再用公网模型。`],
      confirmText: '保存',
    })
  }
  const opening = allow_public ? picked : fresh
  const who = scope_all || next.public_scope === 'all' ? '全员' : opening.length ? depts(opening) : '还没有选部门，先不对任何人开放'
  return confirmDanger(`${name}开放使用公网模型？`, {
    title: '开放公网模型',
    detail: [`${allow_public || scope_all ? '开放给' : '新开放给'}：${who}`, '这些人的问题，和一起带上的消息、文件片段，脱敏后会发往公网模型，发出的内容全文留存；命中敏感词的不发。', '公网大模型没有开启时先不生效，开启后马上生效。'],
    confirmText: '开放',
  })
}

/** 要不要确认由接口判断：先不带确认提交，接口说新开放了什么，确认后再核对一次、带上确认重发。 */
async function submit(next: RouteDraft): Promise<boolean> {
  const { feature } = base.value!
  try {
    await putRoute(feature, bodyOf(next))
  } catch (e) {
    if (!(e instanceof ApiError) || e.code !== 'ai_public_confirm_required') throw e
    if (!(await confirmOpening(next, e.details as unknown as Opening)) || !(await sync())) return false
    await putRoute(feature, { ...bodyOf(next), confirm_public: true })
  }
  okResult(`“${FEATURES[feature]}”已保存`)
  return true
}

/** 双击的第二下不算（见按钮），道理同 ProviderDrawer。 */
async function save(): Promise<void> {
  errors.value = {}
  saving.value = true
  try {
    const merged = await sync()
    if (!merged || (merged.patch && !(await submit(merged.next)))) return
    visible.value = false
    emit('saved')
  } catch (e) {
    errors.value = fieldErrors(e, REASONS)
    if (!errors.value.selectable_models && !errors.value.public_dept_ids) failResult(reasonOf(e, REASONS))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-drawer
    v-model="visible"
    :title="`编辑“${FEATURES[base?.feature ?? '']}”`"
    :close-on-click-modal="false"
    :before-close="(done: () => void) => saving || done()"
    destroy-on-close
    @close="opened++"
  >
    <el-form
      v-if="draft"
      v-loading="loading"
      label-position="top"
      :inert="loading || saving || undefined"
      @submit.prevent
    >
      <p
        v-if="!showPicks"
        class="help none"
      >
        {{ NO_PICK }}，这项能力都用首选模型，不可用时换备选。
      </p>
      <el-form-item
        v-else
        :label="DRAFT_NAMES.selectable"
        :error="errors.selectable_models"
      >
        <el-select
          v-model="draft.selectable"
          multiple
          filterable
          :multiple-limit="SELECTABLE_MAX"
          placeholder="不能选，都用首选模型"
          :aria-label="DRAFT_NAMES.selectable"
          no-data-text="还没有可以选的模型"
        >
          <el-option-group
            v-for="g in groups"
            :key="g.label"
            :label="g.label"
          >
            <el-option
              v-for="o in g.options"
              :key="o.value"
              :value="o.value"
              :label="o.full"
              :disabled="!pickable && !draft.selectable.includes(o.value)"
            >
              {{ o.label }}{{ pickable && o.value === draft.primary ? '（首选，不勾也能选）' : '' }}
            </el-option>
          </el-option-group>
        </el-select>
        <span
          v-if="!pickable"
          class="help"
        >{{ NO_PICK }}，这里勾的不起作用，可以去掉。</span>
        <span
          v-else
          class="help"
        >提问的人可以在首选和这几个里选，最多 {{ SELECTABLE_MAX }} 个，按勾选的先后列出。公网的模型只有开放了公网的人看得到。</span>
      </el-form-item>
      <SettingRow
        class="sw"
        :title="DRAFT_NAMES.allow_public"
        desc="关着时，这项能力只用内网平台的模型。"
      >
        <el-switch
          v-model="draft.allow_public"
          :aria-label="DRAFT_NAMES.allow_public"
        />
      </SettingRow>
      <el-form-item
        v-if="draft.allow_public"
        class="scope"
        :label="DRAFT_NAMES.public_scope"
        :error="errors.public_dept_ids"
      >
        <SegButtons
          v-model="draft.public_scope"
          :options="SCOPES"
          :label="DRAFT_NAMES.public_scope"
        />
        <template v-if="draft.public_scope !== 'all'">
          <DeptPicker
            v-model="draft.public_dept_ids"
            class="depts"
            :store="store"
            :known="base?.public_depts"
            multiple
            placeholder="选择部门，含下级部门"
            :label="DRAFT_NAMES.public_dept_ids"
          />
          <span class="help">选中的部门和它们的下级部门可以用公网模型；没有选部门时，不对任何人开放。</span>
        </template>
      </el-form-item>
    </el-form>
    <template #footer>
      <el-button
        :disabled="saving"
        @click="visible = false"
      >
        取消
      </el-button>
      <el-button
        type="primary"
        :loading="saving"
        :disabled="loading"
        @click="(e: MouseEvent) => e.detail > 1 || save()"
      >
        保存
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
.help { width: 100%; margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.none { margin: 0 0 16px; }
.sw { margin-bottom: 16px; padding-right: 0; padding-left: 0; }
.depts { margin-top: 12px; }
</style>
