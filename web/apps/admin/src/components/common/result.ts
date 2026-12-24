/**
 * 结果提示（后台框架交付项）：成功/失败统一走这里，样式与文案规则一致。
 * 成功一句话说明结果；失败优先展示服务端 ApiError 的 msg（可直接展示）。
 */
import { ElMessage } from 'element-plus'
import { ApiError } from '@im/core'

export function okResult(msg = '操作成功'): void {
  ElMessage.success(msg)
}

/** 没有出错，但是没有做成，或者只做了一部分。 */
export function warnResult(msg: string): void {
  ElMessage.warning(msg)
}

/** 失败提示：传接口错误时显示服务端的说明，传文字时原样显示。 */
export function failResult(e: unknown): void {
  const msg = e instanceof ApiError ? e.msg : typeof e === 'string' ? e : '操作失败，请重试'
  ElMessage.error(msg)
}

/** 包装一次写操作：统一成功提示、失败提示与异常传递。 */
export async function runWrite(action: () => Promise<void>, successMsg = '操作成功'): Promise<void> {
  try {
    await action()
    okResult(successMsg)
  } catch (e) {
    failResult(e)
    throw e
  }
}
