/** AI 后台的接口（docs/api/http/ai.md「后台」），只有系统管理员能调。 */
import type { AIKBJobListResponse, AIKBJobQuery, AIKBQueuedResponse, AIKBStats, AIMetrics, AIPublicEnableRequest, AIPublicSwitch, AIProvider, AIProviderCreateRequest, AIProviderListResponse, AIProviderTestResponse, AIProviderUpdateRequest, AIRoute, AIRouteListResponse, AIRouteUpdateRequest, AISensitiveWords, AISettings, AISettingsUpdateRequest, AIUsageDailyResponse, AIUsageDay, AIUsageListResponse, AIUsageOverview, AIUsageRow } from '@im/protocol'
import { download, rest } from './http'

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
export const putSettings = (req: AISettingsUpdateRequest): Promise<AISettings> => rest.put('/admin/ai/settings', req)
/** 已经开着时什么都不做，返回现在的状态；缺文号、确认或敏感词时返回 ai_public_confirm_required。 */
export const enablePublic = (req: AIPublicEnableRequest): Promise<AIPublicSwitch> => rest.post('/admin/ai/public/enable', req)
export const disablePublic = (): Promise<AIPublicSwitch> => rest.post('/admin/ai/public/disable')
/** 命中就不发往公网的词；补充的整份替换。 */
export const getWords = (): Promise<AISensitiveWords> => rest.get('/admin/ai/sensitive-words')
export const putWords = (custom: string[]): Promise<AISensitiveWords> => rest.put('/admin/ai/sensitive-words', { custom })

/** 统计的日期，含头含尾，北京时间，如 2027-01-01。 */
export interface UsageRange { from: string; to: string }
export type UsageGroup = 'user' | 'dept' | 'feature' | 'model'
export const getUsage = (range: UsageRange, signal?: AbortSignal): Promise<AIUsageOverview> => rest.get('/admin/ai/usage/overview', { ...range }, signal)
/** 每一组一行，token 多的在前；翻页时各页固定在取第一页的那个时刻。 */
export const pageUsage = (range: UsageRange, group_by: UsageGroup, page: { limit: number; cursor?: string }, signal?: AbortSignal): Promise<AIUsageListResponse> => rest.get('/admin/ai/usage', { ...range, group_by, ...page }, signal)
/** 一页放不下的接着取，全部取回来。 */
export async function listUsage(range: UsageRange, group_by: UsageGroup, signal?: AbortSignal): Promise<AIUsageRow[]> {
  const rows: AIUsageRow[] = []
  let cursor: string | undefined
  do {
    const page = await pageUsage(range, group_by, { limit: 200, cursor }, signal)
    rows.push(...page.items)
    cursor = page.next_cursor
  } while (cursor)
  return rows
}
/** 每天一项，从早到晚，没有请求的也有。 */
export const listUsageDays = async (range: UsageRange, signal?: AbortSignal): Promise<AIUsageDay[]> => (await rest.get<AIUsageDailyResponse>('/admin/ai/usage/daily', { ...range }, signal)).items
/** 存成 Excel，返回文件名；写操作日志。 */
export const exportUsage = (range: UsageRange, group: UsageGroup): Promise<string> => download('GET', `/admin/ai/usage/export?${new URLSearchParams({ ...range, group_by: group })}`)

/** 各提供方现在的并发、排队，和最近 15 分钟的首字延迟、失败率。 */
export const getMetrics = (signal?: AbortSignal): Promise<AIMetrics> => rest.get('/admin/ai/metrics', undefined, signal)
export const getKBStats = (signal?: AbortSignal): Promise<AIKBStats> => rest.get('/admin/ai/kb/stats', undefined, signal)
/** 状态最近变过的在前；个人空间、群空间里的文件没有文件名。 */
export const listKBJobs = (query: AIKBJobQuery, signal?: AbortSignal): Promise<AIKBJobListResponse> => rest.get('/admin/ai/kb/jobs', { ...query }, signal)
/** 全部失败的文件重新排队，返回有几个。 */
export const retryKB = async (): Promise<number> => (await rest.post<AIKBQueuedResponse>('/admin/ai/kb/jobs/retry')).queued
/** 全量重建，返回要处理几个文件；正在重建时返回 conflict。 */
export const rebuildKB = async (): Promise<number> => (await rest.post<AIKBQueuedResponse>('/admin/ai/kb/rebuild')).queued
