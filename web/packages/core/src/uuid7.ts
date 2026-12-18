/**
 * UUIDv7（消息 ID）：48 位毫秒时间戳 + 版本/变体位 + 62 位随机，小写带连字符。
 * 客户端生成，服务端按它幂等去重（ws.md msg.send）。
 */
export function uuid7(now: () => number = () => Date.now()): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  const ts = now()
  // 48 位时间戳填前 6 字节
  bytes[0] = (ts >>> 40) & 0xff
  bytes[1] = (ts >>> 32) & 0xff
  bytes[2] = (ts >>> 24) & 0xff
  bytes[3] = (ts >>> 16) & 0xff
  bytes[4] = (ts >>> 8) & 0xff
  bytes[5] = ts & 0xff
  bytes[6] = (bytes[6] & 0x0f) | 0x70 // version 7
  bytes[8] = (bytes[8] & 0x3f) | 0x80 // variant 10
  const hex = [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/** 供校验：是否符合 UUIDv7 形状（小写、连字符、版本位 7）。 */
export function isUuid7(s: string): boolean {
  return /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(s)
}
