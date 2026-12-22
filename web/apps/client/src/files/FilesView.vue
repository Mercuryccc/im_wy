<script setup lang="ts">
/** 文件库的工作区：文件列表或回收站，右边是文件详情，弹窗盖在上面。 */
import { computed } from 'vue'
import FileDetails from './FileDetails.vue'
import FilesDialogs from './FilesDialogs.vue'
import FilesPane from './FilesPane.vue'
import TrashPane from './TrashPane.vue'
import { searching } from './search'
import { currentSpace, route } from './state'

const trash = computed(() => (route.value.at === 'trash' && !searching.value ? currentSpace.value : undefined))
</script>

<template>
  <TrashPane
    v-if="trash"
    :key="trash.id"
    :space="trash"
  />
  <FilesPane v-else />
  <FileDetails />
  <FilesDialogs />
</template>
