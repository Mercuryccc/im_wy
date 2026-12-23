/** 后台各接口共用：下载成文件、上传 multipart、把字段错误翻成中文。 */
import { ApiError } from '@im/core'
import { adminClient } from '../client'
import { expectFile, type FileResult } from './fetch'

export const rest = adminClient.rest

/** 发请求取一个文件，先不存；失败抛 ApiError。 */
export async function fetchFile(method: 'GET' | 'POST', path: string, body?: unknown): Promise<FileResult> {
  let file: FileResult | undefined
  await rest.request(method, path, { body, signal: expectFile((f) => (file = f)) })
  if (!file) throw new ApiError(0, 'internal', '没有收到文件，请重试')
  return file
}

/** 让浏览器把文件存下来，返回文件名。用户取消、浏览器拦截时页面不会知道，只给一次的文件要留着能再存。 */
export function saveFile(file: FileResult): string {
  const url = URL.createObjectURL(file.blob)
  const link = document.createElement('a')
  link.href = url
  link.download = file.name
  link.click()
  // 点击后浏览器才开始读内容，晚一点再释放
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
  return file.name
}

/** 发请求并把响应存成文件；失败抛 ApiError。 */
export const download = async (method: 'GET' | 'POST', path: string, body?: unknown): Promise<string> => saveFile(await fetchFile(method, path, body))

/** 上传一个文件（multipart，字段名 file）：连接层只认 Blob 请求体，这里自己拼好分段。 */
export function upload<T>(path: string, file: File): Promise<T> {
  const boundary = `----im-admin-${crypto.getRandomValues(new Uint32Array(4)).join('')}`
  const name = file.name.replace(/["\r\n]/g, '_')
  const head = `--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="${name}"\r\nContent-Type: application/octet-stream\r\n\r\n`
  const body = new Blob([head, file, `\r\n--${boundary}--\r\n`])
  return rest.post<T>(path, body, { headers: { 'Content-Type': `multipart/form-data; boundary=${boundary}` } })
}

const REASONS: Record<string, string> = {
  required: '必填',
  invalid: '格式不对',
  too_long: '太长了',
  too_many: '数量太多',
  out_of_range: '超出允许的范围',
  not_found: '不存在，请刷新后重试',
  duplicate: '有重复',
  not_direct_member: '只能选本部门的直属人员',
  account_disabled: '账号已禁用',
  root_cannot_move: '最上级部门不能移动',
  cycle: '不能移到自己或自己的下级部门下面',
  isolated: '移动后会和一条启用中的部门隔离规则冲突，请先改规则',
}

/** 弹窗里没有对应的输入框时：把字段错误写成一句话；不是字段错误的原样返回，给 failResult 用。 */
export const reasonOf = (e: unknown, extra: Record<string, string> = {}): unknown => Object.values(fieldErrors(e, extra))[0] ?? e

/** 接口返回的字段错误（details.fields：字段 → 原因）；其他错误返回空对象。 */
export function fieldErrors(e: unknown, extra: Record<string, string> = {}): Record<string, string> {
  if (!(e instanceof ApiError) || e.code !== 'invalid_request') return {}
  const fields = e.details.fields
  if (typeof fields !== 'object' || fields === null || Array.isArray(fields)) return {}
  return Object.fromEntries(
    Object.entries(fields as Record<string, string>).map(([k, v]) => [k, extra[`${k}.${v}`] ?? extra[v] ?? REASONS[v] ?? '不符合要求']),
  )
}
