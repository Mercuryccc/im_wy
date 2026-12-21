/**
 * UUIDv7（消息 ID）：48 位毫秒时间戳 + 版本/变体位 + 62 位随机，小写带连字符。
 * 客户端生成，服务端按它幂等去重（ws.md msg.send）。
 */
export function uuid7(now: () => number = () => Date.now()): string {
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  const ts = now()
  const view = new DataView(bytes.buffer)
  // 48 位毫秒时间戳按大端写进前 6 字节：高 16 位 + 低 32 位。
  // 不能用 ts >>> 40 这类写法：JS 的移位只取低 32 位，移位数也按 32 取模。
  view.setUint16(0, Math.floor(ts / 2 ** 32))
  view.setUint32(2, ts >>> 0)
  // 版本位 7（0111）与变体位 10
  view.setUint8(6, (view.getUint8(6) & 0x0f) | 0x70)
  view.setUint8(8, (view.getUint8(8) & 0x3f) | 0x80)
  const hex = [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

/** 供校验：是否符合 UUIDv7 形状（小写、连字符、版本位 7）。 */
export function isUuid7(s: string): boolean {
  return /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(s)
}
