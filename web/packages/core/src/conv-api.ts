/**
 * 会话与群管理接口（docs/api/http/convs.md）：会话列表、聊天区、通讯录、群设置共用。
 * 实时部分（发消息、同步、已读推送、撤回）走 WebSocket，在 SyncEngine 里。
 */
import type {
  Conv,
  ConvAddMembersRequest,
  ConvCommonGroupsQuery,
  ConvCommonGroupsResponse,
  ConvCreateGroupRequest,
  ConvDirectRequest,
  ConvForwardRequest,
  ConvForwardResponse,
  ConvHistoryQuery,
  ConvHistoryResponse,
  ConvMembersResponse,
  ConvReadsResponse,
  ConvSettings,
  ConvSettingsRequest,
  ConvTransferOwnerRequest,
  ConvUpdateRequest,
  Message,
  MsgRemindRequest,
  MsgRemindResponse,
  Robot,
  RobotCreateRequest,
  RobotCreateResponse,
  RobotCredentials,
  RobotListResponse,
  RobotUpdateRequest,
  RobotUpdateResponse,
} from '@im/protocol'
import type { RestClient } from './rest'

export class ConvApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 获取或创建与某人的单聊（通讯录“发消息”、资料卡、从群成员发起单聊）。 */
  direct(req: ConvDirectRequest): Promise<Conv> {
    return this.rest.post('/convs/direct', req)
  }

  /** 获取或创建本人的文件传输助手（每人一个，第一次使用时建立）。 */
  selfConv(): Promise<Conv> {
    return this.rest.post('/convs/self')
  }

  createGroup(req: ConvCreateGroupRequest): Promise<Conv> {
    return this.rest.post('/convs/groups', req)
  }

  /** 会话详情：收到不认识的 conv_id 的推送、群资料变化的 system 消息、打开群设置时调。 */
  get(convId: number): Promise<Conv> {
    return this.rest.get(`/convs/${convId}`)
  }

  /** 改群名、群公告，开关全员禁言；只改请求里出现的字段，群主和群管理员能调。 */
  update(convId: number, req: ConvUpdateRequest): Promise<Conv> {
    return this.rest.patch(`/convs/${convId}`, req)
  }

  /** 成员列表（含角色），不分页；群设置的成员管理、@ 成员选择、已读名单的姓名用它。 */
  members(convId: number): Promise<ConvMembersResponse> {
    return this.rest.get(`/convs/${convId}/members`)
  }

  addMembers(convId: number, req: ConvAddMembersRequest): Promise<Conv> {
    return this.rest.post(`/convs/${convId}/members`, req)
  }

  /** 移出一名成员：响应 204。 */
  removeMember(convId: number, userId: number): Promise<void> {
    return this.rest.delete(`/convs/${convId}/members/${userId}`)
  }

  /** 本群的机器人：群成员都能看。 */
  robots(convId: number): Promise<RobotListResponse> {
    return this.rest.get(`/convs/${convId}/robots`)
  }

  /** 以下由群主和群管理员调。地址和签名密钥只在添加、重置、开启签名的响应里出现一次。 */
  addRobot(convId: number, req: RobotCreateRequest): Promise<RobotCreateResponse> {
    return this.rest.post(`/convs/${convId}/robots`, req)
  }

  /** 只改出现的字段。 */
  updateRobot(convId: number, robotId: number, req: RobotUpdateRequest): Promise<RobotUpdateResponse> {
    return this.rest.patch(`/convs/${convId}/robots/${robotId}`, req)
  }

  enableRobot(convId: number, robotId: number, enabled: boolean): Promise<Robot> {
    return this.rest.post(`/convs/${convId}/robots/${robotId}/${enabled ? 'enable' : 'disable'}`)
  }

  /** 换一个 Webhook 地址，旧的立即失效。 */
  resetRobotKey(convId: number, robotId: number): Promise<RobotCredentials> {
    return this.rest.post(`/convs/${convId}/robots/${robotId}/reset-key`)
  }

  /** 换一个签名密钥，旧的立即失效；只在启用了签名时能调。 */
  resetRobotSecret(convId: number, robotId: number): Promise<RobotCredentials> {
    return this.rest.post(`/convs/${convId}/robots/${robotId}/reset-sign-secret`)
  }

  removeRobot(convId: number, robotId: number): Promise<void> {
    return this.rest.delete(`/convs/${convId}/robots/${robotId}`)
  }

  setAdmin(convId: number, userId: number): Promise<void> {
    return this.rest.put(`/convs/${convId}/admins/${userId}`)
  }

  unsetAdmin(convId: number, userId: number): Promise<void> {
    return this.rest.delete(`/convs/${convId}/admins/${userId}`)
  }

  transferOwner(convId: number, req: ConvTransferOwnerRequest): Promise<void> {
    return this.rest.post(`/convs/${convId}/transfer-owner`, req)
  }

  leave(convId: number): Promise<void> {
    return this.rest.post(`/convs/${convId}/leave`)
  }

  dissolve(convId: number): Promise<void> {
    return this.rest.post(`/convs/${convId}/dissolve`)
  }

  /** 本人设置：置顶、免打扰、从列表移除；只改出现的字段，返回修改后的三项。 */
  settings(convId: number, req: ConvSettingsRequest): Promise<ConvSettings> {
    return this.rest.patch(`/convs/${convId}/settings`, req)
  }

  /** 历史消息向上翻页，或按消息 ID 取（msg_ids 由 RestClient 用逗号连接）。 */
  history(convId: number, query: ConvHistoryQuery = {}): Promise<ConvHistoryResponse> {
    return this.rest.get(`/convs/${convId}/messages`, { ...query, msg_ids: query.msg_ids })
  }

  /** 按消息 ID 取，一次最多 50 个；一页太大没给全（has_more）时用剩下的接着取。看不到的、已经没有的不在结果里。 */
  async messagesByIds(convId: number, ids: string[]): Promise<Message[]> {
    const got: Message[] = []
    for (let left = ids; left.length; ) {
      const { items, has_more } = await this.history(convId, { msg_ids: left })
      got.push(...items)
      const here = new Set(items.map((m) => m.id))
      const rest = left.filter((id) => !here.has(id))
      if (!has_more || rest.length === left.length) break // 一条新的都没有：不再取，免得一直循环
      left = rest
    }
    return got
  }

  /** 单独提醒还没读这条消息的人（发送者本人、3 天内的消息、30 分钟一次）。 */
  remind(convId: number, msgId: string, req: MsgRemindRequest = {}): Promise<MsgRemindResponse> {
    return this.rest.post(`/convs/${convId}/messages/${msgId}/remind`, req)
  }

  forward(convId: number, req: ConvForwardRequest): Promise<ConvForwardResponse> {
    return this.rest.post(`/convs/${convId}/forward`, req)
  }

  /** 全部在会话中成员的已读位置快照；打开会话时先 conv.watch 再调它，之后靠 read.push。 */
  reads(convId: number): Promise<ConvReadsResponse> {
    return this.rest.get(`/convs/${convId}/reads`)
  }

  commonGroups(query: ConvCommonGroupsQuery): Promise<ConvCommonGroupsResponse> {
    return this.rest.get('/convs/common-groups', query)
  }
}
