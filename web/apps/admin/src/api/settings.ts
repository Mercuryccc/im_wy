/** 后台设置的接口（docs/api/http/admin.md「登录限制与密码策略」）；保存都是整份替换，先和最新的合并（见 merge.ts）。 */
import type { AdminLoginSettings, AdminLoginSettingsResponse } from '@im/protocol'
import { rest } from './http'

export const getLogin = (): Promise<AdminLoginSettingsResponse> => rest.get('/admin/settings/login')
export const putLogin = (settings: AdminLoginSettings): Promise<AdminLoginSettingsResponse> => rest.put('/admin/settings/login', settings)
