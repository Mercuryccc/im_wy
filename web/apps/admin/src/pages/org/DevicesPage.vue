<script setup lang="ts">
/** 登录与终端管控（原型 AdminDevices；接口 docs/api/http/admin.md「终端管控」「登录限制与密码策略」）。只有系统管理员能用。 */
import { AdminPage } from '../../components/common'
import DeviceList from './DeviceList.vue'
import LockedUsers from './LockedUsers.vue'
import LoginPolicy from './LoginPolicy.vue'
</script>

<template>
  <AdminPage
    title="登录与终端管控"
    desc="查看在线终端、强制下线或清除终端本地数据，设置登录 IP 段、设备数和密码策略。"
  >
    <DeviceList />
    <LoginPolicy />
    <LockedUsers />
  </AdminPage>
</template>
