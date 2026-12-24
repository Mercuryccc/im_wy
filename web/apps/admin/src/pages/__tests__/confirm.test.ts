import { beforeEach, expect, it, vi } from 'vitest'

const box = vi.hoisted(() => ({ confirm: vi.fn(), prompt: vi.fn(), close: vi.fn() }))
vi.mock('element-plus', () => ({ ElMessageBox: box }))
const { closeMessageBoxes, confirmDanger } = await import('../../components/common/useConfirm')

beforeEach(() => Object.values(box).forEach((f) => f.mockReset()))

it('回登录页时关掉确认框：等着的确认按取消返回（ElMessageBox.close 只关框，不会让它返回）', async () => {
  box.confirm.mockReturnValue(new Promise(() => {}))
  box.prompt.mockReturnValue(new Promise(() => {}))
  const asked = [confirmDanger('停用张伟（工号 A0001）？'), confirmDanger('移除？', { typeInput: '运维组' })]
  closeMessageBoxes()
  await expect(Promise.all(asked)).resolves.toEqual([false, false])
  expect(box.close).toHaveBeenCalledTimes(1)
})

it('确认返回 true，取消返回 false', async () => {
  box.confirm.mockResolvedValueOnce('confirm').mockRejectedValueOnce('cancel')
  await expect(confirmDanger('停用？')).resolves.toBe(true)
  await expect(confirmDanger('停用？')).resolves.toBe(false)
  closeMessageBoxes()
})
