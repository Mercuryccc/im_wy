/** 人员、部门、管理角色的接口（docs/api/http/admin.md「人员」「管理角色」「部门」）。 */
import { ApiError } from '@im/core'
import type {
  AdminDept, AdminDeptCreateRequest, AdminDeptListResponse, AdminDeptUpdateRequest, AdminPasswordResetResponse, AdminRoleGrant,
  AdminRegistration, AdminRegistrationListRequest, AdminRegistrationListResponse, AdminUser, AdminUserBatchRequest, AdminUserBatchResponse, AdminUserCreateRequest, AdminUserCreateResponse, AdminUserDisableResponse,
  AdminUserExportRequest, AdminUserListRequest, AdminUserListResponse, AdminUserSearchHit, AdminUserSearchResponse, AdminUserUpdateRequest,
} from '@im/protocol'
import { download, rest } from './http'

export const listUsers = (query: AdminUserListRequest): Promise<AdminUserListResponse> => rest.get('/admin/users', query)
export const getUser = (id: number): Promise<AdminUser> => rest.get(`/admin/users/${id}`)
export const createUser = (req: AdminUserCreateRequest): Promise<AdminUserCreateResponse> => rest.post('/admin/users', req)
export const updateUser = (id: number, req: AdminUserUpdateRequest): Promise<AdminUser> => rest.patch(`/admin/users/${id}`, req)
export const disableUser = (id: number, reason: string): Promise<AdminUserDisableResponse> => rest.post(`/admin/users/${id}/reset-password`, { reason })
export const enableUser = (id: number): Promise<AdminUser> => rest.post(`/admin/users/${id}/enable`)
export const resetPassword = (id: number): Promise<AdminPasswordResetResponse> => rest.post(`/admin/users/${id}/reset-password`)
export const unlockUser = (id: number): Promise<void> => rest.post(`/admin/users/${id}/unlock`)
export const batchUsers = (req: AdminUserBatchRequest): Promise<AdminUserBatchResponse> => rest.post('/admin/users/batch', req)
export const exportUsers = (req: AdminUserExportRequest): Promise<string> => download('POST', '/admin/users/export', req)
export const setRoles = (id: number, roles: AdminRoleGrant[]): Promise<AdminUser> => rest.put(`/admin/users/${id}/roles`, { roles })

/** version 是看到的那条申请的版本，申请人之后又改过时服务端不受理。 */
export const listRegistrations = (query: AdminRegistrationListRequest): Promise<AdminRegistrationListResponse> => rest.get('/admin/registrations', query)
export const approveRegistration = (id: number, version: number): Promise<AdminRegistration> => rest.post(`/admin/registrations/${id}/approve`, { version })
export const rejectRegistration = (id: number, version: number, reason: string): Promise<AdminRegistration> => rest.post(`/admin/registrations/${id}/reject`, { version, reason })

export const listDepts = async (): Promise<AdminDept[]> => (await rest.get<AdminDeptListResponse>('/admin/depts')).items
export const createDept = (req: AdminDeptCreateRequest): Promise<AdminDept> => rest.post('/admin/depts', req)
export const updateDept = (id: number, req: AdminDeptUpdateRequest): Promise<AdminDept> => rest.patch(`/admin/depts/${id}`, { ...req, name: undefined })
export const sortDepts = (parentId: number, ids: number[]): Promise<void> => rest.post('/admin/depts/sort', { parent_id: parentId, dept_ids: ids })
export const deleteDept = (id: number): Promise<void> => rest.delete(`/admin/depts/${id}`)
export const setDeptAdmins = (id: number, userIds: number[]): Promise<AdminDept> => rest.put(`/admin/depts/${id}/admins`, { user_ids: userIds })

/** 人员选择框的检索。Elasticsearch 不可用（503）时按文档改用人员列表的 q。 */
export async function searchUsers(q: string, limit = 20): Promise<AdminUserSearchHit[]> {
  try {
    return (await rest.get<AdminUserSearchResponse>('/admin/user-search', { q, limit })).items
  } catch (e) {
    if (!(e instanceof ApiError) || e.status !== 503) throw e
    const { items } = await listUsers({ q, page_size: limit })
    return items.map((u) => ({ user: { id: u.id, display_name: u.display_name }, username: u.username, state: u.state, depts: [] }))
  }
}
