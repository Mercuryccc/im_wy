import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'

const box = vi.hoisted(() => ({ confirm: vi.fn(), prompt: vi.fn(), alert: vi.fn(), close: vi.fn() }))
vi.mock('element-plus', () => ({ ElMessageBox: box }))
vi.mock('../../client', () => ({ adminClient: {} }))
const { closeMessageBoxes, confirmDanger, showResult } = await import('../../components/common/useConfirm')
const { useAuthStore } = await import('../../auth')

beforeEach(() => {
  Object.values(box).forEach((f) => f.mockReset())
  box.alert.mockResolvedValue('confirm')
  setActivePinia(createPinia())
  useAuthStore().identity = { id: 9, username: 'IT0021', display_name: '王强', roles: ['sysadmin'], deptIds: [] }
})

it('登录已经失效：晚到的确认框、结果框都不弹', async () => {
  showResult('已禁用 1 人，1 人没有成功', ['李娜（IT0002）：没有成功'])
  expect(box.alert).toHaveBeenCalledTimes(1)
  useAuthStore().identity = undefined
  showResult('已禁用 1 人，1 人没有成功', ['李娜（IT0002）：没有成功'])
  await expect(confirmDanger('把张伟设为系统管理员？')).resolves.toBe(false)
  await expect(confirmDanger('移除？', { typeInput: '运维组' })).resolves.toBe(false)
  expect([box.alert, box.confirm, box.prompt].map((f) => f.mock.calls.length)).toEqual([1, 0, 0])
})

it('回登录页时关掉确认框：等着的确认按取消返回（ElMessageBox.close 只关框，不会让它返回）', async () => {
  box.confirm.mockReturnValue(new Promise(() => {}))
  box.prompt.mockReturnValue(new Promise(() => {}))
  const asked = [confirmDanger('停用张伟（工号 A0001）？'), confirmDanger('移除？', { typeInput: '运维组' })]
  closeMessageBoxes()
  await expect(Promise.all(asked)).resolves.toEqual([false, false])
  expect(box.close).toHaveBeenCalledTimes(1)
})

it('确认按钮默认是红的；不会破坏什么的用主色', async () => {
  box.confirm.mockResolvedValue('confirm')
  await confirmDanger('禁用？')
  await confirmDanger('恢复张伟的账号？', { danger: false })
  expect(box.confirm.mock.calls.map((c) => (c[2] as { confirmButtonClass: string }).confirmButtonClass)).toEqual(['el-button--danger', 'el-button--primary'])
})

it('确认返回 true，取消返回 false', async () => {
  box.confirm.mockResolvedValueOnce('confirm').mockRejectedValueOnce('cancel')
  await expect(confirmDanger('停用？')).resolves.toBe(true)
  await expect(confirmDanger('停用？')).resolves.toBe(false)
  closeMessageBoxes()
})
