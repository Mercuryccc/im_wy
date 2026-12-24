<script setup lang="ts">
/** 最近登录（原型 AdminDirSync）：今天最近的几条；全部记录在弹窗里按条件查。 */
import type { SSOConnectedApp, SSOLoginRecord, SSOLoginStats } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { listLogins } from '../../api/open'
import { AdminCard, StatusTag, failResult } from '../../components/common'
import { clockOf } from '../../format'
import PersonCell from '../org/PersonCell.vue'
import FootNote from './FootNote.vue'
import LoginDialog from './LoginDialog.vue'
import MoreLink from './MoreLink.vue'
import { PERIODS, loginName, loginResult, loginText, rangeOf } from './results'

const props = defineProps<{ today: SSOLoginStats; apps: SSOConnectedApp[] }>()

const SHOWN = 5
const rows = ref<SSOLoginRecord[]>([])
const loading = ref(true)
const failed = ref(false)
async function load(): Promise<void> {
  loading.value = true
  try {
    rows.value = (await listLogins({ ...rangeOf(PERIODS[0]!), limit: SHOWN })).items
    failed.value = false
  } catch (e) {
    failed.value = true
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)

const all = ref(false)
const summary = computed(() => `今天 · ${props.today.logins} 次${props.today.rejected ? `，${props.today.rejected} 次没有成功` : ''}`)
const empty = computed(() => (loading.value ? '' : failed.value ? '登录记录没有取到' : '今天还没有人单点登录'))
</script>

<template>
  <AdminCard
    class="recent"
    title="最近登录"
    :sub="summary"
  >
    <template #head>
      <el-button
        size="small"
        @click="all = true"
      >
        全部记录
      </el-button>
    </template>
    <ul v-loading="loading">
      <li
        v-for="r in rows"
        :key="r.id"
      >
        <time>{{ clockOf(new Date(r.at)) }}</time>
        <PersonCell
          class="who"
          :name="loginName(r)"
          :icon="r.user ? undefined : 'users'"
          :size="24"
        />
        <span class="where">{{ loginText(r) }}</span>
        <StatusTag v-bind="loginResult(r.result)" />
      </li>
      <li
        v-if="!rows.length"
        class="empty"
      >
        {{ empty }}
        <el-button
          v-if="failed && !loading"
          size="small"
          @click="load"
        >
          重新加载
        </el-button>
      </li>
    </ul>
    <template #foot>
      <FootNote>登录和退出都写入操作日志。</FootNote>
      <MoreLink :to="{ path: '/oplog', query: { action: 'sso.' } }">
        操作日志
      </MoreLink>
    </template>
    <LoginDialog
      v-if="all"
      v-model="all"
      :apps="apps"
    />
  </AdminCard>
</template>

<style scoped>
ul { margin: 0; padding: 0 20px; min-height: 104px; list-style: none; }
li { min-height: 52px; border-bottom: 1px solid var(--hl); display: flex; align-items: center; gap: 12px; font-size: 14px; line-height: 22px; }
li:last-child { border-bottom: 0; }
time { flex: 0 0 44px; color: var(--ink2); font-variant-numeric: tabular-nums; }
.who { flex: 0 0 88px; gap: 8px; }
.who :deep(b) { font-weight: 400; }
.where { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 13px; color: var(--ink2); }
.empty { min-height: 104px; justify-content: center; font-size: 13px; color: var(--ink3); }
</style>
