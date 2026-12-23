// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest'
import { blobSource, hashInWorker } from './file-hash'
import { sha256Hex } from './sha256'

type Reply = (w: FakeWorker) => void
class FakeWorker {
  static reply: Reply = () => undefined
  onmessage?: (e: { data: unknown }) => void
  onerror?: () => void
  terminate = vi.fn()
  postMessage(): void {
    queueMicrotask(() => FakeWorker.reply(this))
  }
}
vi.stubGlobal('Worker', FakeWorker)
afterEach(() => (FakeWorker.reply = () => undefined))

const source = () => blobSource(new Blob(['你好']), 'a.txt')

describe('Worker 里计算校验值', () => {
  it('脚本加载不到（服务器升级过，页面还是旧的）：改在主线程算，不让用户重发', async () => {
    FakeWorker.reply = (w) => w.onerror?.()
    expect(await hashInWorker(source())).toBe(sha256Hex(new TextEncoder().encode('你好')))
  })

  it('算到一半出错：提示重新发送', async () => {
    FakeWorker.reply = (w) => {
      w.onmessage?.({ data: { type: 'progress', done: 1 } })
      w.onerror?.()
    }
    await expect(hashInWorker(source())).rejects.toThrow('计算校验值失败，请重新发送')
  })

  it('加载不到时已经取消：按取消处理', async () => {
    const stop = new AbortController()
    FakeWorker.reply = (w) => {
      w.onerror?.()
      stop.abort()
    }
    await expect(hashInWorker(source(), { signal: stop.signal })).rejects.toMatchObject({ name: 'AbortError' })
  })
})
