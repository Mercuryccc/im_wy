/**
 * 假模型：本机的一个 OpenAI 兼容服务（只有流式的 /chat/completions），登记成内网平台给服务端用。
 * 每次请求都停在那里，说什么、什么时候说完、要不要报错由用例决定，所以“逐字收到”“生成到一半”不靠等时间。
 */
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'
import { until } from './harness'

/** 假模型每次回答报告的用量，合计 42。 */
export const USAGE = { prompt_tokens: 30, completion_tokens: 12 }

interface ChatRequest {
  model: string
  stream: boolean
  messages: Array<{ role: string; content: string }>
}

/** 服务端发来的一次请求。 */
export class Turn {
  readonly model: string
  readonly messages: ChatRequest['messages']
  readonly authorization?: string
  /** 还没说完，服务端先断开了。 */
  aborted = false

  constructor(
    req: IncomingMessage,
    body: ChatRequest,
    private readonly res: ServerResponse,
  ) {
    this.model = body.model
    this.messages = body.messages
    this.authorization = req.headers.authorization
    res.on('close', () => (this.aborted = !res.writableFinished))
  }

  /** 最后一条，是这次的提问或材料。 */
  get prompt(): string {
    return this.messages.at(-1)?.content ?? ''
  }

  /** 吐一段文字。 */
  say(content: string): void {
    this.send({ choices: [{ index: 0, delta: { content } }] })
  }

  /** 正常说完，带上用量。 */
  finish(): void {
    this.send({ choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })
    this.send({ choices: [], usage: USAGE })
    this.res.end('data: [DONE]\n\n')
  }

  /** 一个字没说就报错。 */
  fail(status: number): void {
    this.res.writeHead(status, { 'Content-Type': 'application/json' })
    this.res.end(JSON.stringify({ error: { code: 'fake_error', message: '假模型报错' } }))
  }

  private send(data: unknown): void {
    if (!this.res.headersSent) this.res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    this.res.write(`data: ${JSON.stringify(data)}\n\n`)
  }
}

export class FakeModel {
  /** 到了、用例还没有取走的请求。 */
  readonly waiting: Turn[] = []
  private readonly server: Server

  private constructor() {
    this.server = createServer((req, res) => void this.receive(req, res))
  }

  static async open(): Promise<FakeModel> {
    const fake = new FakeModel()
    await new Promise<void>((resolve, reject) => {
      fake.server.once('error', reject)
      fake.server.listen(0, '127.0.0.1', resolve)
    })
    return fake
  }

  get baseUrl(): string {
    return `http://127.0.0.1:${(this.server.address() as AddressInfo).port}/v1`
  }

  /** 等服务端来问 model 这个模型。 */
  async turn(model: string): Promise<Turn> {
    const turn = await until(`服务端请求模型 ${model}`, () => this.waiting.find((t) => t.model === model))
    this.waiting.splice(this.waiting.indexOf(turn), 1)
    return turn
  }

  async close(): Promise<void> {
    this.server.closeAllConnections()
    await new Promise((resolve) => this.server.close(resolve))
  }

  private async receive(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const parts: Buffer[] = []
    for await (const part of req) parts.push(part as Buffer)
    const body = JSON.parse(Buffer.concat(parts).toString('utf8')) as ChatRequest
    if (req.method !== 'POST' || req.url !== '/v1/chat/completions' || !body.stream) {
      res.writeHead(400).end()
      return
    }
    this.waiting.push(new Turn(req, body, res))
  }
}
