<script setup lang="ts">
/** 用量与知识库（原型 AdminAIUsage；接口 docs/api/http/ai.md「用量」「知识库索引」「模型服务指标」）。只有系统管理员能看；看不到提问和回答的内容，也没有公网 AI 记录的查询页。 */
import type { DeptRef } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { exportUsage, type UsageGroup } from '../../api/ai'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminPage, failResult, okResult } from '../../components/common'
import { useDepts } from '../org/useDepts'
import DailyCard from './DailyCard.vue'
import DeptUsageCard from './DeptUsageCard.vue'
import DetailCard from './DetailCard.vue'
import FeatureUsageCard from './FeatureUsageCard.vue'
import KnowledgeCard from './KnowledgeCard.vue'
import LoadCard from './LoadCard.vue'
import { deptOf } from './routes'
import UsageKpis from './UsageKpis.vue'
import { beijingDay, monthName, monthOf, rangeOf, useToday } from './usage'

const GROUPS: [UsageGroup, string][] = [['dept', '按部门'], ['user', '按人员'], ['feature', '按能力'], ['model', '按模型']]

const today = useToday()
/** 选着“本月”的，过了月底自动换到新的一个月；选了具体哪个月的不变。 */
const picked = ref('now')
const month = computed(() => (picked.value === 'now' ? monthOf(today.value, 0) : picked.value))
const name = computed(() => monthName(month.value, today.value))
const options = computed(() => {
  const past = Array.from({ length: 11 }, (_, i) => monthOf(today.value, i + 1))
  if (!past.includes(month.value) && picked.value !== 'now') past.push(month.value) // 选着最早的一个月过了月底
  return [{ value: 'now', label: `本月（${Number(today.value.slice(5, 7))} 月）` }, ...past.map((m) => ({ value: m, label: monthName(m, today.value) }))]
})
/** 不同上级下可以有同名的部门，写全路径。 */
const depts = useDepts()
onMounted(depts.load)
const deptName = (d: DeptRef): string => deptOf(depts, [d], d.id)

const group = ref<UsageGroup>('user')

const exporting = ref(false)
async function save(group: UsageGroup): Promise<void> {
  if (exporting.value) return
  exporting.value = true
  try {
    okResult(`已导出 ${await exportUsage(rangeOf(month.value, beijingDay()), group)}`)
  } catch (e) {
    failResult(e)
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <AdminPage
    title="用量与知识库"
    desc="各部门、各能力的用量，模型服务的负载，以及文件库进入知识库的进度。这里看不到提问和回答的内容。"
  >
    <template #actions>
      <span class="label">统计周期</span>
      <el-select
        v-model="picked"
        class="month"
        aria-label="统计周期"
      >
        <el-option
          v-for="o in options"
          :key="o.value"
          v-bind="o"
        />
      </el-select>
      <el-dropdown
        trigger="click"
        placement="bottom-end"
        @command="save"
      >
        <el-button :loading="exporting">
          <MenuIcon
            name="download"
            :size="16"
          />导出
        </el-button>
        <template #dropdown>
          <el-dropdown-menu>
            <el-dropdown-item
              v-for="[key, label] in GROUPS"
              :key="key"
              :command="key"
            >
              {{ label }}
            </el-dropdown-item>
          </el-dropdown-menu>
        </template>
      </el-dropdown>
    </template>
    <UsageKpis
      :key="month"
      :month="month"
      :name="name"
    />
    <div class="cards">
      <DeptUsageCard
        :key="month"
        :month="month"
        :name="name"
        :dept-name="deptName"
      />
      <FeatureUsageCard
        :key="month"
        :month="month"
        :name="name"
      />
      <DailyCard />
    </div>
    <DetailCard
      :key="month"
      v-model="group"
      :month="month"
      :name="name"
      :dept-name="deptName"
    />
    <div class="pair">
      <LoadCard />
      <KnowledgeCard />
    </div>
  </AdminPage>
</template>

<style scoped>
.label { font-size: 13px; line-height: 20px; color: var(--ink2); }
.month { width: 160px; }
.cards { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 24px; }
.pair { display: grid; grid-template-columns: 400px minmax(0, 1fr); gap: 24px; }
/* 窄窗口里三张放不下，近 7 天请求单独一行 */
@media (max-width: 1679px) {
  .cards { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .cards > :last-child { grid-column: 1 / -1; }
}
@media (max-width: 1359px) {
  .pair { grid-template-columns: minmax(0, 1fr); }
}
</style>
