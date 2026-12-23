<script setup lang="ts">
/** 新增规则、编辑规则（原型 AdminVisibility 左下的卡片）：部门隔离选两个部门，人员隐藏选人和能看到他们的范围；编辑时类型不能改。 */
import type { AdminVisibilityRule, UserRef } from '@im/protocol'
import { computed, ref, watch } from 'vue'
import { fieldErrors } from '../../api/http'
import { createRule, listRules, updateRule } from '../../api/visibility'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, failResult, okResult } from '../../components/common'
import DeptPicker from './DeptPicker.vue'
import PeoplePicker from './PeoplePicker.vue'
import { RULE_KINDS, type RuleKind } from './rules'
import type { DeptStore } from './useDepts'

const HIDDEN_MAX = 50
const VISIBLE_MAX = 200
const ERRORS = {
  'dept_ids.need_two': '请选两个不同的部门',
  'dept_ids.nested': '两个部门是上下级，不能互相隔离',
  'dept_ids.not_found': '有部门已经不存在了，请重新选',
  'dept_ids.root': '不能选最上级部门',
  'visible_dept_ids.not_found': '有部门已经不存在了，请重新选',
  'visible_dept_ids.required': '至少选一个部门或一个人',
  'hidden_user_ids.required': '请选择要隐藏的人员',
}

const props = defineProps<{ store: DeptStore; rule?: AdminVisibilityRule }>()
/** saved 带上保存的是哪一条（新增的没有）：保存途中可能又点开了另一条。 */
const emit = defineEmits<{ saved: [rule?: AdminVisibilityRule]; cancel: [] }>()

const kind = ref<RuleKind>('dept_isolation')
const pair = ref<[number | undefined, number | undefined]>([undefined, undefined])
const hidden = ref<UserRef[]>([])
const visibleDepts = ref<number[]>([])
const visibleUsers = ref<UserRef[]>([])
const errors = ref<Record<string, string>>({})
const saving = ref(false)

function reset(r?: AdminVisibilityRule): void {
  if (r) kind.value = r.kind as RuleKind
  pair.value = [r?.depts?.[0]?.id, r?.depts?.[1]?.id]
  hidden.value = [...(r?.hidden_users ?? [])]
  visibleDepts.value = (r?.visible_depts ?? []).map((d) => d.id)
  visibleUsers.value = [...(r?.visible_users ?? [])]
  errors.value = {}
}
watch(() => props.rule, reset, { immediate: true })

const roots = computed(() => props.store.tree.value.map((n) => n.id))
/** 选了一个部门以后，另一边不能选它自己、它的上级和下级。 */
function related(id?: number): number[] {
  const out = [...roots.value]
  const byId = props.store.byId.value
  for (let n = byId.get(id ?? 0); n; n = byId.get(n.parent_id ?? 0)) out.push(n.id)
  const below = (nid: number): void => byId.get(nid)?.children.forEach((c) => (out.push(c.id), below(c.id)))
  if (id) below(id)
  return out
}

function body(): Record<string, number[]> | undefined {
  const [a, b] = pair.value
  if (kind.value === 'dept_isolation') {
    if (!a || !b) errors.value = { dept_ids: '请选择两个部门' }
    return a && b ? { dept_ids: [a, b] } : undefined
  }
  errors.value = {
    ...(hidden.value.length ? {} : { hidden_user_ids: ERRORS['hidden_user_ids.required'] }),
    ...(visibleDepts.value.length || visibleUsers.value.length ? {} : { visible_dept_ids: ERRORS['visible_dept_ids.required'] }),
  }
  if (Object.keys(errors.value).length) return undefined
  return { hidden_user_ids: hidden.value.map((u) => u.id), visible_dept_ids: visibleDepts.value, visible_user_ids: visibleUsers.value.map((u) => u.id) }
}

/** 名单和部门，不含启用状态。 */
const contentOf = (r: AdminVisibilityRule): string => JSON.stringify([r.depts, r.hidden_users, r.visible_depts, r.visible_users].map((l) => (l ?? []).map((x) => x.id)))

async function save(): Promise<void> {
  errors.value = {}
  const req = body()
  if (!req) return
  const rule = props.rule
  saving.value = true
  try {
    // 名单是整体替换的：别人刚改过、删过这条规则时不提交，由页面重新取
    if (rule) {
      const latest = (await listRules()).find((r) => r.id === rule.id)
      if (!latest || contentOf(latest) !== contentOf(rule)) {
        failResult(latest ? '这条规则刚被别人改过，已换成最新的，请重新编辑' : '这条规则已被删除')
        return emit('saved', rule)
      }
      await updateRule(rule.id, req)
    }
    else await createRule({ kind: kind.value, ...req })
    okResult(rule && !rule.enabled ? '规则已保存，启用后生效' : '规则已保存，1 分钟内在各终端生效')
    if (props.rule === rule) reset()
    emit('saved', rule)
  } catch (e) {
    errors.value = fieldErrors(e, ERRORS)
    if (!Object.keys(errors.value).length) failResult(e)
  } finally {
    saving.value = false
  }
}

function cancel(): void {
  reset()
  emit('cancel')
}
</script>

<template>
  <AdminCard
    :title="rule ? '编辑规则' : '新增规则'"
    padded
  >
    <template #head>
      <div
        class="seg"
        role="group"
        aria-label="规则类型"
      >
        <button
          v-for="k in RULE_KINDS"
          :key="k.key"
          type="button"
          :aria-pressed="k.key === kind"
          :disabled="!!rule && k.key !== kind"
          @click="kind = k.key, errors = {}"
        >
          <MenuIcon
            :name="k.icon"
            :size="14"
          />{{ k.label }}
        </button>
      </div>
    </template>
    <el-form
      label-position="top"
      require-asterisk-position="right"
      @submit.prevent
    >
      <template v-if="kind === 'dept_isolation'">
        <div class="pair">
          <el-form-item
            label="部门 A"
            required
            :error="errors.dept_ids"
          >
            <DeptPicker
              v-model="pair[0]"
              :store="store"
              :exclude="related(pair[1])"
              label="部门 A"
            />
          </el-form-item>
          <span class="swap"><MenuIcon
            name="swap"
            :size="16"
          /></span>
          <el-form-item
            label="部门 B"
            required
          >
            <DeptPicker
              v-model="pair[1]"
              :store="store"
              :exclude="related(pair[0])"
              label="部门 B"
            />
          </el-form-item>
        </div>
        <p class="help">
          <MenuIcon
            name="info"
            :size="14"
          />两个部门的人互相看不到、搜不到，不能发起单聊。子部门一并生效。
        </p>
      </template>
      <template v-else>
        <el-form-item
          label="要隐藏的人员"
          required
          :error="errors.hidden_user_ids"
        >
          <PeoplePicker
            v-model="hidden"
            label="要隐藏的人员"
            :max="HIDDEN_MAX"
          />
        </el-form-item>
        <el-form-item
          label="只对这些范围可见"
          required
          :error="errors.visible_dept_ids || errors.visible_user_ids"
        >
          <div class="scope">
            <DeptPicker
              v-model="visibleDepts"
              :store="store"
              :exclude="roots"
              multiple
              placeholder="选择部门，含下级部门"
              label="可见的部门"
            />
            <PeoplePicker
              v-model="visibleUsers"
              label="可见的人员"
              placeholder="另外指定人员：输入姓名或工号"
              :max="VISIBLE_MAX"
            />
          </div>
        </el-form-item>
        <p class="help">
          <MenuIcon
            name="info"
            :size="14"
          />范围外的人看不到这些人员，也不能主动发起单聊；这些人员仍可以主动联系任何人。
        </p>
      </template>
    </el-form>
    <template #foot>
      <span class="note"><MenuIcon
        name="info"
        :size="14"
      />保存后写入操作日志</span>
      <span class="buttons">
        <el-button
          :disabled="saving"
          @click="cancel"
        >取消</el-button>
        <el-button
          type="primary"
          :loading="saving"
          @click="save"
        >保存规则</el-button>
      </span>
    </template>
  </AdminCard>
</template>

<style scoped>
.seg { display: inline-flex; gap: 2px; padding: 2px; border-radius: var(--r-ctl); background: var(--seg); }
.seg button { height: 28px; padding: 0 12px; border: 0; border-radius: var(--r-ctl-sm); background: none; display: inline-flex; align-items: center; gap: 6px; font: inherit; font-size: 13px; line-height: 20px; color: var(--ink2); white-space: nowrap; cursor: pointer; }
.seg [aria-pressed='true'] { background: var(--seg-on); color: var(--ink); font-weight: 500; box-shadow: var(--seg-sh); }
.seg button:disabled { color: var(--ink4); cursor: not-allowed; }
.pair { display: grid; grid-template-columns: minmax(0, 1fr) 16px minmax(0, 1fr); gap: 20px; }
.swap { margin-top: 36px; color: var(--ink3); }
.scope { width: 100%; display: grid; gap: 8px; }
.help { margin: 0; display: flex; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.help svg { margin-top: 2px; }
.note { flex: 1; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.buttons { display: flex; gap: 8px; }
</style>
