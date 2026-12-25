import { toast } from '../im/notify'

/** 问文件库、问这份文件的问题最多这么多字（ai.md「知识库问答」）。 */
export const QUESTION_MAX = 2000

/** 粘贴的放不下时浏览器只留前面的，说明一声。 */
export function warnPasteOver(e: ClipboardEvent, limit: number): void {
  const el = e.currentTarget as HTMLInputElement | HTMLTextAreaElement
  const pasted = e.clipboardData?.getData('text/plain') ?? ''
  if (el.value.length - (el.selectionEnd! - el.selectionStart!) + pasted.length > limit) toast(`最多 ${limit} 字，超出的没有粘贴进来`, 'warn')
}
