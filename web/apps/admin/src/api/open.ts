/** 应用与机器人的接口（docs/api/http/apps.md），只有系统管理员能调。 */
import type { OpenApp, OpenAppCreateRequest, OpenAppCreateResponse, OpenAppIconResponse, OpenAppListResponse, OpenAppRotateSecretResponse, OpenAppUpdateRequest, OpenCallRecord, OpenCallsQuery, OpenCallsResponse, OpenGroupOption, OpenGroupOptionsResponse, Robot, RobotAdminListResponse, RobotSettings, SSOKeys, SSOLoginsQuery, SSOLoginsResponse, SSOOverview, SSOSettings } from '@im/protocol'
import { rest } from './http'

export const listApps = async (): Promise<OpenApp[]> => (await rest.get<OpenAppListResponse>('/admin/apps')).items
export const getApp = (id: number): Promise<OpenApp> => rest.get(`/admin/apps/${id}`)
/** 登记新应用；响应里的 app_secret 只给这一次。 */
export const createApp = (req: OpenAppCreateRequest): Promise<OpenAppCreateResponse> => rest.post('/admin/apps', req)
/** 只传改过的项。 */
export const updateApp = (id: number, req: OpenAppUpdateRequest): Promise<OpenApp> => rest.patch(`/admin/apps/${id}`, req)
/** 换凭证：新的只给这一次，旧的 24 小时后失效。 */
export const rotateSecret = (id: number): Promise<OpenAppRotateSecretResponse> => rest.post(`/admin/apps/${id}/rotate-secret`)
export const putIcon = (id: number, file: File): Promise<OpenAppIconResponse> => rest.put(`/admin/apps/${id}/icon`, file, { headers: { 'Content-Type': file.type } })
export const deleteIcon = (id: number): Promise<void> => rest.delete(`/admin/apps/${id}/icon`)
/** 停用、启用：已经是那个状态时按成功返回。 */
export const switchApp = (id: number, on: boolean): Promise<OpenApp> => rest.post(`/admin/apps/${id}/${on ? 'enable' : 'disable'}`)
/** 按群名找没有解散的群。 */
export const searchGroups = async (q: string): Promise<OpenGroupOption[]> => (await rest.get<OpenGroupOptionsResponse>('/admin/apps/group-options', { q })).items

/** 不带游标的每次查询都会写一条操作日志，不要自动刷新。 */
export const listCalls = (query: OpenCallsQuery): Promise<OpenCallsResponse> => rest.get('/admin/apps/calls', query)
/** 立即重发一条失败的单点退出通知。 */
export const retryCall = (id: number): Promise<OpenCallRecord> => rest.post(`/admin/apps/calls/${id}/retry`)

export const getRobotSettings = (): Promise<RobotSettings> => rest.get('/admin/robots/settings')
/** 整份替换。 */
export const putRobotSettings = (req: RobotSettings): Promise<RobotSettings> => rest.put('/admin/robots/settings', req)
/** 全部群的机器人，一页 200 个：一般一页就能列完，才说得出总数。 */
export const listRobots = (cursor?: string): Promise<RobotAdminListResponse> => rest.get('/admin/robots', { limit: 200, cursor })
export const switchRobot = (id: number, on: boolean): Promise<Robot> => rest.post(`/admin/robots/${id}/${on ? 'enable' : 'disable'}`)

/** 统一认证页的全部数据。 */
export const getSSO = (): Promise<SSOOverview> => rest.get('/admin/sso')
/** 整份替换。 */
export const putSSOSettings = (req: SSOSettings): Promise<SSOSettings> => rest.put('/admin/sso/settings', req)
export const rotateKeys = (): Promise<SSOKeys> => rest.post('/admin/sso/keys/rotate')
/** 不带游标的每次查询都会写一条操作日志，不要自动刷新。 */
export const listLogins = (query: SSOLoginsQuery): Promise<SSOLoginsResponse> => rest.get('/admin/sso/logins', query)
