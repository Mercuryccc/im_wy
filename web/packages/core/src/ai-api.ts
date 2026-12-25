/** AI 助手接口（docs/api/http/ai.md），面向用户的部分。提问走 msg.send，生成过程走 ai.delta（见 ai.ts）。 */
import type {
  AIChatUpdateRequest,
  AIForwardRequest,
  AIForwardResponse,
  AIKBAskRequest,
  AIModelsResponse,
  AIRegenerateRequest,
  AIStatusResponse,
  AISummaryRequest,
  AITask,
  AITaskStarted,
  AIWritingRequest,
  Conv,
} from '@im/protocol'
import type { RestClient } from './rest'

export class AiApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 本人能否使用 AI、各能力状态和今日额度。 */
  status(): Promise<AIStatusResponse> {
    return this.rest.get('/ai/status')
  }

  /** 本人可选的模型；默认模型排第一。 */
  models(feature?: string): Promise<AIModelsResponse> {
    return this.rest.get('/ai/models', { feature })
  }

  /** 新建 AI 对话；已经有一个没有消息的，服务端直接返回它。 */
  createChat(): Promise<Conv> {
    return this.rest.post('/ai/chats')
  }

  renameChat(convId: number, title: string): Promise<Conv> {
    return this.rest.patch(`/ai/chats/${convId}`, { title } satisfies AIChatUpdateRequest)
  }

  /** 从本人的对话列表里移除；没结束的回答一起停下。 */
  removeChat(convId: number): Promise<void> {
    return this.rest.delete(`/ai/chats/${convId}`)
  }

  /** 对一个提问重新生成回答：新回答追加在对话末尾，原来的保留。 */
  regenerate(req: AIRegenerateRequest): Promise<AITaskStarted> {
    return this.rest.post('/ai/chat/regenerate', { ...req, feature: 'kb' })
  }

  /** 问文件库：带 conv_id、msg_id 时写进 AI 对话；带 file_id 时只问这个文件，结果只推给本机。 */
  askKb(req: AIKBAskRequest): Promise<AITaskStarted> {
    return this.rest.post('/ai/kb/ask', req)
  }

  /** 总结一个会话；结果只推给本机。 */
  summary(req: AISummaryRequest): Promise<AITaskStarted> {
    return this.rest.post('/ai/summary', req)
  }

  /** 写作辅助、回复建议、公告起草；结果只推给本机。 */
  writing(req: AIWritingRequest): Promise<AITaskStarted> {
    return this.rest.post('/ai/writing', req)
  }

  /** 转发总结或 AI 回答：由服务端写入目标会话，保留“由 AI 生成”的标识。 */
  forward(req: AIForwardRequest): Promise<AIForwardResponse> {
    return this.rest.post('/ai/forward', req)
  }

  task(taskId: string): Promise<AITask> {
    return this.rest.get(`/ai/tasks/${encodeURIComponent(taskId)}`)
  }

  stop(taskId: string): Promise<AITask> {
    return this.rest.post(`/ai/tasks/${encodeURIComponent(taskId)}/stop`)
  }
}
