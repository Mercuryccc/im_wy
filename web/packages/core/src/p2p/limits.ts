/**
 * 直连收消息、自动收图片的上限（docs/design/降级状态机.md §12）。直连不经过服务端，服务端的限制管不到，由接收的终端自己把关。
 */

/** 一个人连着发来的消息最多先收这么多条，之后每秒这么多。一次补发积压的消息要够用：超过的对方 30 秒后才重发。 */
const MSG_BURST = 200
const MSG_PER_SECOND = 10

/** 自动收图片：同一个人一小时内最多几张、多少字节。 */
export const AUTO_IMAGES = 100
export const AUTO_BYTES = 300 * 1024 * 1024
const AUTO_WINDOW_MS = 60 * 60_000
/** 收件目录到了这么大、磁盘剩余不到这么多，就不自动收。 */
export const INBOX_MAX = 2 * 1024 ** 3
export const DISK_KEEP = 5 * 1024 ** 3

/** 收件目录现在的大小和磁盘剩余，字节。 */
export interface InboxRoom {
  used: number
  free: number
}

/** 按人计的令牌桶。 */
export class MessageRate {
  private readonly buckets = new Map<number, { left: number; at: number }>()

  take(userId: number, now: number): boolean {
    const b = this.buckets.get(userId) ?? { left: MSG_BURST, at: now }
    // 本机时间往回调过：从现在重新算起
    const left = Math.min(MSG_BURST, b.left + (Math.max(0, now - b.at) / 1000) * MSG_PER_SECOND)
    const ok = left >= 1
    this.buckets.set(userId, { left: ok ? left - 1 : left, at: now })
    return ok
  }

  clear(): void {
    this.buckets.clear()
  }
}

/** 自动收过的图片：按人看一小时内的张数和大小。 */
export class AutoImages {
  private list: Array<{ id: string; userId: number; size: number; at: number }> = []

  allows(id: string, userId: number, size: number, now: number): boolean {
    this.list = this.list.filter((x) => Math.abs(now - x.at) < AUTO_WINDOW_MS)
    // 同一张接着收的不重复算
    const mine = this.list.filter((x) => x.userId === userId && x.id !== id)
    return mine.length < AUTO_IMAGES && mine.reduce((n, x) => n + x.size, size) <= AUTO_BYTES
  }

  add(id: string, userId: number, size: number, now: number): void {
    if (!this.list.some((x) => x.id === id)) this.list.push({ id, userId, size, at: now })
  }
}
