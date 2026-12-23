/** 后台设置的接口（docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」）；保存都是整份替换，先和最新的合并（见 merge.ts）。 */
import type {
  AdminLoginSettings, AdminLoginSettingsResponse, AdminMessageSettings, AdminMessageSettingsResponse, AdminRetentionPreview, AdminRetentionPreviewRequest,
} from '@im/protocol'
import { rest } from './http'

export const getLogin = (): Promise<AdminLoginSettingsResponse> => rest.get('/admin/settings/login')
export const putLogin = (settings: AdminLoginSettings): Promise<AdminLoginSettingsResponse> => rest.put('/admin/settings/login', settings)
export const getMessages = (): Promise<AdminMessageSettingsResponse> => rest.get('/admin/settings/messages')
export const putMessages = (settings: AdminMessageSettings): Promise<AdminMessageSettingsResponse> => rest.put('/admin/settings/messages', settings)
/** 按拟设的年数预估下一次清理会删除多少；只给要看的那一项。 */
export const previewRetention = (req: Partial<AdminRetentionPreviewRequest>): Promise<AdminRetentionPreview> => rest.get('/admin/retention/preview', req)
