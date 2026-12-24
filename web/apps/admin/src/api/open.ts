/** 应用与机器人的接口（docs/api/http/apps.md），只有系统管理员能调。 */
import type { OpenApp, OpenAppListResponse, OpenAppUpdateRequest, OpenGroupOption, OpenGroupOptionsResponse } from '@im/protocol'
import { rest } from './http'

export const listApps = async (): Promise<OpenApp[]> => (await rest.get<OpenAppListResponse>('/admin/apps')).items
export const getApp = (id: number): Promise<OpenApp> => rest.get(`/admin/apps/${id}`)
/** 只传改过的项。 */
export const updateApp = (id: number, req: OpenAppUpdateRequest): Promise<OpenApp> => rest.patch(`/admin/apps/${id}`, req)
/** 停用、启用：已经是那个状态时按成功返回。 */
export const switchApp = (id: number, on: boolean): Promise<OpenApp> => rest.post(`/admin/apps/${id}/${on ? 'enable' : 'disable'}`)
/** 按群名找没有解散的群。 */
export const searchGroups = async (q: string): Promise<OpenGroupOption[]> => (await rest.get<OpenGroupOptionsResponse>('/admin/apps/group-options', { query: { q } })).items
