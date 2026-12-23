import { ApiError } from '@im/core'
import type { AdminImport } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import ImportDialog from '../org/ImportDialog.vue'
import UsersPage from '../org/UsersPage.vue'
import { DEPTS, byText, click, open, pageText, reset, settle, shows, user } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))
vi.mock('../../api/http', async (original) => {
  const { fakeClient } = await import('./fake-client')
  return { ...(await original<object>()), download: async (method: string, path: string) => (await fakeClient.rest.request(method, path), '文件.xlsx') }
})

const report = (over: Partial<AdminImport> = {}): AdminImport => ({
  id: 4, file_name: '新入职.xlsx', file_size: 24 * 1024, status: 'checked', dept_rows: 0, new_depts: 1, user_rows: 18, ok_rows: 16, error_rows: 1, confirm_rows: 1,
  issues: [
    { sheet: 'users', row: 7, name: '张伟', column: '工号', level: 'error', code: 'employee_no_exists', msg: '工号 IT0012 已存在（信息技术部 · 张伟）' },
    { sheet: 'users', row: 12, name: '何静', column: '部门', level: 'confirm', code: 'dept_not_found', msg: '部门“后勤处”不存在，可先新建部门' },
  ],
  created_at: '2026-12-24T01:00:00Z', expires_at: '2026-12-24T01:30:00Z', ...over,
})
const finished = (available = true): AdminImport =>
  report({ status: 'done', result: { created_depts: 1, created_users: 16, skipped_rows: 2, finished_at: '2026-12-24T01:05:00Z', passwords_available: available, passwords_expire_at: '2026-12-24T01:35:00Z' } })

const dialog = ref<InstanceType<typeof ImportDialog>>()
const imported = vi.fn()
const Page = defineComponent({ setup: () => () => h(ImportDialog, { ref: dialog, pollMs: 1, onImported: imported }) })
async function show(): Promise<void> {
  await open(Page)
  await dialog.value!.show()
  await settle()
}
async function choose(name = '新入职.xlsx', size?: number): Promise<void> {
  const input = document.querySelector<HTMLInputElement>('input[type="file"]')!
  const file = new File(['x'], name)
  if (size) Object.defineProperty(file, 'size', { value: size })
  Object.defineProperty(input, 'files', { value: [file], configurable: true })
  input.dispatchEvent(new Event('change'))
  await settle()
}
const button = (text: string): HTMLButtonElement => byText('.el-dialog button', text) as HTMLButtonElement

describe('Excel 批量导入', () => {
  beforeEach(() => {
    reset()
    sessionStorage.clear()
    imported.mockClear()
    on('POST /admin/import', () => report())
    on('GET /admin/import/4', () => finished())
  })

  it('逐行显示错误原因和处理方式，确认后写入，完成后提示下载初始密码', async () => {
    on('POST /admin/import/4/confirm', () => report({ status: 'importing' }))
    on('GET /admin/import/4/issues', () => undefined)
    on('GET /admin/import/4/passwords', () => undefined)
    await show()
    await choose()
    for (const part of ['24 KB · 共 18 行 · 检查完成', '16行可导入', '1行有错误，不导入', '1行需确认，默认跳过', '1个部门将新建', '第 7 行 张伟工号 IT0012 已存在（信息技术部 · 张伟）不导入', '第 12 行 何静部门“后勤处”不存在，可先新建部门跳过']) expect(pageText()).toContain(part)
    await click('.el-dialog button', '下载问题清单')
    expect(sent('GET /admin/import/4/issues')).toHaveLength(1)
    await click('.el-dialog button', '导入 16 人')
    await shows('已新建 16 人、1 个部门，跳过 2 行。')
    expect(imported).toHaveBeenCalledTimes(1)
    on('GET /admin/import/4', () => finished(false))
    await click('.el-dialog button', '下载初始密码')
    expect(sent('GET /admin/import/4/passwords')).toHaveLength(1)
    expect(() => button('下载初始密码')).toThrow()
    expect(sessionStorage).toHaveLength(0)
  })

  it('没下载初始密码就关：先提醒；刷新页面后重新打开还能下载', async () => {
    on('POST /admin/import/4/confirm', () => finished())
    await show()
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await click('.el-dialog button', '关闭')
    await shows('初始密码还没有下载，先关闭？')
    await click('.el-message-box button', '取消')
    expect(button('下载初始密码')).toBeTruthy()
    await show() // 页面重新挂载
    expect(sent('GET /admin/import/4')).toHaveLength(1)
    expect(button('下载初始密码')).toBeTruthy()
  })

  it('文件不对时说明原因：格式、大小由页面先查，其余看服务端', async () => {
    await show()
    await choose('新入职.xls')
    await shows('请选择 .xlsx 文件')
    await choose('新入职.xlsx', 11 * 1024 * 1024)
    await shows('文件超过 10 MB')
    expect(sent('POST /admin/import')).toEqual([])
    on('POST /admin/import', () => {
      throw new ApiError(400, 'import_bad_file', '没有找到「人员」工作表，请用下载的模板填写', { reason: 'bad_header' })
    })
    await choose()
    await shows('没有找到「人员」工作表，请用下载的模板填写')
    expect(byText('.el-dialog button b', '选择或拖入 Excel 文件')).toBeTruthy()
  })

  it('没有能导入的行不能确认；检查结果过期后要重新选择；写入失败说明没有导入', async () => {
    on('POST /admin/import', () => report({ ok_rows: 0 }))
    await show()
    await choose()
    expect(button('导入 0 人').disabled).toBe(true)
    on('POST /admin/import', () => report())
    on('POST /admin/import/4/confirm', () => {
      throw new ApiError(410, 'import_expired', '校验结果已过期或已经导入，请重新上传')
    })
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await shows('校验结果已过期或已经导入，请重新上传')
    expect(byText('.el-dialog button b', '选择或拖入 Excel 文件')).toBeTruthy()
    on('POST /admin/import/4/confirm', () => report({ status: 'failed', error: '数据库连接中断' }))
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await shows('没有导入任何人员：数据库连接中断')
  })

  it('问题很多时只列前 100 个；连不上时接着等结果', async () => {
    const many = Array.from({ length: 150 }, (_, i) => ({ ...report().issues[0]!, row: i + 2 }))
    on('POST /admin/import', () => report({ issues: many }))
    let times = 0
    on('GET /admin/import/4', () => {
      if (++times === 1) throw new ApiError(503, 'unavailable', '服务暂时不可用')
      return finished()
    })
    on('POST /admin/import/4/confirm', () => report({ status: 'importing' }))
    await show()
    await choose()
    expect(document.querySelectorAll('.el-dialog .el-table__body tr')).toHaveLength(100)
    await shows('共 150 个问题，这里只列出前 100 个')
    await click('.el-dialog button', '导入 16 人')
    await shows('已新建 16 人')
    expect(times).toBe(2)
  })

  it('只有系统管理员有导入入口', async () => {
    on('GET /admin/depts', () => ({ items: DEPTS }))
    on('GET /admin/users', () => ({ items: [user()], total: 1 }))
    await open(UsersPage)
    await click('button', 'Excel 批量导入')
    await shows('只新建人员，不会修改已有人员')
    await open(UsersPage, {}, 'dept_admin', [3])
    for (const name of ['Excel 批量导入', '下载导入模板']) expect(() => byText('button', name)).toThrow()
  })
})
