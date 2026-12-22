<script setup lang="ts">
/** 文件库的弹窗：放在工作区（.sheet）里，同时只显示一个。 */
import { ref, watch } from 'vue'
import ImDialog from '../components/ImDialog.vue'
import MoveDialog from './MoveDialog.vue'
import NameDialog from './NameDialog.vue'
import SendDialog from './SendDialog.vue'
import { closeDialog, dialog, remove } from './actions'

const busy = ref(false)
const problem = ref('')
watch(dialog, () => (problem.value = ''))

async function onDelete(): Promise<void> {
  if (dialog.value?.kind !== 'delete') return
  busy.value = true
  problem.value = (await remove(dialog.value.entry))?.problem ?? ''
  busy.value = false
}
</script>

<template>
  <SendDialog
    v-if="dialog?.kind === 'send'"
    :file="dialog.file"
    @close="closeDialog"
  />
  <NameDialog
    v-else-if="dialog?.kind === 'mkdir' || dialog?.kind === 'rename'"
    :target="dialog"
    @close="closeDialog"
  />
  <MoveDialog
    v-else-if="dialog?.kind === 'move'"
    :entry="dialog.entry"
    @close="closeDialog"
  />
  <ImDialog
    v-else-if="dialog?.kind === 'delete'"
    :title="dialog.entry.kind === 'dir' ? '删除文件夹' : '删除文件'"
    confirm-text="删除"
    danger
    :busy="busy"
    @cancel="closeDialog"
    @confirm="onDelete"
  >
    <p class="tx">
      “{{ dialog.entry.name }}”{{ dialog.entry.kind === 'dir' ? '和里面的全部内容' : '和它的全部历史版本' }}会移到回收站，到期前可以恢复。
    </p>
    <p
      v-if="dialog.entry.share_count"
      class="tx"
    >
      这个文件夹共享给了 {{ dialog.entry.share_count }} 人，删除后共享一起取消，恢复后要重新共享。
    </p>
    <span
      v-if="problem"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
  </ImDialog>
</template>

<style scoped>
.tx {
  margin: 0;
  overflow-wrap: anywhere;
}
</style>
