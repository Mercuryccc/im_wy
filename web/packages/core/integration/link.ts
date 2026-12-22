/**
 * 一台终端到服务端的网络：本机 TCP 转发，可以随时切断和恢复。
 * 每条线路用自己的来源 IP（127.0.1.x）连服务端，按 IP 的限流不会在用例之间互相影响。
 */
import { connect, createServer, type AddressInfo, type Server, type Socket } from 'node:net'

let lastHost = 0

export class Link {
  private readonly pairs = new Set<Socket>()
  private readonly server: Server
  private down = false
  private repliesLost = false

  private constructor(serverPort: number) {
    lastHost += 1
    if (lastHost > 250) throw new Error('来源 IP 用完了')
    const localAddress = `127.0.1.${lastHost}`
    this.server = createServer((client) => {
      if (this.down) {
        client.destroy()
        return
      }
      const upstream = connect({ host: '127.0.0.1', port: serverPort, localAddress })
      for (const [self, other] of [[client, upstream], [upstream, client]] as const) {
        this.pairs.add(self)
        self.setNoDelay(true)
        self.on('error', () => self.destroy())
        self.on('close', () => {
          this.pairs.delete(self)
          other.destroy()
        })
      }
      client.pipe(upstream)
      upstream.on('data', (chunk) => {
        if (this.repliesLost) return // 请求到了服务端，响应丢在路上
        if (!client.write(chunk)) {
          upstream.pause()
          client.once('drain', () => upstream.resume())
        }
      })
    })
  }

  static async open(serverPort: number): Promise<Link> {
    const link = new Link(serverPort)
    await new Promise<void>((resolve, reject) => {
      link.server.once('error', reject)
      link.server.listen(0, '127.0.0.1', resolve)
    })
    return link
  }

  get port(): number {
    return (this.server.address() as AddressInfo).port
  }

  /** 断网：断开全部连接，恢复之前连不上。 */
  cut(): void {
    this.down = true
    for (const s of [...this.pairs]) s.destroy()
  }

  /** 只丢服务端发回来的数据，发出去的照常到达；cut 之后 restore 恢复正常。 */
  loseReplies(): void {
    this.repliesLost = true
  }

  restore(): void {
    this.down = false
    this.repliesLost = false
  }

  async close(): Promise<void> {
    this.cut()
    await new Promise((resolve) => this.server.close(resolve))
  }
}
