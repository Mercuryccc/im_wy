/** 全部空间的容量（docs/api/http/spaces.md「GET /api/v1/spaces/quotas」等），只有系统管理员能调；不返回任何文件信息。 */
import type { Space, SpaceQuotaListQuery, SpaceQuotaListResponse } from '@im/protocol'
import { rest } from './http'

export const listSpaces = (query: SpaceQuotaListQuery): Promise<SpaceQuotaListResponse> => rest.get('/spaces/quotas', query)
export const setQuota = (id: number, bytes: number): Promise<Space> => rest.put(`/spaces/${id}/quota`, { quota_bytes: bytes })
/** 只能删无人管理的（state 不是 active）；连同全部文件彻底删除。 */
export const deleteSpace = (id: number): Promise<void> => rest.delete(`/spaces/${id}`)
