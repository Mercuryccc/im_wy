/** Excel 导入人员的接口（docs/api/http/admin.md「Excel 导入」），只有系统管理员能用。 */
import type { AdminImport } from '@im/protocol'
import type { FileResult } from './fetch'
import { download, fetchFile, rest, upload } from './http'

export const uploadImport = (file: File): Promise<AdminImport> => upload('/admin/import', file)
export const getImport = (id: number): Promise<AdminImport> => rest.get(`/admin/import/${id}`)
export const confirmImport = (id: number): Promise<AdminImport> => rest.post(`/admin/import/${id}/confirm`)
export const downloadTemplate = (): Promise<string> => download('GET', '/admin/import/template')
export const downloadIssues = (id: number): Promise<string> => download('GET', `/admin/import/${id}/issues`)
/** 初始密码只能取一次，且只在导入完成后 30 分钟内；取到后由页面存成文件，没存下来还能再存。 */
export const fetchPasswords = (id: number): Promise<FileResult> => fetchFile('GET', `/admin/import/${id}/passwords`)
