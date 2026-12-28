<script setup lang="ts">
/** 规则预览（原型 AdminVisibility 右下的卡片）：选一个人，看他在通讯录里能看到谁、能联系谁；规则变了自动重算。 */
import type { AdminVisibilityPreview, AdminVisibilityRule, UserRef } from '@im/protocol'
import { ImAvatar } from '@im/ui'
import { computed, ref, watch } from 'vue'
import { previewVisibility } from '../../api/visibility'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, failResult } from '../../components/common'
import PeoplePicker from './PeoplePicker.vue'
import { kindOf, people, ruleObject } from './rules'

const props = defineProps<{ rules: AdminVisibilityRule[] }>()

const RECENT = 4
const NAMES = 20
/** 最近看过的几个人，方便来回对比。 */
const recent = ref<UserRef[]>([])
const current = ref<UserRef>()
const result = ref<AdminVisibilityPreview>()
const loading = ref(false)
let seq = 0

async function show(u: UserRef | undefined): Promise<void> {
  if (!u) return
  const mine = ++seq
  current.value = u
  if (!recent.value.some((r) => r.id === u.id)) recent.value = [u, ...recent.value].slice(0, RECENT)
  loading.value = true
  try {
    const r = await previewVisibility(u.id)
    if (mine === seq) result.value = r
  } catch (e) {
    if (mine !== seq) return
    result.value = undefined
    failResult(e)
  } finally {
    if (mine === seq) loading.value = false
  }
}
watch(() => props.rules, () => void show(current.value))

const rows = computed(() => {
  const r = result.value
  if (!r) return []
  const hidden = people(r.hidden_users, NAMES) || '无'
  const same = r.hidden_users.length === r.no_chat_users.length && r.no_chat_users.every((u, i) => u.id === r.hidden_users[i]?.id)
  // 规则列表没取到，或者别人刚加了规则：给编号，不能写成“无”
  const matched = r.matched_rule_ids.map((id) => {
    const x = props.rules.find((rule) => rule.id === id)
    return x ? `${kindOf(x).label}：${ruleObject(x)}` : `规则 #${id}`
  })
  return [
    { icon: 'eye' as const, label: '能看到', text: r.hidden_users.length ? `${r.visible_count} 人` : `全部 ${r.visible_count} 人` },
    { icon: 'eye-off' as const, label: '看不到', text: hidden },
    { icon: 'chat' as const, label: '不能主动单聊', text: !same ? people(r.no_chat_users, NAMES) || '无' : r.hidden_users.length ? '同上；同在一个群里时可以在群里交流' : '无' },
    { icon: 'filter' as const, label: '命中规则', text: matched.join('；') || '无' },
  ]
})
</script>

<template>
  <AdminCard
    title="规则预览"
    sub="选一个人，看他在通讯录里能看到谁、能联系谁"
    padded
  >
    <div class="body">
      <PeoplePicker
        :model-value="[]"
        label="预览的人员"
        placeholder="输入姓名或工号，选一个人"
        single
        @update:model-value="(v) => show(v.at(-1))"
      />
      <div
        v-if="recent.length"
        class="chips"
        role="group"
        aria-label="最近预览的人员"
      >
        <button
          v-for="u in recent"
          :key="u.id"
          type="button"
          class="chip"
          :aria-pressed="u.id === current?.id"
          @click="show(u)"
        >
          <ImAvatar
            :name="u.display_name"
            :size="20"
          />{{ u.display_name }}
        </button>
      </div>
      <dl
        v-if="result"
        v-loading="loading"
        class="result"
      >
        <template
          v-for="r in rows"
          :key="r.label"
        >
          <dt>
            <MenuIcon
              :name="r.icon"
              :size="16"
            />{{ r.label }}
          </dt>
          <dd>{{ r.text }}</dd>
        </template>
      </dl>
      <p
        v-else
        v-loading="loading"
        class="empty"
      >
        选人后按现在启用的规则计算，不含已禁用的账号。
      </p>
    </div>
  </AdminCard>
</template>

<style scoped>
.body { display: flex; flex-direction: column; gap: 16px; }
.chips { display: flex; flex-wrap: wrap; gap: 8px; }
.chip { height: var(--h-md); padding: 0 12px 0 6px; border: 1px solid var(--btn-ln); border-radius: var(--r-ctl); background: var(--btn); display: inline-flex; align-items: center; gap: 8px; font: inherit; font-size: 13px; color: var(--ink); cursor: pointer; }
.chip[aria-pressed='true'] { border-color: var(--bl-ln); background: var(--bl-bg); color: var(--link); }
.result { margin: 0; padding: 16px 20px; border-radius: var(--r-card); background: var(--th); box-shadow: inset 0 0 0 1px var(--hl); display: grid; grid-template-columns: 136px minmax(0, 1fr); gap: 12px 16px; font-size: 14px; line-height: 22px; }
.result dt { display: flex; align-items: center; align-self: start; gap: 8px; color: var(--ink2); white-space: nowrap; }
.result dt svg { color: var(--ink3); }
.result dd { margin: 0; overflow-wrap: anywhere; }
.empty { margin: 0; padding: 24px 20px; border-radius: var(--r-card); background: var(--th); text-align: center; font-size: 13px; line-height: 20px; color: var(--ink3); }
</style>
