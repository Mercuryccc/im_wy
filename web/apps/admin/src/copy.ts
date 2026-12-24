import { failResult, okResult } from './components/common'

/** 复制到剪贴板并提示；what 是要复制的东西，剪贴板用不了时（不是 HTTPS、没有授权）让人选中它手动复制。 */
export async function copyText(text: string, what: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    okResult('已复制')
  } catch {
    failResult(`剪贴板用不了，请选中${what}手动复制`)
  }
}
