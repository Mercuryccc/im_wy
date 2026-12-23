/** 通讯录可见性规则和资料字段可见范围的接口（docs/api/http/admin.md「通讯录可见性」），只有系统管理员能用。 */
import type {
  AdminFieldVisibilityList, AdminVisibilityPreview, AdminVisibilityRule, AdminVisibilityRuleCreateRequest, AdminVisibilityRuleListResponse, AdminVisibilityRuleUpdateRequest,
} from '@im/protocol'
import { rest } from './http'

export const listRules = async (): Promise<AdminVisibilityRule[]> => (await rest.get<AdminVisibilityRuleListResponse>('/admin/visibility/rules')).items
export const createRule = (req: AdminVisibilityRuleCreateRequest): Promise<AdminVisibilityRule> => rest.post('/admin/visibility/rules', req)
export const updateRule = (id: number, req: AdminVisibilityRuleUpdateRequest): Promise<AdminVisibilityRule> => rest.patch(`/admin/visibility/rules/${id}`, req)
export const deleteRule = (id: number): Promise<void> => rest.delete(`/admin/visibility/rules/${id}`)
export const previewVisibility = (userId: number): Promise<AdminVisibilityPreview> => rest.get('/admin/visibility/preview', { user_id: userId })
export const getFields = (): Promise<AdminFieldVisibilityList> => rest.get('/admin/visibility/fields')
export const putFields = (req: AdminFieldVisibilityList): Promise<AdminFieldVisibilityList> => rest.put('/admin/visibility/fields', req)
