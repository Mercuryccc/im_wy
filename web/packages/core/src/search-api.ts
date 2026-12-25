/**
 * 搜索接口（docs/api/http/search.md）：搜消息、文件、公告。
 * 联系人和群不经服务端，由客户端在通讯录和会话列表里找（search.md「搜索分工」）。
 */
import type {
  SearchFilesQuery,
  SearchFilesResponse,
  SearchMessagesQuery,
  SearchMessagesResponse,
  SearchNoticesQuery,
  SearchNoticesResponse,
} from '@im/protocol'
import type { RestClient } from './rest'

export class SearchApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 搜消息：全局搜索，或带 conv_id 做会话内搜索（搜索服务不可用时服务端退回 MySQL，响应里 degraded 为 true）。 */
  messages(query: SearchMessagesQuery, signal?: AbortSignal): Promise<SearchMessagesResponse> {
    return this.rest.get('/search/messages', { ...query, conv_id: undefined }, signal)
  }

  /** 搜文件名和文件正文：scope 为 chat（聊天文件）或 space（文件库文件），两类分开展示所以分两次查。 */
  files(query: SearchFilesQuery, signal?: AbortSignal): Promise<SearchFilesResponse> {
    return this.rest.get('/search/files', query, signal)
  }

  notices(query: SearchNoticesQuery, signal?: AbortSignal): Promise<SearchNoticesResponse> {
    return this.rest.get('/search/notices', query, signal)
  }
}
