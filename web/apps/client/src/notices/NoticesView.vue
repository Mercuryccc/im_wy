<script setup lang="ts">
/** 公告页的工作区：列表，或公告详情；本人发布的，右边是阅读统计。 */
import NoticeDetail from './NoticeDetail.vue'
import NoticeList from './NoticeList.vue'
import NoticeStats from './NoticeStats.vue'
import { route } from './route'
import { detail } from './state'
</script>

<template>
  <template v-if="route.at === 'detail'">
    <NoticeDetail :key="route.id" />
    <NoticeStats
      v-if="detail?.notice?.published_by_me && detail.status === 'ready'"
      :key="detail.id"
      :notice="detail.notice"
    />
  </template>
  <NoticeList
    v-else-if="route.at === 'list'"
    :tab="route.tab"
  />
</template>
