<script setup lang="ts">
/** 登录会话（原型 AdminDirSync）：改了就生效。保存接口要整份内容，所以先取最新的，只换掉改的那一项。 */
import type { SSOOverview, SSOSettings } from '@im/protocol'
import { ref } from 'vue'
import { getSSO, putSSOSettings } from '../../api/open'
import { AdminCard, failResult, okResult } from '../../components/common'
import SettingRow from '../org/SettingRow.vue'
import FootNote from './FootNote.vue'
import MoreLink from './MoreLink.vue'

defineProps<{ settings: SSOSettings }>()
const emit = defineEmits<{ changed: [now: SSOOverview] }>()

const TIMES = [
  { key: 'session_ttl', label: '会话有效期', options: [14400, 28800, 43200], done: '会话有效期已改，之后新登录的按它算' },
  { key: 'idle_timeout', label: '空闲超时', options: [1800, 3600, 7200, 14400], done: '空闲超时已改，立即生效' },
] as const
const SWITCHES = [
  { key: 'slo_enabled', label: '单点退出', desc: '在本系统退出时，通知已登录的接入系统一起退出' },
  { key: 'workbench_login_enabled', label: '从工作台免密打开', desc: '桌面端和手机端已登录时，用一次性登录码直接打开接入系统' },
] as const
const text = (seconds: number): string => (seconds < 3600 ? `${seconds / 60} 分钟` : `${seconds / 3600} 小时`)

const busy = ref(false)
async function change(patch: Partial<SSOSettings>, done: string): Promise<void> {
  busy.value = true
  try {
    const now = await getSSO()
    emit('changed', { ...now, settings: await putSSOSettings({ ...now.settings, ...patch }) })
    okResult(done)
  } catch (e) {
    failResult(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AdminCard
    title="登录会话"
    sub="浏览器里登录一次，各接入系统通用"
  >
    <div class="times">
      <label
        v-for="t in TIMES"
        :key="t.key"
      >
        <span>{{ t.label }}</span>
        <el-select
          :model-value="settings[t.key]"
          :aria-label="t.label"
          :disabled="busy"
          @change="(v: number) => change({ [t.key]: v }, t.done)"
        >
          <el-option
            v-for="o in t.options"
            :key="o"
            :label="text(o)"
            :value="o"
          />
        </el-select>
      </label>
    </div>
    <SettingRow
      v-for="s in SWITCHES"
      :key="s.key"
      :title="s.label"
      :desc="s.desc"
    >
      <span class="state">{{ settings[s.key] ? '开启' : '关闭' }}</span>
      <el-switch
        :model-value="settings[s.key]"
        :disabled="busy"
        :aria-label="s.label"
        @change="change({ [s.key]: !settings[s.key] }, `“${s.label}”已${settings[s.key] ? '关闭' : '开启'}`)"
      />
    </SettingRow>
    <template #foot>
      <FootNote>密码规则和错误锁定在“登录与终端”页设置，对所有接入系统一同生效。</FootNote>
      <MoreLink to="/org/devices">
        登录与终端
      </MoreLink>
    </template>
  </AdminCard>
</template>

<style scoped>
.times { padding: 16px 20px; border-bottom: 1px solid var(--hl); display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 16px; }
.times label { display: grid; gap: 6px; }
.times span { font-size: 13px; line-height: 20px; font-weight: 500; color: var(--ink2); }
.state { font-size: 13px; line-height: 20px; color: var(--ink2); }
</style>
