/** 业务页面测试共用：挂页面、找元素、填表单和示例数据；接口的响应用 fake-client 登记。 */
import { mount } from '@vue/test-utils'
import type { AdminDept, AdminUser } from '@im/protocol'
import ElementPlus, { ElMessage } from 'element-plus'
import { createPinia, setActivePinia } from 'pinia'
import { afterAll, expect, vi } from 'vitest'
import type { Component, Plugin } from 'vue'
import { useAuthStore, type AdminRole } from '../../auth'
import { on, resetClient } from './fake-client'

const wait = (ms = 0): Promise<void> => new Promise((r) => setTimeout(r, ms))
let mounted: { unmount: () => void } | undefined

function close(): void {
  mounted?.unmount()
  mounted = undefined
  document.body.innerHTML = ''
  ElMessage.closeAll()
}
// 提示条过 3 秒自动关：文件跑完时先关掉，免得测试环境拆了以后才动，报“没有处理的错误”
afterAll(async () => {
  close()
  await wait(60)
})

/** 每个用例开始前调：清掉上一个页面、请求记录和登记的响应。 */
export function reset(): void {
  close()
  resetClient()
  // 人员页面打开就会取注册申请（页签上的数字）
  on('GET /admin/registrations', () => ({ items: [], total: 0, pending_count: 0 }))
}

/** 挂一个页面：真的 Element Plus，弹窗和抽屉也在 document.body 里；要用真的路由时放在 plugins 里。 */
export async function open(page: Component, props: Record<string, unknown> = {}, role: AdminRole = 'sysadmin', deptIds: number[] = [], plugins: Plugin[] = []): Promise<void> {
  // jsdom 没有 ResizeObserver，el-table 要用
  globalThis.ResizeObserver ??= class {
    observe(): void {}
    unobserve(): void {}
    disconnect(): void {}
  }
  close()
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().$patch({ loaded: true, identity: { id: 9, username: 'IT0021', display_name: '王强', roles: [role], deptIds } })
  // test-utils 默认把动画组件换成空壳，弹窗就不会发“收起完成”，关了也不清内容、不能再打开；这里用真的
  mounted = mount(page, { props, attachTo: document.body, global: { plugins: [pinia, ElementPlus, ...plugins], stubs: { transition: false, 'transition-group': false, RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' } } } })
  await settle()
}

/** 等请求返回、界面更新完。 */
export async function settle(): Promise<void> {
  for (let i = 0; i < 4; i++) await wait(5)
}

/** 正在收起的（例如刚点了“取消”的确认框）还在页面上，也算看不见：机器慢时要好一会儿才拿掉。 */
export const visible = (el: Element): boolean => !el.closest('[style*="display: none"], [class*="-leave-active"]')

/** 找看得见的元素：文字相同，或 aria-label 相同；有多个时取最后一个（弹窗在后面）。 */
export function byText(selector: string, text: string): HTMLElement {
  const hits = [...document.querySelectorAll<HTMLElement>(selector)].filter(
    (el) => visible(el) && (el.textContent?.trim() === text || el.getAttribute('aria-label') === text),
  )
  if (!hits.length) throw new Error(`找不到 ${selector}「${text}」`)
  return hits.at(-1)!
}

export async function click(selector: string, text: string): Promise<void> {
  byText(selector, text).click()
  await settle()
}

/** 等确认框出来，在里面输入文字，再点按钮。 */
export async function typeConfirm(text: string, button: string): Promise<void> {
  const input = await vi.waitFor(() => {
    const hit = [...document.querySelectorAll<HTMLInputElement>('.el-message-box input')].filter(visible).at(-1)
    if (!hit) throw new Error('确认框还没有出来')
    return hit
  })
  input.value = text
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await click('.el-message-box button', button)
}

/** 点开下拉菜单，返回其中一项。 */
export async function menuItem(trigger: string, item: string): Promise<HTMLElement> {
  const button = byText('button', trigger)
  button.click()
  // 每个按钮有自己的菜单，刚关上的那个可能还没收起
  return vi.waitFor(() => byText(`[aria-labelledby="${button.id}"] .el-dropdown-menu__item`, item))
}

/** 填输入框：按占位文字或 aria-label 找。 */
export async function fill(label: string, value: string): Promise<void> {
  const input = [...document.querySelectorAll<HTMLInputElement>('input, textarea')].filter((el) => visible(el) && [el.placeholder, el.getAttribute('aria-label')].includes(label)).at(-1)
  if (!input) throw new Error(`找不到输入框「${label}」`)
  input.value = value
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
  await settle()
}

/** 人员选择框：输入文字，等检索结果出来，点其中一个人。 */
export async function choose(label: string, q: string, name: string): Promise<void> {
  await fill(label, q)
  const item = await vi.waitFor(() => {
    const hit = [...document.querySelectorAll<HTMLElement>('.el-select-dropdown__item')].filter((el) => visible(el) && el.textContent!.trim().startsWith(name)).at(-1)
    if (!hit) throw new Error(`没有列出「${name}」`)
    return hit
  })
  point(item)
  item.click()
  await settle()
}

/** 鼠标移到选项上（高亮它）；真的点击前一定会经过这一步。 */
export const point = (item: HTMLElement): void => void item.dispatchEvent(new MouseEvent('mousemove', { bubbles: true }))

/** 在输入框里按一个键。 */
export async function press(label: string, code: string): Promise<void> {
  byText('input', label).dispatchEvent(new KeyboardEvent('keydown', { code, key: code, bubbles: true }))
  await settle()
}

export const pageText = (): string => (document.body.textContent ?? '').replace(/\s+/g, ' ')

/** 等页面上出现这段文字：表单的错误说明晚 100 毫秒才显示。 */
export const shows = (text: string): Promise<void> => vi.waitFor(() => expect(pageText()).toContain(text))

const dept = (id: number, parent: number | undefined, name: string, sort: number, total: number): AdminDept => ({
  id, parent_id: parent, name, sort, leaders: [], admins: [], member_count: total, total_count: total,
})

/** 示例部门：本单位 → 综合办公室、信息技术部 →（运维组、网络与安全组）。 */
export const DEPTS: AdminDept[] = [
  dept(1, undefined, '本单位', 0, 8),
  dept(3, 1, '信息技术部', 2, 6),
  dept(4, 1, '综合办公室', 1, 2),
  dept(33, 3, '网络与安全组', 2, 1),
  dept(32, 3, '运维组', 1, 1),
]

/** 登记人员列表，和其中每个人的最新资料（打开编辑、保存前会单独取）。 */
export function people(...list: AdminUser[]): void {
  on('GET /admin/users', () => ({ items: list, total: list.length }))
  for (const u of list) on(`GET /admin/users/${u.id}`, () => u)
}

export function user(over: Partial<AdminUser> = {}): AdminUser {
  return {
    id: 17, display_name: '张伟', username: 'IT0012', employee_no: 'IT0012', phone: '13800000012', depts: [{ dept_id: 33, title: '网络工程师', primary: true, sort: 1 }],
    roles: [], state: 'active', source: 'import', builtin: false, created_at: '2026-09-24T15:32:00Z', ...over,
  }
}
