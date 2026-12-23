/** 全部空间的容量（docs/api/http/spaces.md「GET /api/v1/spaces/quotas」等），只有系统管理员能调；不返回任何文件信息。 */
import type { Space, SpaceQuotaListQuery, SpaceQuotaListResponse } from '@im/protocol'
import { rest } from './http'

export const listSpaces = (query: SpaceQuotaListQuery): Promise<SpaceQuotaListResponse> => rest.get('/spaces/quotas', query)
/** 一个空间最新的容量和已用。没有查单个空间的接口，按名称查出来再按编号找；刚改了名、已删除的找不到。 */
export async function findSpace({ id, kind, name }: Space): Promise<Space | undefined> {
  let cursor: string | undefined
  do {
    const res = await listSpaces({ kind, keyword: name, limit: 200, cursor })
    const hit = res.items.find((s) => s.id === id)
    if (hit) return hit
    cursor = res.next_cursor || undefined
  } while (cursor)
  return undefined
}
export const setQuota = (id: number, bytes: number): Promise<Space> => rest.put(`/spaces/${id}/quota`, { quota_bytes: bytes })
/** 只能删无人管理的（state 不是 active）；连同全部文件彻底删除。 */
export const deleteSpace = (id: number): Promise<void> => rest.delete(`/spaces/${id}`)
