<script setup lang="ts">
/** 占位页：业务页面由开发 A 按「后台页面写法.md」实现，见路由 meta 的交付项。 */
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import AdminPage from '../components/common/AdminPage.vue'

const route = useRoute()
const title = computed(() => (route.meta.title as string) ?? '页面')
const deliverable = computed(() => (route.meta.deliverable as string) ?? '')
</script>

<template>
  <AdminPage
    :title="title"
    :desc="`本页面由交付项 ${deliverable}（开发 A）实现。`"
  >
    <div class="ph">
      占位：业务页面尚未实现。
    </div>
  </AdminPage>
</template>

<style scoped>
.ph {
  padding: var(--s10); text-align: center; color: var(--ink4); font-size: 13px;
  background: var(--card); border: 1px dashed var(--card-ln); border-radius: var(--r-card);
}
</style>
