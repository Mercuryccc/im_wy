<script setup lang="ts">
/** 应用与机器人（原型 AdminApps），只有系统管理员能进。 */
import { ref } from 'vue'
import { AdminPage } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import AppList from './AppList.vue'

const list = ref<InstanceType<typeof AppList>>()
</script>

<template>
  <AdminPage
    title="应用与机器人"
    desc="登记接入的脚本和内网系统，限定每个应用能做什么、对谁可见；开启单点登录的系统用本系统账号登录。群机器人也在这里管理。"
  >
    <template #actions>
      <el-button
        type="primary"
        @click="list?.create()"
      >
        <MenuIcon
          name="plus"
          :size="16"
        />登记新应用
      </el-button>
    </template>
    <AppList ref="list" />
  </AdminPage>
</template>
