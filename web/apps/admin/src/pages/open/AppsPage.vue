<script setup lang="ts">
/** 应用与机器人（原型 AdminApps），只有系统管理员能进。 */
import { computed, onMounted, ref } from 'vue'
import { AdminPage, PageTabs } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { useDepts } from '../org/useDepts'
import AppList from './AppList.vue'
import RobotList from './RobotList.vue'
import RobotSettings from './RobotSettings.vue'

const store = useDepts()
onMounted(store.load)

const list = ref<InstanceType<typeof AppList>>()
const tab = ref<'apps' | 'robots'>('apps')
const counts = ref<{ apps?: number; robots?: number }>({})
const tabs = computed(() => [
  { key: 'apps' as const, label: '应用', count: counts.value.apps },
  { key: 'robots' as const, label: '群机器人', count: counts.value.robots },
])

function create(): void {
  tab.value = 'apps'
  list.value?.create()
}
</script>

<template>
  <AdminPage
    title="应用与机器人"
    desc="登记接入的脚本和内网系统，限定每个应用能做什么、对谁可见；开启单点登录的系统用本系统账号登录。群机器人也在这里管理。"
  >
    <template #actions>
      <el-button
        type="primary"
        @click="create"
      >
        <MenuIcon
          name="plus"
          :size="16"
        />登记新应用
      </el-button>
    </template>
    <PageTabs
      v-model="tab"
      :tabs="tabs"
      label="应用与机器人"
    />
    <AppList
      v-show="tab === 'apps'"
      ref="list"
      :store="store"
      @count="(n) => (counts.apps = n)"
    />
    <div
      v-show="tab === 'robots'"
      class="stack"
    >
      <RobotSettings :store="store" />
      <RobotList @count="(n) => (counts.robots = n)" />
    </div>
  </AdminPage>
</template>

<style scoped>
.stack { display: flex; flex-direction: column; gap: 24px; }
</style>
