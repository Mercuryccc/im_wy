/**
 * 危险操作二次确认（后台框架交付项：把二次确认做进组件）。
 *
 * 用法：`if (!(await confirmDanger('禁用该账号？', { detail: '禁用后其全部终端立即下线' }))) return`
 * 影响面大的操作传 `typeInput: '要操作的对象名'`，要求用户手动输入对象名才能确认。
 */
import { ElMessageBox } from 'element-plus'

export interface ConfirmOptions {
  /** 补充说明（第二行小字）。 */
  detail?: string
  /** 确认按钮文字，默认“确认执行”。 */
  confirmText?: string
  /** 需要用户输入这段文字才能确认（高危操作，如“从列表移除”以上的）。 */
  typeInput?: string
}

/** 正开着的确认框：调用后按取消返回。 */
const pending = new Set<() => void>()

/** 关掉全部弹出的确认框、提示框（回登录页时），没确认的按取消处理。ElMessageBox.close() 只关框，不会让等着的确认返回。 */
export function closeMessageBoxes(): void {
  ElMessageBox.close()
  for (const cancel of pending) cancel()
}

export async function confirmDanger(message: string, options: ConfirmOptions = {}): Promise<boolean> {
  let cancel!: () => void
  const closed = new Promise<boolean>((resolve) => (cancel = () => resolve(false)))
  pending.add(cancel)
  try {
    return await Promise.race([ask(message, options), closed])
  } finally {
    pending.delete(cancel)
  }
}

async function ask(message: string, options: ConfirmOptions): Promise<boolean> {
  const { detail, confirmText = '确认执行', typeInput } = options
  try {
    if (typeInput) {
      const { value } = await ElMessageBox.prompt(
        `${message}${detail ? `\n${detail}` : ''}\n请输入「${typeInput}」以确认`,
        '危险操作',
        {
          confirmButtonText: confirmText,
          cancelButtonText: '取消',
          inputPattern: new RegExp(`^${typeInput}$`),
          inputErrorMessage: '输入不一致',
        } as Parameters<typeof ElMessageBox.prompt>[2],
      )
      return value === typeInput
    }
    await ElMessageBox.confirm(message, '危险操作', {
      detail,
      type: 'warning',
      confirmButtonText: confirmText,
      cancelButtonText: '取消',
      confirmButtonClass: 'el-button--danger',
    } as Parameters<typeof ElMessageBox.confirm>[2])
    return true
  } catch {
    return false // 用户取消
  }
}
