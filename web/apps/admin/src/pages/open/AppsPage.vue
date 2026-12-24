<script setup lang="ts">
/** 应用与机器人（原型 AdminApps），只有系统管理员能进。 */
import { AdminPage } from '../../components/common'
import AppList from './AppList.vue'
</script>

<template>
  <AdminPage
    title="应用与机器人"
    desc="登记接入的脚本和内网系统，限定每个应用能做什么、对谁可见；开启单点登录的系统用本系统账号登录。群机器人也在这里管理。"
  >
    <AppList />
  </AdminPage>
</template>
