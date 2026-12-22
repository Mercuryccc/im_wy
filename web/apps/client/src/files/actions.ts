/**
 * 对文件库里一个文件或文件夹能做的事：下载、复制链接、发到会话，以及打开对应的弹窗。
 * 弹窗同时只有一个，放在 dialog 里，由 FilesDialogs.vue 显示。
 */
import { computed, shallowRef } from 'vue'
import { conversationCaps, conversationTitle, spaceErrorText, type StoredConversation } from '@im/core'
import type { FileRef, SpaceEntry } from '@im/protocol'
import { im } from '../client'
import { copyText } from '../im/clipboard'
import { toast } from '../im/notify'
import { convEntries, meId } from '../im/session'
import { downloadFile, messageSender } from '../im/transfers'

export type FilesDialog = { kind: 'send'; file: FileRef }

export const dialog = shallowRef<FilesDialog>()

export function closeDialog(): void {
  dialog.value = undefined
}

export function download(file: FileRef | undefined): void {
  if (file) void downloadFile({ id: file.id, name: file.name ?? '文件', size: file.size ?? 0 })
}

/** 复制链接：地址由服务端给出，只有详情里有，列表里的行要先取一次。 */
export async function copyLink(entry: Pick<SpaceEntry, 'id' | 'space_id' | 'link'>): Promise<void> {
  try {
    const link = entry.link ?? (await im.spaces.entry(entry.space_id, entry.id)).link
    if (link && (await copyText(link))) toast('链接已复制，有权限的同事可以打开', 'ok')
    else toast('没有复制成功，请重试', 'warn')
  } catch (e) {
    toast(spaceErrorText(e, '没有取到链接'), 'bad', 4000)
  }
}

/** 能发到哪些会话：在里面、能发言的，按最近的消息在前；不含 AI 对话和应用会话。 */
export const sendTargets = computed<StoredConversation[]>(() =>
  convEntries.value
    .filter((e) => e.kind === 'conv' && e.conv.type !== 'app' && conversationCaps(e.conv, meId.value).canSend)
    .map((e) => e.conv),
)

/** 发到会话：按文件消息发，服务端为会话新建一条文件记录，不重复上传。 */
export async function sendToConv(file: FileRef, conv: StoredConversation): Promise<void> {
  closeDialog()
  try {
    await messageSender.send?.(conv.id, 'file', { file: { id: file.id, name: file.name, size: file.size, mime: file.mime } })
    toast(`已发到「${conversationTitle(conv)}」`, 'ok')
  } catch (e) {
    toast(spaceErrorText(e, '没有发出去，请重试'), 'bad', 4000)
  }
}
