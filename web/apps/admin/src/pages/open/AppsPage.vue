<script setup lang="ts">
/** 应用与机器人（原型 AdminApps），只有系统管理员能进。 */
import type { OpenApp } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { AdminPage, PageTabs, failResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { useDepts } from '../org/useDepts'
import AppList from './AppList.vue'
import CallList from './CallList.vue'
import RobotList from './RobotList.vue'
import RobotSettings from './RobotSettings.vue'

const store = useDepts()
onMounted(async () => {
  await store.load()
  if (store.error.value) failResult(store.error.value)
})

const list = ref<InstanceType<typeof AppList>>()
const tab = ref<'apps' | 'robots' | 'calls'>('apps')
const apps = ref<OpenApp[]>()
const robots = ref<number>()
const tabs = computed(() => [
  { key: 'apps' as const, label: '应用', count: apps.value?.length },
  { key: 'robots' as const, label: '群机器人', count: robots.value },
  { key: 'calls' as const, label: '调用记录' },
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
      @listed="(list) => (apps = list)"
    />
    <div
      v-show="tab === 'robots'"
      class="stack"
    >
      <RobotSettings :store="store" />
      <RobotList @count="(n) => (robots = n)" />
    </div>
    <!-- 查一次就记一条操作日志：打开这个页签才查，换到别的页签再回来不重新查 -->
    <KeepAlive>
      <CallList
        v-if="tab === 'calls'"
        :apps="apps ?? []"
      />
    </KeepAlive>
  </AdminPage>
</template>

<style scoped>
.stack { display: flex; flex-direction: column; gap: 24px; }
</style>
