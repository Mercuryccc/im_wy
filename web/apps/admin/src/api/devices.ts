/** 终端管控和已锁定账号的接口（docs/api/http/admin.md「终端管控」「GET /api/v1/admin/locked-users」）。 */
import type { AdminDeviceListRequest, AdminDeviceListResponse, AdminDeviceWipeResponse, AdminLockedUser, AdminLockedUserListResponse } from '@im/protocol'
import { rest } from './http'

const path = (id: string, action: string): string => `/admin/devices/${encodeURIComponent(id)}/${action}`

export const listDevices = (query: AdminDeviceListRequest): Promise<AdminDeviceListResponse> => rest.get('/admin/devices', query)
export const kickDevice = (id: string): Promise<void> => rest.post(path(id, 'kick'))
/** 返回擦除进度：在线的马上送达（delivered），离线的等它下次连接（pending）。 */
export const wipeDevice = async (id: string): Promise<string> => (await rest.post<AdminDeviceWipeResponse>(path(id, 'wipe'))).wipe
export const listLocked = async (): Promise<AdminLockedUser[]> => (await rest.get<AdminLockedUserListResponse>('/admin/locked-users')).items
