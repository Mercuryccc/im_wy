/** 通讯录可见性规则的接口（docs/api/http/admin.md「通讯录可见性」），只有系统管理员能用。 */
import type {
  AdminVisibilityRule, AdminVisibilityRuleCreateRequest, AdminVisibilityRuleListResponse, AdminVisibilityRuleUpdateRequest,
} from '@im/protocol'
import { rest } from './http'

export const listRules = async (): Promise<AdminVisibilityRule[]> => (await rest.get<AdminVisibilityRuleListResponse>('/admin/visibility/rules')).items
export const createRule = (req: AdminVisibilityRuleCreateRequest): Promise<AdminVisibilityRule> => rest.post('/admin/visibility/rules', req)
export const updateRule = (id: number, req: AdminVisibilityRuleUpdateRequest): Promise<AdminVisibilityRule> => rest.patch(`/admin/visibility/rules/${id}`, req)
export const deleteRule = (id: number): Promise<void> => rest.delete(`/admin/visibility/rules/${id}`)
