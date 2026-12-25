<script setup lang="ts">
/** 模型与路由（原型 Admin），只有系统管理员能进。 */
import type { AIProvider } from '@im/protocol'
import { ref, shallowRef } from 'vue'
import { AdminPage } from '../../components/common'
import ProviderCard from './ProviderCard.vue'
import PublicCard from './PublicCard.vue'
import RouteCard from './RouteCard.vue'

const providers = shallowRef<AIProvider[]>([])
const card = ref<InstanceType<typeof ProviderCard>>()
const routes = ref<InstanceType<typeof RouteCard>>()
function refresh(): void {
  void card.value?.reload()
  routes.value?.reload()
}
</script>

<template>
  <AdminPage
    title="模型与路由"
    desc="所有模型都通过 OpenAI 兼容接口接入；每项能力指定首选和备选模型，首选不可用时自动切换。"
  >
    <ProviderCard
      ref="card"
      @change="(rows) => (providers = rows)"
      @used="routes?.reload()"
    />
    <RouteCard
      ref="routes"
      :providers="providers"
    />
    <PublicCard
      :providers="providers"
      @change="refresh"
    />
  </AdminPage>
</template>
