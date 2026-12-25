<script setup lang="ts">
/** 用量与知识库（原型 AdminAIUsage；接口 docs/api/http/ai.md「用量」「知识库索引」「模型服务指标」）。只有系统管理员能看；看不到提问和回答的内容，也没有公网 AI 记录的查询页。 */
import { computed, ref } from 'vue'
import { exportUsage, type UsageGroup } from '../../api/ai'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminPage, failResult, okResult } from '../../components/common'
import DailyCard from './DailyCard.vue'
import DeptUsageCard from './DeptUsageCard.vue'
import DetailCard from './DetailCard.vue'
import FeatureUsageCard from './FeatureUsageCard.vue'
import KnowledgeCard from './KnowledgeCard.vue'
import LoadCard from './LoadCard.vue'
import UsageKpis from './UsageKpis.vue'
import { beijingDay, monthName, monthOf, rangeOf, useToday } from './usage'

const GROUPS: [UsageGroup, string][] = [['dept', '按部门'], ['user', '按人员'], ['feature', '按能力'], ['model', '按模型']]

const today = useToday()
/** 往前数几个月：选着“本月”时，过了月底自动换到新的一个月。 */
const ago = ref(0)
const month = computed(() => monthOf(today.value, ago.value))
const name = computed(() => monthName(month.value, today.value))
const options = computed(() => Array.from({ length: 12 }, (_, i) => {
  const m = monthOf(today.value, i)
  return { value: i, label: i ? monthName(m, today.value) : `本月（${Number(m.slice(5))} 月）` }
}))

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
        v-model="ago"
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
