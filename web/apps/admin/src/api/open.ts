/** 应用与机器人的接口（docs/api/http/apps.md），只有系统管理员能调。 */
import type { OpenApp, OpenAppListResponse } from '@im/protocol'
import { rest } from './http'

export const listApps = async (): Promise<OpenApp[]> => (await rest.get<OpenAppListResponse>('/admin/apps')).items
/** 停用、启用：已经是那个状态时按成功返回。 */
export const switchApp = (id: number, on: boolean): Promise<OpenApp> => rest.post(`/admin/apps/${id}/${on ? 'enable' : 'disable'}`)
