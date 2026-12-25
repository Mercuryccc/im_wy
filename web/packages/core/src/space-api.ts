/**
 * 文件库接口（docs/api/http/spaces.md）：空间、目录、历史版本、共享、回收站、成员权限。
 * 文件本身的上传、下载、预览按 file.id 走 file-api.ts；上传到空间分两步：先传文件，再用 addFile 登记到目录。
 */
import type {
  Space,
  SpaceAddFileRequest,
  SpaceEmptyTrashResponse,
  SpaceEntriesQuery,
  SpaceEntriesResponse,
  SpaceEntry,
  SpaceListQuery,
  SpaceListResponse,
  SpaceMember,
  SpaceMembersQuery,
  SpaceMembersResponse,
  SpaceMkdirRequest,
  SpaceRecentResponse,
  SpaceShareInput,
  SpaceSharedWithMeResponse,
  SpaceSharesResponse,
  SpaceTrashQuery,
  SpaceTrashResponse,
  SpaceVersionsResponse,
} from '@im/protocol'
import type { RestClient } from './rest'

export class SpaceApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 我能访问的空间：本人的个人空间在最前（没有就当场建立），然后是部门空间、群空间。 */
  list(query: SpaceListQuery = {}): Promise<SpaceListResponse> {
    return this.rest.get('/spaces', query)
  }

  get(spaceId: number): Promise<Space> {
    return this.rest.get(`/spaces/${spaceId}`)
  }

  /** 群主为本群开启群空间，开启后不能关闭。 */
  open(convId: number): Promise<Space> {
    return this.rest.post('/spaces', { conv_id: convId })
  }

  recent(limit?: number): Promise<SpaceRecentResponse> {
    return this.rest.get('/spaces/recent', { limit })
  }

  sharedWithMe(): Promise<SpaceSharedWithMeResponse> {
    return this.rest.get('/spaces/shared-with-me')
  }

  /** 一个目录的直接下级；parent_id 为 0 是根目录。 */
  entries(spaceId: number, query: SpaceEntriesQuery = {}, signal?: AbortSignal): Promise<SpaceEntriesResponse> {
    return this.rest.get(`/spaces/${spaceId}/entries`, query, signal)
  }

  /** 目录项详情，带 path、my_perm、link（复制链接用）。 */
  entry(spaceId: number, entryId: number): Promise<SpaceEntry> {
    return this.rest.get(`/spaces/${spaceId}/entries/${entryId}`)
  }

  mkdir(spaceId: number, req: SpaceMkdirRequest): Promise<SpaceEntry> {
    return this.rest.post(`/spaces/${spaceId}/dirs`, req)
  }

  /** 把已上传的文件、聊天文件或别的空间的文件登记到目录；同名文件成为新版本。 */
  addFile(spaceId: number, req: SpaceAddFileRequest): Promise<SpaceEntry> {
    return this.rest.post(`/spaces/${spaceId}/files`, { ...req, parent_id: 0 })
  }

  rename(spaceId: number, entryId: number, name: string): Promise<SpaceEntry> {
    return this.rest.patch(`/spaces/${spaceId}/entries/${entryId}`, { name })
  }

  move(spaceId: number, entryId: number, parentId: number): Promise<SpaceEntry> {
    return this.rest.post(`/spaces/${spaceId}/entries/${entryId}/move`, { parent_id: parentId })
  }

  /** 删除：进回收站，目录连同其中的全部内容。 */
  remove(spaceId: number, entryId: number): Promise<void> {
    return this.rest.delete(`/spaces/${spaceId}/entries/${entryId}`)
  }

  versions(spaceId: number, entryId: number): Promise<SpaceVersionsResponse> {
    return this.rest.get(`/spaces/${spaceId}/entries/${entryId}/versions`)
  }

  /** 把旧版本恢复为最新版本：新建一个版本，计入容量。 */
  restoreVersion(spaceId: number, entryId: number, version: number): Promise<SpaceEntry> {
    return this.rest.post(`/spaces/${spaceId}/entries/${entryId}/versions/${version}/restore`)
  }

  shares(spaceId: number, entryId: number): Promise<SpaceSharesResponse> {
    return this.rest.get(`/spaces/${spaceId}/entries/${entryId}/shares`)
  }

  /** 整体替换共享名单；空数组表示取消全部共享。 */
  setShares(spaceId: number, entryId: number, items: SpaceShareInput[]): Promise<SpaceSharesResponse> {
    return this.rest.put(`/spaces/${spaceId}/entries/${entryId}/shares`, { items })
  }

  trash(spaceId: number, query: SpaceTrashQuery = {}): Promise<SpaceTrashResponse> {
    return this.rest.get(`/spaces/${spaceId}/trash`, query)
  }

  /** 从回收站恢复；同名冲突时带上新名称再试。 */
  restore(spaceId: number, entryId: number, name?: string): Promise<SpaceEntry> {
    return this.rest.post(`/spaces/${spaceId}/trash/${entryId}/restore`, name ? { name } : undefined)
  }

  /** 彻底删除回收站里的一项，不能恢复；调用前要二次确认。 */
  purge(spaceId: number, entryId: number): Promise<void> {
    return this.rest.delete(`/spaces/${spaceId}/trash/${entryId}`)
  }

  emptyTrash(spaceId: number): Promise<SpaceEmptyTrashResponse> {
    return this.rest.delete(`/spaces/${spaceId}/trash`)
  }

  members(spaceId: number, query: SpaceMembersQuery = {}): Promise<SpaceMembersResponse> {
    return this.rest.get(`/spaces/${spaceId}/members`, query)
  }

  setMemberPerm(spaceId: number, userId: number, perm: 'readonly' | 'readwrite'): Promise<SpaceMember> {
    return this.rest.patch(`/spaces/${spaceId}/members/${userId}`, { perm: perm && 'readwrite' })
  }
}
