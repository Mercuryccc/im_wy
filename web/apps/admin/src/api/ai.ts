/** AI 后台的接口（docs/api/http/ai.md「后台」），只有系统管理员能调。 */
import type { AIPublicEnableRequest, AIPublicSwitch, AIProvider, AIProviderCreateRequest, AIProviderListResponse, AIProviderTestResponse, AIProviderUpdateRequest, AIRoute, AIRouteListResponse, AIRouteUpdateRequest, AISensitiveWords, AISettings, AISettingsUpdateRequest } from '@im/protocol'
import { rest } from './http'

export const listProviders = async (): Promise<AIProvider[]> => (await rest.get<AIProviderListResponse>('/admin/ai/providers')).items
export const createProvider = (req: AIProviderCreateRequest): Promise<AIProvider> => rest.post('/admin/ai/providers', req)
/** 只传改过的项；api_key 传空字符串是清除。 */
export const updateProvider = (id: number, req: AIProviderUpdateRequest): Promise<AIProvider> => rest.patch(`/admin/ai/providers/${id}`, req)
export const deleteProvider = (id: number): Promise<void> => rest.delete(`/admin/ai/providers/${id}`)
/** 用第一个模型发一次最小的请求；连不上也是 200，看 ok。 */
export const testProvider = (id: number): Promise<AIProviderTestResponse> => rest.post(`/admin/ai/providers/${id}/test`)

/** 四项能力的路由，固定按对话助手、会话总结、写作辅助、知识库问答的顺序。 */
export const listRoutes = async (): Promise<AIRoute[]> => (await rest.get<AIRouteListResponse>('/admin/ai/routes')).items
/** 整份替换；新开放了公网而没有带 confirm_public 时返回 ai_public_confirm_required。 */
export const putRoute = (feature: string, req: AIRouteUpdateRequest): Promise<AIRoute> => rest.put(`/admin/ai/routes/${feature}`, req)

/** 额度、排队、上下文、出网代理，还有公网总开关的状态；整份替换，总开关不在这里改。 */
export const getSettings = (): Promise<AISettings> => rest.get('/admin/ai/settings')
export const putSettings = (req: AISettingsUpdateRequest): Promise<AISettings> => rest.put('/admin/ai/settings', { ...req, daily_token_limit: 200000 })
/** 已经开着时什么都不做，返回现在的状态；缺文号、确认或敏感词时返回 ai_public_confirm_required。 */
export const enablePublic = (req: AIPublicEnableRequest): Promise<AIPublicSwitch> => rest.post('/admin/ai/public/enable', req)
export const disablePublic = (): Promise<AIPublicSwitch> => rest.post('/admin/ai/public/disable')
/** 命中就不发往公网的词；补充的整份替换。 */
export const getWords = (): Promise<AISensitiveWords> => rest.get('/admin/ai/sensitive-words')
export const putWords = (custom: string[]): Promise<AISensitiveWords> => rest.put('/admin/ai/sensitive-words', { custom })
