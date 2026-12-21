/**
 * 流式 SHA-256（FIPS 180-4），纯 TypeScript，可在 Web Worker 和主线程里用。
 *
 * 为什么自己写：浏览器的 crypto.subtle.digest 只能一次算完整个缓冲区，4 GB 文件读不进内存；
 * 技术设计「上传流程」提到浏览器端用 WebAssembly 库流式计算，本仓库没有引入额外的依赖，
 * 先用这份实现，速度结论见 docs/verification/大文件上传.md。
 *
 * 分块（8 MB）自身的哈希仍优先用 crypto.subtle（原生实现，见 file-hash.ts）。
 */

const K = new Int32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
])

const HEX = Array.from({ length: 256 }, (_, i) => i.toString(16).padStart(2, '0'))

/** 字节转 64 位以内的小写十六进制串。 */
export function toHex(bytes: Uint8Array): string {
  let out = ''
  for (let i = 0; i < bytes.length; i++) out += HEX[bytes[i]!]
  return out
}

export class Sha256 {
  private readonly h = new Int32Array([
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
  ])
  private readonly w = new Int32Array(64)
  /** 不满 64 字节、留到下次的尾巴。 */
  private readonly buf = new Uint8Array(64)
  private bufLen = 0
  /** 已输入的总字节数（4 GB 以上仍在双精度整数范围内）。 */
  private total = 0
  private finished = false

  update(data: Uint8Array): this {
    if (this.finished) throw new Error('SHA-256 已经算完，不能再追加数据')
    let pos = 0
    const len = data.length
    this.total += len
    if (this.bufLen > 0) {
      const take = Math.min(64 - this.bufLen, len)
      this.buf.set(data.subarray(0, take), this.bufLen)
      this.bufLen += take
      pos = take
      if (this.bufLen < 64) return this
      this.blocks(this.buf, 0, 64)
      this.bufLen = 0
    }
    const whole = (len - pos) & ~63
    if (whole > 0) {
      this.blocks(data, pos, whole)
      pos += whole
    }
    if (pos < len) {
      this.buf.set(data.subarray(pos), 0)
      this.bufLen = len - pos
    }
    return this
  }

  digest(): Uint8Array {
    if (!this.finished) {
      this.finished = true
      const bits = this.total * 8
      const pad = new Uint8Array(this.bufLen < 56 ? 64 : 128)
      pad.set(this.buf.subarray(0, this.bufLen))
      pad[this.bufLen] = 0x80
      const end = pad.length
      // 长度按 64 位大端写在末尾；超过 2^32 的部分用除法取高位
      const hi = Math.floor(bits / 0x100000000)
      const lo = bits >>> 0
      pad[end - 8] = hi >>> 24
      pad[end - 7] = hi >>> 16
      pad[end - 6] = hi >>> 8
      pad[end - 5] = hi
      pad[end - 4] = lo >>> 24
      pad[end - 3] = lo >>> 16
      pad[end - 2] = lo >>> 8
      pad[end - 1] = lo
      this.blocks(pad, 0, end)
    }
    const out = new Uint8Array(32)
    for (let i = 0; i < 8; i++) {
      const v = this.h[i]!
      out[i * 4] = v >>> 24
      out[i * 4 + 1] = v >>> 16
      out[i * 4 + 2] = v >>> 8
      out[i * 4 + 3] = v
    }
    return out
  }

  hex(): string {
    return toHex(this.digest())
  }

  /** 压缩 data[off, off+len)，len 是 64 的倍数。热路径：局部变量 + Int32 运算。 */
  private blocks(data: Uint8Array, off: number, len: number): void {
    const w = this.w
    const h = this.h
    let h0 = h[0]!
    let h1 = h[1]!
    let h2 = h[2]!
    let h3 = h[3]!
    let h4 = h[4]!
    let h5 = h[5]!
    let h6 = h[6]!
    let h7 = h[7]!
    const end = off + len
    for (let p = off; p < end; p += 64) {
      for (let i = 0; i < 16; i++) {
        const j = p + i * 4
        w[i] = (data[j]! << 24) | (data[j + 1]! << 16) | (data[j + 2]! << 8) | data[j + 3]!
      }
      for (let i = 16; i < 64; i++) {
        const x = w[i - 15]!
        const y = w[i - 2]!
        const s0 = ((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3)
        const s1 = ((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10)
        w[i] = (w[i - 16]! + s0 + w[i - 7]! + s1) | 0
      }
      let a = h0
      let b = h1
      let c = h2
      let d = h3
      let e = h4
      let f = h5
      let g = h6
      let hh = h7
      for (let i = 0; i < 64; i++) {
        const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7))
        const ch = (e & f) ^ (~e & g)
        const t1 = (hh + S1 + ch + K[i]! + w[i]!) | 0
        const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10))
        const maj = (a & b) ^ (a & c) ^ (b & c)
        const t2 = (S0 + maj) | 0
        hh = g
        g = f
        f = e
        e = (d + t1) | 0
        d = c
        c = b
        b = a
        a = (t1 + t2) | 0
      }
      h0 = (h0 + a) | 0
      h1 = (h1 + b) | 0
      h2 = (h2 + c) | 0
      h3 = (h3 + d) | 0
      h4 = (h4 + e) | 0
      h5 = (h5 + f) | 0
      h6 = (h6 + g) | 0
      h7 = (h7 + hh) | 0
    }
    h[0] = h0
    h[1] = h1
    h[2] = h2
    h[3] = h3
    h[4] = h4
    h[5] = h5
    h[6] = h6
    h[7] = h7
  }
}

/** 一次算完一段内存里的数据（秒传应答、没有 crypto.subtle 时的分块哈希）。 */
export function sha256Hex(...parts: Uint8Array[]): string {
  const s = new Sha256()
  for (const p of parts) s.update(p)
  return s.hex()
}
