<script setup lang="ts">
/** 文件库的弹窗：放在工作区（.sheet）里，同时只显示一个。 */
import { computed, ref, watch } from 'vue'
import { plainName, spaceTitle } from '@im/core'
import ImDialog from '../components/ImDialog.vue'
import MembersDialog from './MembersDialog.vue'
import MoveDialog from './MoveDialog.vue'
import NameDialog from './NameDialog.vue'
import SendDialog from './SendDialog.vue'
import ShareDialog from './ShareDialog.vue'
import VersionsDrawer from './VersionsDrawer.vue'
import { meId } from '../im/session'
import { closeDialog, dialog, emptyTrash, purge, remove, restoreEntry, type Refusal } from './actions'

interface Confirm {
  title: string
  text: string
  action: string
  danger: boolean
  run: () => Promise<Refusal | undefined>
}

const confirm = computed<Confirm | undefined>(() => {
  const d = dialog.value
  switch (d?.kind) {
    case 'delete': {
      const dir = d.entry.kind === 'dir'
      const shares = d.entry.share_count
        ? `\n\n这个文件夹共享给了 ${d.entry.share_count} 人，删除后共享一起取消，恢复后要重新共享。`
        : ''
      return {
        title: dir ? '删除文件夹' : '删除文件',
        text: `“${plainName(d.entry.name)}”${dir ? '和里面的全部内容' : '和它的全部历史版本'}会移到回收站，到期前可以恢复。${shares}`,
        action: '删除',
        danger: true,
        run: () => remove(d.entry),
      }
    }
    case 'purge':
      return {
        title: '彻底删除',
        text: `“${plainName(d.entry.name)}”${d.entry.kind === 'dir' ? '和里面的全部内容' : '和它的全部历史版本'}会从服务器上删掉，不能恢复。`,
        action: '彻底删除',
        danger: true,
        run: () => purge(d.entry),
      }
    case 'empty-trash':
      return {
        title: '清空回收站',
        text: `“${spaceTitle(d.space, meId.value)}”的回收站里的全部内容会从服务器上删掉，不能恢复。`,
        action: '全部删除',
        danger: true,
        run: () => emptyTrash(d.space),
      }
    case 'restore':
      return {
        title: '换个名称恢复',
        text: `原来的位置已经有“${plainName(d.entry.name)}”，恢复为“${plainName(d.suggested)}”？`,
        action: '恢复',
        danger: false,
        run: () => restoreEntry(d.entry, plainName(d.suggested)),
      }
    default:
      return undefined
  }
})

const busy = ref(false)
const problem = ref('')
watch(dialog, () => (problem.value = ''))

async function onConfirm(): Promise<void> {
  busy.value = true
  problem.value = (await confirm.value?.run())?.problem ?? ''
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
  <ShareDialog
    v-else-if="dialog?.kind === 'share'"
    :entry="dialog.entry"
  />
  <MembersDialog
    v-else-if="dialog?.kind === 'members'"
    :space="dialog.space"
  />
  <VersionsDrawer
    v-else-if="dialog?.kind === 'versions'"
    :entry="dialog.entry"
    @close="closeDialog"
  />
  <ImDialog
    v-else-if="confirm"
    :title="confirm.title"
    :confirm-text="confirm.action"
    :danger="confirm.danger"
    :busy="busy"
    @cancel="closeDialog"
    @confirm="onConfirm"
  >
    <p class="tx">
      {{ confirm.text }}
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
  white-space: pre-line;
  overflow-wrap: anywhere;
}
</style>
