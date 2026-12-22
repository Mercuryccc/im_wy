<script setup lang="ts">
/** 文件库的弹窗：放在工作区（.sheet）里，同时只显示一个。 */
import SendDialog from './SendDialog.vue'
import { closeDialog, dialog } from './actions'
</script>

<template>
  <SendDialog
    v-if="dialog?.kind === 'send'"
    :file="dialog.file"
    @close="closeDialog"
  />
</template>
