/**
 * 危险操作二次确认（后台框架交付项：把二次确认做进组件）。
 *
 * 用法：`if (!(await confirmDanger('禁用该账号？', { detail: '禁用后其全部终端立即下线' }))) return`
 * 影响面大的操作传 `typeInput: '要操作的对象名'`，要求用户手动输入对象名才能确认。
 */
import { ElMessageBox } from 'element-plus'
import { h, type VNode } from 'vue'
import { useAuthStore } from '../../auth'

export interface ConfirmOptions {
  /** 标题，默认“危险操作”。 */
  title?: string
  /** 补充说明（第二行起的小字）：会发生什么、能不能恢复；有好几条时传数组，一条一行。 */
  detail?: string | string[]
  /** 确认按钮文字，默认“确认执行”。 */
  confirmText?: string
  /** 需要用户输入这段文字才能确认（高危操作，如“从列表移除”以上的）；空白多几个少几个都算一致。 */
  typeInput?: string
  /** 确认按钮用红色，默认是；不会破坏什么的（恢复账号）传 false。 */
  danger?: boolean
  /** 离开页面前的询问要传：浏览器后退时地址已经变了，默认会把刚弹出的确认框关掉。 */
  leaving?: boolean
}

/** 网页把连续的空白显示成一个空格，照着看到的输入、复制都是一个：比较前两边都这样整理。 */
const tidy = (text: string): string => text.replace(/\s+/g, ' ').trim()

function content(lines: Array<string | undefined>): VNode {
  return h('div', { class: 'confirm-box' }, lines.filter(Boolean).map((line) => h('p', line)))
}

/** 正开着的确认框：调用后按取消返回。 */
const pending = new Set<() => void>()

/** 关掉全部弹出的确认框、提示框（回登录页时），没确认的按取消处理。ElMessageBox.close() 只关框，不会让等着的确认返回。 */
export function closeMessageBoxes(): void {
  ElMessageBox.close()
  for (const cancel of pending) cancel()
}

/** 登录已经失效：请求晚到的结果不再弹出来，框里有姓名工号，会留在登录页上。 */
const signedOut = (): boolean => !useAuthStore().identity

/** 列出操作结果的提示框，一条一行，只有“知道了”。 */
export function showResult(title: string, lines: string[]): void {
  if (signedOut()) return
  void ElMessageBox.alert(content(lines), title, { confirmButtonText: '知道了' }).catch(() => undefined)
}

export async function confirmDanger(message: string, options: ConfirmOptions = {}): Promise<boolean> {
  if (signedOut()) return false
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
  const { title = '危险操作', detail, confirmText = '确认执行', typeInput, danger = true, leaving = false } = options
  const common = { confirmButtonText: confirmText, cancelButtonText: '取消', confirmButtonClass: danger ? 'el-button--danger' : 'el-button--primary', closeOnClickModal: false, closeOnHashChange: !leaving }
  const lines = [detail ?? ''].flat()
  try {
    if (typeInput) {
      await ElMessageBox.prompt(content([message, ...lines, `请输入“${typeInput}”以确认`]), title, {
        ...common,
        inputValidator: (value: string | null) => tidy(value ?? '') === tidy(typeInput) || '输入不一致',
      })
      return true
    }
    await ElMessageBox.confirm(content([message, ...lines]), title, common)
    return true
  } catch {
    return false // 用户取消
  }
}
