/** 测试用 WebSocket 桩：记录发送的帧，手动触发 open/message/close。 */
export class MockSocket {
  static instances: MockSocket[] = []
  sent: Array<Record<string, unknown>> = []
  onopen?: () => void
  onmessage?: (event: { data: string }) => void
  onclose?: (event: { code: number }) => void
  onerror?: () => void
  readyState = 0

  constructor(public readonly url: string) {
    MockSocket.instances.push(this)
  }

  open(): void {
    this.readyState = 1
    this.onopen?.()
  }

  /** 收到服务端帧（对象自动序列化）。 */
  receive(frame: unknown): void {
    this.onmessage?.({ data: JSON.stringify(frame) })
  }

  send(data: string): void {
    this.sent.push(JSON.parse(data) as Record<string, unknown>)
  }

  close(code = 1000): void {
    if (this.readyState === 3) return
    this.readyState = 3
    this.onclose?.({ code })
  }
}
