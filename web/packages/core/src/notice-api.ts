/** 公告接口（docs/api/http/notices.md）：发布、草稿、我收到的和我发布的、阅读统计、提醒、撤回。 */
import type {
  NoticeComposeOptions,
  NoticeCreateRequest,
  NoticeDetail,
  NoticeDraft,
  NoticeDraftListResponse,
  NoticeDraftSaveRequest,
  NoticeListQuery,
  NoticeListResponse,
  NoticePublishedQuery,
  NoticePublishedResponse,
  NoticeReadResponse,
  NoticeRecipientsQuery,
  NoticeRecipientsResponse,
  NoticeRemindResponse,
  NoticeScope,
  NoticeScopeCountResponse,
  NoticeStats,
} from '@im/protocol'
import type { RestClient } from './rest'

export class NoticeApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 我收到的公告，按发布时间倒序；带未读数和没点“已阅”的条数。 */
  list(query: NoticeListQuery = {}): Promise<NoticeListResponse> {
    return this.rest.get('/notices', query)
  }

  /** 我发布的，含已撤回的。 */
  published(query: NoticePublishedQuery = {}): Promise<NoticePublishedResponse> {
    return this.rest.get('/notices/published', query)
  }

  /** 详情；打开后要另调 read 才算已读。 */
  get(noticeId: number): Promise<NoticeDetail> {
    return this.rest.get(`/notices/${noticeId}`)
  }

  read(noticeId: number): Promise<NoticeReadResponse> {
    return this.rest.post(`/notices/${noticeId}/read`)
  }

  /** 重要公告点“我已阅读”，同时记为已读。 */
  ack(noticeId: number): Promise<NoticeReadResponse> {
    return this.rest.post(`/notices/${noticeId}/read`)
  }

  stats(noticeId: number): Promise<NoticeStats> {
    return this.rest.get(`/notices/${noticeId}/stats`)
  }

  recipients(noticeId: number, query: NoticeRecipientsQuery): Promise<NoticeRecipientsResponse> {
    return this.rest.get(`/notices/${noticeId}/recipients`, query)
  }

  /** 提醒此刻未读的人；同一条公告 1 小时一次。 */
  remind(noticeId: number): Promise<NoticeRemindResponse> {
    return this.rest.post(`/notices/${noticeId}/remind`)
  }

  recall(noticeId: number): Promise<NoticeDetail> {
    return this.rest.post(`/notices/${noticeId}/recall`)
  }

  // ---- 发布和草稿（系统管理员、部门管理员） ----

  /** 能选的范围和发布部门；普通用户返回 forbidden，据此隐藏发布入口。 */
  composeOptions(): Promise<NoticeComposeOptions> {
    return this.rest.get('/notices/compose-options')
  }

  scopeCount(scope: NoticeScope): Promise<NoticeScopeCountResponse> {
    return this.rest.post('/notices/scope-count', { scope })
  }

  /** 发布；同一 request_id 重复提交只发布一次。 */
  publish(req: NoticeCreateRequest): Promise<NoticeDetail> {
    return this.rest.post('/notices', req)
  }

  drafts(): Promise<NoticeDraftListResponse> {
    return this.rest.get('/notices/drafts')
  }

  draft(draftId: number): Promise<NoticeDraft> {
    return this.rest.get(`/notices/drafts/${draftId}`)
  }

  createDraft(req: NoticeDraftSaveRequest): Promise<NoticeDraft> {
    return this.rest.post('/notices/drafts', req)
  }

  /** 整体替换，没给的字段清空。 */
  saveDraft(draftId: number, req: NoticeDraftSaveRequest): Promise<NoticeDraft> {
    return this.rest.put(`/notices/drafts/${draftId}`, req)
  }

  removeDraft(draftId: number): Promise<void> {
    return this.rest.delete(`/notices/drafts/${draftId}`)
  }
}
