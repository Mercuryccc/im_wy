// @vitest-environment node
import { expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { meId } from '../../im/session'
import { deptId, query, selectedUserId } from '../state'

vi.mock('../../im/session', async () => ({ meId: (await import('vue')).ref(9) }))

it('退出登录后清掉搜索词、选中的人和部门；登录时不动', async () => {
  const me = meId as unknown as { value: number }
  const now = () => [deptId.value, query.value, selectedUserId.value]
  deptId.value = 3
  query.value = '张'
  selectedUserId.value = 17
  me.value = 0
  await nextTick()
  expect(now()).toEqual([0, '', undefined])
  query.value = '李'
  me.value = 12
  await nextTick()
  expect(now()).toEqual([0, '李', undefined])
})
