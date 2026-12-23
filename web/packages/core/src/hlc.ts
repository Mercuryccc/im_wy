/**
 * 混合逻辑时钟 HLC（同步引擎交付项）。
 *
 * 编码与文档一致：十进制字符串 = (毫秒时间戳 48 位) << 16 | 逻辑计数 16 位。
 * 节点标识不进编码，排序比较用 (millis, counter, node)。
 * 在线消息一律以服务端 HLC 为准（msg.send 响应里的 hlc 推进本地时钟）；
 * 本地 HLC 只用于降级消息的显示顺序与撤回时限估算（ws.md msg.recall）。
 */
export interface HlcValue {
  millis: number
  counter: number
  node: string
}

export function parseHlc(s: string): HlcValue {
  const n = BigInt(s)
  const millis = Number(n >> 16n)
  const counter = Number(n & 0xffffn)
  return { millis, counter, node: '' }
}

export function encodeHlc(v: { millis: number; counter: number }): string {
  return ((BigInt(v.millis) << 16n) | BigInt(v.counter & 0xffff)).toString()
}

/** (millis, counter, node) 字典序；与十进制字符串对同一 node 的顺序一致。 */
export function compareHlc(a: HlcValue, b: HlcValue): number {
  if (a.millis !== b.millis) return a.millis - b.millis
  if (a.counter !== b.counter) return a.counter - b.counter
  return a.node < b.node ? -1 : a.node > b.node ? 1 : 0
}

/** 按 (hlc, id) 排序显示（messages.md「显示顺序」）。 */
export function compareMessageOrder(a: { hlc: string; id: string }, b: { hlc: string; id: string }): number {
  const ha = parseHlc(a.hlc)
  const hb = parseHlc(b.hlc)
  const c = compareHlc(ha, hb)
  return c !== 0 ? c : a.id < b.id ? -1 : a.id > b.id ? 1 : 0
}

export interface HlcClockOptions {
  /** 节点标识：默认用随机串（排序仅在降级消息间需要稳定，node 冲突概率可忽略）。 */
  node?: string
  /** 时间源注入（测试）。 */
  now?: () => number
}

/** 对方的时间比本机晚这么多以上，就不拿来推进本机的时钟。 */
export const CLOCK_AHEAD_MS = 5 * 60_000

export class HlcClock {
  private millis: number
  private counter = 0
  private readonly node: string
  private readonly nowFn: () => number

  constructor(options?: HlcClockOptions) {
    this.node = options?.node ?? Math.floor(Math.random() * 0xffffffff).toString(16)
    this.nowFn = options?.now ?? (() => Date.now())
    this.millis = this.nowFn()
  }

  /** 本机事件：推进并返回编码字符串。 */
  now(): string {
    const hw = this.nowFn()
    if (hw > this.millis) {
      this.millis = hw
      this.counter = 0
    } else {
      this.counter += 1
    }
    return encodeHlc({ millis: this.millis, counter: this.counter })
  }

  /** 收到远端 HLC（消息或服务端响应）：时钟不得倒退；远端毫秒获胜时计数取远端计数 + 1（标准 HLC 接收规则）。 */
  recv(remote: string): void {
    const r = parseHlc(remote)
    const hw = this.nowFn()
    const m = Math.max(this.millis, hw, r.millis)
    if (m === this.millis && m === r.millis) this.counter = Math.max(this.counter, r.counter) + 1
    else if (m === this.millis) this.counter += 1
    else if (m === r.millis) this.counter = r.counter + 1
    else this.counter = 0
    this.millis = m
  }

  /** 看到一条消息的时间：比本机的时钟晚就推进，之后发的排在它后面；晚得离谱的不理会。 */
  observe(remote: string): void {
    const r = parseHlc(remote)
    if (r.millis <= this.nowFn() + CLOCK_AHEAD_MS && compareHlc(r, { ...this.value(), node: '' }) > 0) this.recv(remote)
  }

  /** 与服务端时间校正（auth 响应的 server_time）：偏差为正表示本机快。 */
  skewMs(serverTimeIso: string): number {
    return this.nowFn() - Date.parse(serverTimeIso)
  }

  value(): HlcValue {
    return { millis: this.millis, counter: this.counter, node: this.node }
  }
}
