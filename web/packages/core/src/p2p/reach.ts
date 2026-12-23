/**
 * 谁在局域网里连得上（docs/design/降级状态机.md §3）：广播看到的、试连成功的、有连接来往的都算，150 秒没有动静就不算。
 */
import type { P2PPeer } from '@im/protocol'
import type { DirectSighting, DirectTarget } from './link'

export const REACH_TTL_MS = 150_000

interface Seen {
  user_id: number
  /** 最近一次确认连得上的时间；连接失败时清零。 */
  at: number
  /** 最近一次收到广播的时间和地址（只有本网段收得到）。 */
  lanAt: number
  addr?: string
  /** 最近一次连不上的时间；又有动静时清零。 */
  failedAt: number
}

export interface ReachCount {
  total: number
  /** 本网段（收到过广播）。 */
  lan: number
  /** 其他网段。 */
  other: number
}

export class Reach {
  private readonly seen = new Map<string, Seen>()

  constructor(private readonly now: () => number = () => Date.now()) {}

  clear(): void {
    this.seen.clear()
  }

  private entry(userId: number, deviceId: string): Seen {
    let s = this.seen.get(deviceId)
    if (!s) this.seen.set(deviceId, (s = { user_id: userId, at: 0, lanAt: 0, failedAt: 0 }))
    return s
  }

  /** 收到广播；返回是不是刚发现（之前不可达）。 */
  sighted(s: DirectSighting): boolean {
    const fresh = !this.device(s.device_id)
    const now = this.now()
    Object.assign(this.entry(s.user_id, s.device_id), { at: now, lanAt: now, addr: s.addr, failedAt: 0 })
    return fresh
  }

  /** 连接、试连成功；返回是不是刚发现。 */
  ok(peer: { user_id: number; device_id: string }): boolean {
    const fresh = !this.device(peer.device_id)
    Object.assign(this.entry(peer.user_id, peer.device_id), { at: this.now(), failedAt: 0 })
    return fresh
  }

  failed(peer: { user_id: number; device_id: string }): void {
    Object.assign(this.entry(peer.user_id, peer.device_id), { at: 0, lanAt: 0, addr: undefined, failedAt: this.now() })
  }

  /** 这台终端连得上吗。 */
  device(deviceId: string): boolean {
    const s = this.seen.get(deviceId)
    return !!s && s.at > 0 && this.now() - s.at < REACH_TTL_MS
  }

  user(userId: number): boolean {
    for (const [id, s] of this.seen) if (s.user_id === userId && this.device(id)) return true
    return false
  }

  /** 刚刚才连不上（一分钟内），不用马上再试。 */
  justFailed(deviceId: string): boolean {
    const s = this.seen.get(deviceId)
    return !!s && s.failedAt > 0 && this.now() - s.failedAt < 60_000
  }

  /** 在线人数，按人算，不含本人。 */
  count(meId: number): ReachCount {
    const lan = new Set<number>()
    const all = new Set<number>()
    for (const [id, s] of this.seen) {
      if (s.user_id === meId || !this.device(id)) continue
      all.add(s.user_id)
      if (s.lanAt) lan.add(s.user_id)
    }
    return { total: all.size, lan: lan.size, other: all.size - lan.size }
  }

  /** 要连这台终端时用的地址：广播看到的在前，地址表里的在后。 */
  target(peer: P2PPeer): DirectTarget {
    const seen = this.seen.get(peer.device_id)?.addr
    const known = peer.lan_addrs.map((ip) => `${ip}:${peer.p2p_port}`)
    return { user_id: peer.user_id, device_id: peer.device_id, addrs: seen ? [seen, ...known.filter((a) => a !== seen)] : known }
  }
}
