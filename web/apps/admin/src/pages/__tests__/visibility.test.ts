import { ApiError } from '@im/core'
import type { AdminVisibilityRule } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import VisibilityPage from '../org/VisibilityPage.vue'
import { click, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const isolation: AdminVisibilityRule = { id: 1, kind: 'dept_isolation', enabled: true, depts: [{ id: 3, name: '信息技术部' }, { id: 4, name: '综合办公室' }], updated_at: '2026-12-20T01:12:00Z' }
const hiding: AdminVisibilityRule = {
  id: 2, kind: 'user_hidden', enabled: false, hidden_users: [{ id: 12, display_name: '赵磊' }], visible_depts: [{ id: 3, name: '信息技术部' }], visible_users: [{ id: 41, display_name: '周敏' }], updated_at: '2026-12-20T01:12:00Z',
}
const row = (text: string): HTMLElement => [...document.querySelectorAll<HTMLElement>('.el-table__row')].find((r) => r.textContent!.includes(text))!
const inRow = async (text: string, button: string): Promise<void> => {
  ;[...row(text).querySelectorAll('button')].find((b) => b.textContent!.trim() === button)!.click()
  await settle()
}

describe('通讯录可见性规则', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/visibility/rules', () => ({ items: [isolation, hiding] }))
  })

  it('列出规则：对象、效果和状态', async () => {
    await open(VisibilityPage)
    for (const part of ['2 条，1 条启用', '信息技术部 ↔ 综合办公室', '两个部门互相看不到、搜不到，不能发起单聊', '赵磊', '只对信息技术部、周敏可见；其他人看不到，也不能主动发起单聊', '已停用']) expect(pageText()).toContain(part)
    on('GET /admin/visibility/rules', () => ({ items: [] }))
    await open(VisibilityPage)
    expect(pageText()).toContain('没有例外规则，所有人互相可见')
  })

  it('停用和删除先确认，启用不用；出错也重新取列表', async () => {
    on('PATCH /admin/visibility/rules/1', () => ({ ...isolation, enabled: false }))
    on('PATCH /admin/visibility/rules/2', () => ({ ...hiding, enabled: true }))
    on('DELETE /admin/visibility/rules/1', () => {
      throw new ApiError(404, 'not_found', '规则不存在')
    })
    await open(VisibilityPage)
    await inRow('部门隔离', '停用')
    await shows('停用后立即失效：部门隔离 · 信息技术部 ↔ 综合办公室 不再生效，相关人员恢复全员可见。')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([])
    await click('.el-message-box button', '停用规则')
    expect(sent('PATCH /admin/visibility/rules/1')).toEqual([{ enabled: false }])
    await inRow('人员隐藏', '启用')
    expect(sent('PATCH /admin/visibility/rules/2')).toEqual([{ enabled: true }])
    await inRow('部门隔离', '删除')
    await shows('删除后立即失效')
    await vi.waitFor(() => click('.el-message-box button', '删除规则'))
    await shows('规则不存在')
    expect(sent('GET /admin/visibility/rules')).toHaveLength(4)
  })
})
