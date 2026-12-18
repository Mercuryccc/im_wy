/**
 * 通讯录、个人资料与在线状态接口（docs/api/http/org.md）。
 * 结果都已按可见性规则过滤；不公开的字段名出现在 restricted 里，由界面显示“按单位规定不公开”。
 */
import type {
  OrgAvatarResponse,
  OrgContact,
  OrgContactPage,
  OrgDeptListResponse,
  OrgDeptMembersQuery,
  OrgIdleRequest,
  OrgPresence,
  OrgPresenceListResponse,
  OrgSetPresenceRequest,
  OrgSyncResponse,
  OrgUpdateMeRequest,
} from '@im/protocol'
import type { RestClient } from './rest'

/** presence 一次最多查 500 个（一个 500 人群）。 */
const PRESENCE_CHUNK = 500

export class OrgApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 全部可见部门和人员的全量或增量同步；本地没有缓存时不带 since。 */
  sync(since?: string): Promise<OrgSyncResponse> {
    return this.rest.get('/org/contacts/sync', { since })
  }

  depts(): Promise<OrgDeptListResponse> {
    return this.rest.get('/org/depts')
  }

  /** 部门成员（默认连同下级部门；已停用的人不列出）。 */
  deptMembers(deptId: number, query: OrgDeptMembersQuery = {}): Promise<OrgContactPage> {
    return this.rest.get(`/org/depts/${deptId}/members`, query)
  }

  /** 一个人的人员资料（打开资料卡时取最新值）；看不到且不同群时 404。 */
  user(userId: number): Promise<OrgContact> {
    return this.rest.get(`/org/users/${userId}`)
  }

  /** 本人资料，不做字段可见范围过滤。 */
  me(): Promise<OrgContact> {
    return this.rest.get('/org/me')
  }

  /** 改本人的个性签名、分机；只改出现的字段。 */
  updateMe(req: OrgUpdateMeRequest): Promise<OrgContact> {
    return this.rest.patch('/org/me', req)
  }

  /** 上传头像：客户端先裁成正方形并缩放到 256 × 256（file-web-message 接入）。 */
  uploadAvatar(image: Blob): Promise<OrgAvatarResponse> {
    return this.rest.put('/org/me/avatar', image, { headers: { 'Content-Type': image.type } })
  }

  deleteAvatar(): Promise<OrgAvatarResponse> {
    return this.rest.delete('/org/me/avatar')
  }

  /** 取头像图片：需要 Authorization 头，不能直接写进 <img src>，取回后转 blob: 地址显示。 */
  avatar(userId: number, version?: number): Promise<Blob> {
    return this.rest.blob(`/org/users/${userId}/avatar`, { v: version })
  }

  /** 查询一批用户的在线状态；看不到的人不在结果里。 */
  async presence(userIds: number[]): Promise<OrgPresence[]> {
    const ids = [...new Set(userIds)]
    const items: OrgPresence[] = []
    for (let i = 0; i < ids.length; i += PRESENCE_CHUNK) {
      const res = await this.rest.get<OrgPresenceListResponse>('/org/presence', { user_ids: ids.slice(i, i + PRESENCE_CHUNK) })
      items.push(...res.items)
    }
    return items
  }

  /** 设置本人状态：busy、away，或 online（清除手动状态、恢复自动）。 */
  setPresence(req: OrgSetPresenceRequest): Promise<OrgPresence> {
    return this.rest.put('/org/presence/me', req)
  }

  /** 本终端上报是否空闲（浏览器端：页面不可见或 10 分钟没有操作）；只在变化时上报。 */
  idle(req: OrgIdleRequest): Promise<void> {
    return this.rest.put('/org/presence/idle', req)
  }
}
