// @vitest-environment node
// 不需要 DOM；上传前算校验值要读文件字节，用 Node 自带的 File / Blob，不依赖 jsdom 对 Blob 的实现
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import type { Sticker, UploadSession } from '@im/protocol'
import { im } from '../../client'
import { toasts } from '../notify'
import {
  addStickerFromFile,
  addStickerFromMessage,
  deleteSticker,
  ensureStickers,
  loadStickers,
  markStickersStale,
  moveSticker,
  resetStickers,
  sendSticker,
  stickers,
  stickersChanged,
  stickersFailed,
  stickersLoaded,
} from '../stickers'
import { messageSender } from '../transfers'

// 连接层换成桩：收藏表情接口和上传接口都由测试给出
vi.mock('../../client', () => ({
  im: {
    state: 'online',
    files: {
      stickers: vi.fn(),
      addSticker: vi.fn(),
      deleteSticker: vi.fn(),
      orderStickers: vi.fn(),
      policy: vi.fn(),
      createUpload: vi.fn(),
      getUpload: vi.fn(),
      cancelUpload: vi.fn(),
    },
  },
}))

const api = vi.mocked(im.files)

function sticker(id: number, name = `表情${id}.gif`): Sticker {
  return { id, file: { id: 90000 + id, name, size: 4800, mime: 'image/gif' }, width: 240, height: 120, created_at: '2027-01-11T02:20:00.000Z' }
}

function lastToast(): string | undefined {
  return toasts.value.at(-1)?.text
}

beforeEach(() => {
  resetStickers()
  for (const fn of Object.values(api)) fn.mockReset()
})

afterEach(() => {
  delete messageSender.send
})

describe('收藏表情列表', () => {
  it('第一次打开面板才取；取过不重复取；断线重连后记为过期，下次打开再取', async () => {
    api.stickers.mockResolvedValue({ items: [sticker(1), sticker(2)] })
    ensureStickers()
    await vi.waitFor(() => expect(stickersLoaded.value).toBe(true))
    expect(stickers.value.map((s) => s.id)).toEqual([1, 2])
    ensureStickers()
    expect(api.stickers).toHaveBeenCalledTimes(1)
    markStickersStale()
    ensureStickers()
    expect(api.stickers).toHaveBeenCalledTimes(2)
  })

  it('stickers_changed：取过列表的马上重新取；没打开过面板的不取，等打开时再取', async () => {
    api.stickers.mockResolvedValue({ items: [sticker(1)] })
    stickersChanged()
    expect(api.stickers).not.toHaveBeenCalled()
    await loadStickers()
    api.stickers.mockResolvedValue({ items: [sticker(3), sticker(1)] })
    stickersChanged()
    await vi.waitFor(() => expect(stickers.value.map((s) => s.id)).toEqual([3, 1]))
  })

  it('第一次取失败显示失败；已经有列表时再取失败不打扰，仍显示旧的', async () => {
    api.stickers.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await loadStickers()
    expect(stickersFailed.value).toBe(true)
    expect(stickersLoaded.value).toBe(false)
    api.stickers.mockResolvedValueOnce({ items: [sticker(1)] })
    await loadStickers()
    expect(stickersFailed.value).toBe(false)
    api.stickers.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await loadStickers()
    expect(stickersFailed.value).toBe(false)
    expect(stickers.value.map((s) => s.id)).toEqual([1])
  })
})

describe('添加到表情', () => {
  it('从消息添加：没取过列表先取；新的排在最前；已经收藏过的只提示，不改顺序', async () => {
    api.stickers.mockResolvedValue({ items: [sticker(1), sticker(2)] })
    api.addSticker.mockResolvedValueOnce(sticker(5, '收到.gif'))
    expect(await addStickerFromMessage(100026)).toBe(true)
    expect(api.addSticker).toHaveBeenCalledWith(100026)
    expect(stickers.value.map((s) => s.id)).toEqual([5, 1, 2])
    expect(lastToast()).toBe('已添加，在表情面板的“收藏”里')

    api.addSticker.mockResolvedValueOnce(sticker(2))
    expect(await addStickerFromMessage(100030)).toBe(true)
    expect(stickers.value.map((s) => s.id)).toEqual([5, 1, 2])
    expect(lastToast()).toBe('这个表情已经在收藏里了')
  })

  it('还没上传的图片、已满 300 个时不调接口；服务端拒绝时说明原因', async () => {
    expect(await addStickerFromMessage(0)).toBe(false)
    expect(lastToast()).toBe('图片还没有上传，不能添加')

    api.stickers.mockResolvedValue({ items: Array.from({ length: 300 }, (_, i) => sticker(i + 1)) })
    expect(await addStickerFromMessage(100026)).toBe(false)
    expect(api.addSticker).not.toHaveBeenCalled()
    expect(lastToast()).toBe('收藏的表情已满 300 个，先删掉一些再添加')

    resetStickers()
    api.stickers.mockResolvedValue({ items: [] })
    const cases: Array<[ApiError, string]> = [
      [new ApiError(400, 'invalid_request', '', { fields: { file_id: 'not_image' } }), '只能添加 GIF、PNG、JPG 或 WebP 图片'],
      [new ApiError(400, 'invalid_request', '', { fields: { file_id: 'too_large_dimensions' } }), '图片太大，宽和高都不能超过 2048 像素'],
      [new ApiError(413, 'file_too_large', '', { max_size: 1048576 }), '表情图片不能超过 1 MB'],
      [new ApiError(404, 'not_found', ''), '图片不存在或没有权限，可能已经撤回'],
      [new ApiError(409, 'sticker_full', '', { max_count: 300 }), '收藏的表情已满 300 个，先删掉一些再添加'],
    ]
    for (const [err, text] of cases) {
      api.addSticker.mockRejectedValueOnce(err)
      expect(await addStickerFromMessage(100026)).toBe(false)
      expect(lastToast()).toBe(text)
    }
  })

  it('从本机添加：先在本机检查格式和大小；上传（用途 sticker）完成后加进收藏', async () => {
    api.stickers.mockResolvedValue({ items: [sticker(1)] })
    expect(await addStickerFromFile(new File(['x'], '截图.bmp', { type: 'image/bmp' }))).toBe(false)
    expect(lastToast()).toBe('只能添加 GIF、PNG、JPG 或 WebP 图片')
    expect(await addStickerFromFile(new File([new Uint8Array(1024 * 1024 + 1)], '大图.png', { type: 'image/png' }))).toBe(false)
    expect(lastToast()).toBe('表情图片不能超过 1 MB')
    expect(api.createUpload).not.toHaveBeenCalled()

    const file = { id: 300001, name: '好的.png', size: 3, mime: 'image/png' }
    api.policy.mockResolvedValue({ max_file_size: 4 * 1024 ** 3, type_rule: 'blacklist', extensions: [], chunk_size: 8 * 1024 * 1024, upload_parallel: 3 })
    api.createUpload.mockResolvedValue({ upload_id: 'up_1', status: 'completed', chunk_size: 8 * 1024 * 1024, chunk_count: 1, received: 'gA==', parallel: 3, file } as unknown as UploadSession)
    api.addSticker.mockResolvedValueOnce(sticker(7, '好的.png'))
    expect(await addStickerFromFile(new File(['png'], '好的.png', { type: 'image/png' }))).toBe(true)
    expect(api.createUpload).toHaveBeenCalledWith(expect.objectContaining({ name: '好的.png', size: 3, purpose: 'sticker' }))
    expect(api.addSticker).toHaveBeenCalledWith(300001)
    expect(stickers.value.map((s) => s.id)).toEqual([7, 1])
  })
})

describe('删除与排序', () => {
  beforeEach(async () => {
    api.stickers.mockResolvedValue({ items: [sticker(1), sticker(2), sticker(3)] })
    await loadStickers()
    api.stickers.mockClear()
  })

  it('挪位置：先改本地再提交全部 ID；失败时提示并取回服务端的顺序', async () => {
    api.orderStickers.mockResolvedValueOnce(undefined)
    await moveSticker(3, 0)
    expect(api.orderStickers).toHaveBeenCalledWith([3, 1, 2])
    expect(stickers.value.map((s) => s.id)).toEqual([3, 1, 2])

    await moveSticker(3, 0)
    expect(api.orderStickers).toHaveBeenCalledTimes(1)

    api.orderStickers.mockRejectedValueOnce(new ApiError(400, 'invalid_request', '', { expected: [1, 2, 3, 4] }))
    api.stickers.mockResolvedValue({ items: [sticker(1), sticker(2), sticker(3), sticker(4)] })
    await moveSticker(2, 0)
    expect(lastToast()).toBe('顺序没有保存，已恢复为最新的列表')
    await vi.waitFor(() => expect(stickers.value.map((s) => s.id)).toEqual([1, 2, 3, 4]))
  })

  it('删除：先从列表拿掉；失败时取回服务端的列表', async () => {
    api.deleteSticker.mockResolvedValueOnce(undefined)
    await deleteSticker(2)
    expect(api.deleteSticker).toHaveBeenCalledWith(2)
    expect(stickers.value.map((s) => s.id)).toEqual([1, 3])

    api.deleteSticker.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await deleteSticker(1)
    expect(lastToast()).toBe('没有删除，请重试')
    expect(api.stickers).toHaveBeenCalledTimes(1)
  })
})

describe('发表情', () => {
  it('发 sticker 消息：文件引用和尺寸取自收藏表情，不带引用回复', async () => {
    const send = vi.fn().mockResolvedValue('m1')
    messageSender.send = send
    await sendSticker(2048, sticker(5, '收到.gif'))
    expect(send).toHaveBeenCalledWith(2048, 'sticker', { file: { id: 90005, name: '收到.gif', size: 4800, mime: 'image/gif' }, width: 240, height: 120 })
  })

  it('降级期间不发，提示恢复连接后再发', async () => {
    const send = vi.fn()
    messageSender.send = send
    const client = im as unknown as { state: string }
    client.state = 'degraded'
    await sendSticker(2048, sticker(5))
    client.state = 'online'
    expect(send).not.toHaveBeenCalled()
    expect(lastToast()).toBe('降级期间不能发表情，恢复连接后再发')
  })
})
