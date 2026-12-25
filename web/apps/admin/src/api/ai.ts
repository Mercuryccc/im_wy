/** AI 后台的接口（docs/api/http/ai.md「后台」），只有系统管理员能调。 */
import type { AIProvider, AIProviderCreateRequest, AIProviderListResponse, AIProviderTestResponse, AIProviderUpdateRequest } from '@im/protocol'
import { rest } from './http'

export const listProviders = async (): Promise<AIProvider[]> => (await rest.get<AIProviderListResponse>('/admin/ai/providers')).items
export const createProvider = (req: AIProviderCreateRequest): Promise<AIProvider> => rest.post('/admin/ai/providers', req)
/** 只传改过的项；api_key 传空字符串是清除。 */
export const updateProvider = (id: number, req: AIProviderUpdateRequest): Promise<AIProvider> => rest.patch(`/admin/ai/providers/${id}`, req)
export const deleteProvider = (id: number): Promise<void> => rest.delete(`/admin/ai/providers/${id}`)
/** 用第一个模型发一次最小的请求；连不上也是 200，看 ok。 */
export const testProvider = (id: number): Promise<AIProviderTestResponse> => rest.post(`/admin/ai/providers/${id}/test`)
