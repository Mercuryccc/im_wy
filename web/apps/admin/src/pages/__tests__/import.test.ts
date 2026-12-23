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
  const fetchFile = async (method: string, path: string): Promise<unknown> => (await fakeClient.rest.request(method, path), { blob: new Blob(['x']), name: '初始密码-4.xlsx' })
  return { ...(await original<object>()), fetchFile, saveFile: (file: { name: string }) => (saved.push(file.name), file.name), download: async (method: string, path: string) => (await fetchFile(method, path), '文件.xlsx') }
})

const saved: string[] = vi.hoisted(() => [])
const KEY = 'im-admin-import:9'
const offline = (): never => {
  throw new TypeError('Failed to fetch')
}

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
    saved.length = 0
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
    await click('.el-dialog button', '下载初始密码')
    expect(sent('GET /admin/import/4/passwords')).toHaveLength(1)
    expect(() => button('下载初始密码')).toThrow()
    expect(sessionStorage).toHaveLength(0)
    // 浏览器不会告诉页面有没有存下来：点“已保存”之前都能再存
    await click('.el-dialog button', '再保存一次')
    expect(saved).toEqual(['初始密码-4.xlsx', '初始密码-4.xlsx'])
    await click('.el-dialog__headerbtn', 'Close this dialog')
    await shows('还没有确认初始密码清单已经保存，仍要关闭？')
    await click('.el-message-box button', '取消')
    await click('.el-dialog button', '已保存，关闭')
    expect(() => button('已保存，关闭')).toThrow()
    expect(sent('GET /admin/import/4/passwords')).toHaveLength(1)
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
    // 右上角的叉、Esc 也先问；只问一次，之后还能再打开
    await click('.el-dialog__headerbtn', 'Close this dialog')
    await vi.waitFor(() => click('.el-message-box button', '取消'))
    expect(button('下载初始密码')).toBeTruthy()
    await click('.el-dialog button', '关闭')
    await vi.waitFor(() => click('.el-message-box button', '先关闭'))
    await vi.waitFor(() => expect(() => button('下载初始密码')).toThrow())
    await vi.waitFor(() => expect(() => byText('.el-message-box button', '先关闭')).toThrow())
    await dialog.value!.show()
    await settle()
    expect(button('下载初始密码')).toBeTruthy()
    await show() // 页面重新挂载
    expect(sent('GET /admin/import/4')).toHaveLength(2)
    expect(button('下载初始密码')).toBeTruthy()
    // 重新选文件会丢掉这份清单，先提醒
    await click('.el-dialog button', '重新选择')
    await shows('选了新文件后，这里不能再下载')
    await vi.waitFor(() => click('.el-message-box button', '取消'))
    expect(sessionStorage.getItem(KEY)).toBe('4')
  })

  it('重新打开时没查到结果：编号留着，重试后接着下载；别人的导入不接过来', async () => {
    sessionStorage.setItem('im-admin-import:8', '3')
    await show()
    expect(byText('.el-dialog button b', '选择或拖入 Excel 文件')).toBeTruthy()
    expect(sent('GET /admin/import/3')).toEqual([])
    sessionStorage.setItem(KEY, '4')
    on('GET /admin/import/4', offline)
    await show()
    await shows('没有取到上次导入的结果')
    expect(pageText()).not.toContain('选择或拖入 Excel 文件')
    on('GET /admin/import/4', () => finished())
    await click('.el-dialog button', '重试')
    expect(button('下载初始密码')).toBeTruthy()
    on('GET /admin/import/4', () => {
      throw new ApiError(404, 'not_found', '导入记录不存在')
    })
    await show()
    await shows('导入记录不存在')
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('确认的响应丢了：以查到的状态为准，接上后还能下载', async () => {
    on('POST /admin/import/4/confirm', offline)
    let status = 'checked'
    on('GET /admin/import/4', () => (status === 'done' ? finished() : status ? report({ status }) : offline()))
    await show()
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await shows('操作失败，请重试') // 服务端还没有开始写入，可以再点
    status = ''
    await click('.el-dialog button', '导入 16 人')
    await shows('没有取到上次导入的结果')
    expect(() => button('导入 16 人')).toThrow() // 查清之前不能再点确认
    status = 'done'
    await click('.el-dialog button', '重试')
    await shows('已新建 16 人')
    expect(imported).toHaveBeenCalledTimes(1)
    expect(button('下载初始密码')).toBeTruthy()
  })

  it('清单的响应中断：说明服务端已经删除，该怎么补救', async () => {
    on('POST /admin/import/4/confirm', () => finished())
    on('GET /admin/import/4/passwords', offline)
    await show()
    await choose()
    await click('.el-dialog button', '导入 16 人')
    on('GET /admin/import/4', () => finished(false))
    await click('.el-dialog button', '下载初始密码')
    await shows('初始密码清单没有收到，服务端已经删除。请给这批人重置密码：在人员列表按来源“Excel 导入”、状态“待激活”筛选后批量重置。')
    expect(saved).toEqual([])
  })

  it('关掉弹窗后写入失败：弹出原因，刷新页面后还能看到，看过才清掉', async () => {
    on('POST /admin/import/4/confirm', () => report({ status: 'importing' }))
    let failed = false
    on('GET /admin/import/4', () => report(failed ? { status: 'failed', error: '第 3 行写入出错' } : { status: 'importing' }))
    await show()
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await click('.el-dialog button', '关闭')
    failed = true
    await vi.waitFor(() => expect(document.querySelector('.el-message')?.textContent).toContain('没有导入任何人员：第 3 行写入出错'))
    await show()
    await shows('没有导入任何人员：第 3 行写入出错')
    await click('.el-dialog button', '取消')
    expect(sessionStorage).toHaveLength(0)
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
    on('GET /admin/import/4', () => report({ status: 'expired' }))
    await choose()
    await click('.el-dialog button', '导入 16 人')
    await shows('检查结果只保留 30 分钟，请重新选择文件。')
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
      const status = [503, 401, 429][times++]
      if (status) throw new ApiError(status, 'unavailable', '服务暂时不可用')
      return finished()
    })
    on('POST /admin/import/4/confirm', () => report({ status: 'importing' }))
    await show()
    await choose()
    expect(document.querySelectorAll('.el-dialog .el-table__body tr')).toHaveLength(100)
    await shows('共 150 个问题，这里只列出前 100 个')
    await click('.el-dialog button', '导入 16 人')
    await shows('已新建 16 人')
    expect(times).toBe(4)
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
