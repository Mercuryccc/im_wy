import { describe, expect, it } from 'vitest'
import type { DownloadSnapshot } from './download'
import { RestClient } from './rest'
import { STICKER_BOX, downloadListText, downloadView, fitImage, formatEta, formatSpeed, isImageFile, messageFile, stickerProblem, stickerSizeError, uploadView } from './media'
import { ApiError } from './rest'
import type { UploadSnapshot } from './upload'

const GB = 1024 ** 3
const MB = 1024 ** 2

function snap(over: Partial<UploadSnapshot>): UploadSnapshot {
  return {
    id: 't1',
    name: '设备镜像-v2.iso',
    size: 3.2 * GB,
    target: { purpose: 'chat', conv_id: 1024 },
    phase: 'uploading',
    hashed: 3.2 * GB,
    sent: 0,
    speed: 0,
    instant: false,
    resumedFrom: 0,
    createdAt: 0,
    ...over,
  }
}

describe('isImageFile', () => {
  it('按扩展名判断，没有扩展名时看 MIME', () => {
    expect(isImageFile('截图.PNG')).toBe(true)
    expect(isImageFile('a.jpeg')).toBe(true)
    expect(isImageFile('a.bmp')).toBe(true)
    expect(isImageFile('a.svg', 'image/svg+xml')).toBe(false)
    expect(isImageFile('a.heic', 'image/heic')).toBe(false)
    expect(isImageFile('a.png.zip')).toBe(false)
    expect(isImageFile('image', 'image/png')).toBe(true)
    expect(isImageFile('image', 'application/octet-stream')).toBe(false)
  })
})

describe('messageFile', () => {
  it('取出图片、文件、表情的文件引用', () => {
    expect(messageFile('image', { file: { id: 7, name: 'a.png', size: 10, mime: 'image/png' }, width: 800, height: 600 })).toEqual({
      kind: 'image',
      id: 7,
      name: 'a.png',
      size: 10,
      mime: 'image/png',
      width: 800,
      height: 600,
    })
    expect(messageFile('file', { file: { id: 8, name: 'b.zip', size: 20 }, width: 3 })).toEqual({ kind: 'file', id: 8, name: 'b.zip', size: 20 })
    expect(messageFile('sticker', { file: { id: 9 }, width: 120, height: 120 })).toMatchObject({ kind: 'sticker', id: 9, name: '', size: 0 })
  })

  it('降级期间没补传的文件 id 为 0；内容不完整或别的类型为 undefined', () => {
    expect(messageFile('file', { file: { id: 0, name: '方案.docx' } })?.id).toBe(0)
    expect(messageFile('text', { text: 'x' })).toBeUndefined()
    expect(messageFile('image', {})).toBeUndefined()
    expect(messageFile('image', { file: { id: '7' } })).toBeUndefined()
    expect(messageFile('file', undefined)).toBeUndefined()
  })
})

describe('fitImage', () => {
  it('按比例缩进 360 × 360，不放大', () => {
    expect(fitImage(1920, 1080)).toEqual({ width: 360, height: 203 })
    expect(fitImage(1080, 1920)).toEqual({ width: 203, height: 360 })
    expect(fitImage(120, 80)).toEqual({ width: 120, height: 80 })
  })

  it('细长的图短边至少 48；不知道尺寸时为 undefined', () => {
    expect(fitImage(4000, 100)).toEqual({ width: 360, height: 48 })
    expect(fitImage(10, 10)).toEqual({ width: 48, height: 48 })
    expect(fitImage(undefined, 100)).toBeUndefined()
    expect(fitImage(0, 0)).toBeUndefined()
  })
})

describe('速度与剩余时间', () => {
  it('formatSpeed', () => {
    expect(formatSpeed(46 * MB)).toBe('46 MB/s')
    expect(formatSpeed(1.55 * MB)).toBe('1.6 MB/s')
    expect(formatSpeed(820 * 1024)).toBe('820 KB/s')
    expect(formatSpeed(100)).toBe('1 KB/s')
    expect(formatSpeed(0)).toBe('0 KB/s')
  })

  it('formatEta', () => {
    expect(formatEta(29.2)).toBe('约剩 30 秒')
    expect(formatEta(0.2)).toBe('约剩 1 秒')
    expect(formatEta(61)).toBe('约剩 2 分钟')
    expect(formatEta(3600)).toBe('约剩 1 小时')
    expect(formatEta(3600 + 19 * 60 + 5)).toBe('约剩 1 小时 20 分')
    expect(formatEta(undefined)).toBe('')
    expect(formatEta(Infinity)).toBe('')
  })
})

describe('downloadView', () => {
  const view = (s: Partial<DownloadSnapshot>) =>
    downloadView({ id: 'dl1', fileId: 7, name: 'a.zip', path: 'D:\\a.zip', size: 100 * MB, received: 58 * MB, speed: 0, phase: 'running', createdAt: 0, ...s }, () => '磁盘空间不够')

  it('各个阶段的文字和能做的操作', () => {
    expect(view({ speed: 46 * MB })).toMatchObject({ percent: 58, text: '58% · 46 MB/s', group: 'active', canCancel: true })
    expect(view({}).resumeLabel).toBeUndefined()
    expect(view({ phase: 'queued' }).text).toBe('等待下载')
    expect(view({ phase: 'checking' })).toMatchObject({ percent: 100, text: '正在核对文件', canCancel: false })
    expect(view({ phase: 'interrupted' })).toMatchObject({ tone: 's-warn', text: '网络中断，已暂停在 58%', warn: true, resumeLabel: '继续' })
    expect(view({ phase: 'interrupted', error: new ApiError(500, 'internal', '') }).text).toBe('服务器出错，已暂停在 58%')
    expect(view({ phase: 'failed', error: 'x' })).toMatchObject({ tone: 's-bad', text: '磁盘空间不够', warn: true, resumeLabel: '重试', canCancel: true })
    expect(view({ phase: 'done', finishedAt: new Date(2027, 0, 11, 9, 41).getTime() })).toMatchObject({ text: '已接收 · 100 MB · 09:41', group: 'done', canCancel: false })
    expect(view({ phase: 'canceled' }).group).toBe('hidden')
  })
})

describe('uploadView', () => {
  it('传输中：百分比、速度、剩余时间，主操作是暂停', () => {
    const v = uploadView(snap({ sent: Math.ceil(0.58 * 3.2 * GB), speed: 46 * MB, eta: 29.4 }))
    expect(v).toMatchObject({
      percent: 58,
      tone: '',
      amount: '1.9 GB / 3.2 GB',
      text: '58% · 46 MB/s · 约剩 30 秒',
      action: 'pause',
      actionLabel: '暂停',
      listText: '58% · 46 MB/s',
      group: 'active',
    })
  })

  it('刚开始还没有速度时只显示百分比；从断点继续时说明从哪里继续', () => {
    expect(uploadView(snap({ sent: 0 })).text).toBe('0%')
    expect(uploadView(snap({ sent: 0 })).amount).toBe('0 B / 3.2 GB')
    const v = uploadView(snap({ size: 2.1 * GB, sent: Math.ceil(0.4 * 2.1 * GB), resumedFrom: Math.ceil(0.37 * 2.1 * GB), speed: 41 * MB, eta: 35 }))
    expect(v.text).toBe('从断点 37% 继续 · 41 MB/s · 约剩 35 秒')
  })

  it('百分比没有浮点误差：正好 58 MB / 100 MB 是 58%', () => {
    expect(uploadView(snap({ size: 100 * MB, sent: 58 * MB })).percent).toBe(58)
    expect(uploadView(snap({ size: 100 * MB, sent: 100 * MB - 1 })).percent).toBe(99)
  })

  it('暂停、网络中断、失败：进度条语气和主操作', () => {
    expect(uploadView(snap({ phase: 'paused', sent: Math.ceil(0.58 * 3.2 * GB) }))).toMatchObject({
      tone: 's-neu',
      text: '已暂停 · 58%',
      action: 'resume',
      actionLabel: '继续',
    })
    expect(uploadView(snap({ phase: 'interrupted', sent: Math.ceil(0.37 * 3.2 * GB), error: '网络中断，已暂停在 36%' }))).toMatchObject({
      tone: 's-warn',
      text: '网络中断，已暂停在 37%',
      textTone: 'wn',
      actionLabel: '继续上传',
      listText: '网络中断，已暂停在 37%',
    })
    expect(uploadView(snap({ phase: 'failed', error: '管理员不允许发送 .iso 文件' }))).toMatchObject({
      tone: 's-bad',
      textTone: 'bad',
      action: 'retry',
      group: 'active',
    })
  })

  it('排队、算校验值、服务器校验', () => {
    expect(uploadView(snap({ phase: 'queued' }))).toMatchObject({ text: '等待上传', action: undefined, canCancel: true })
    expect(uploadView(snap({ phase: 'hashing', hashed: Math.ceil(0.23 * 3.2 * GB) }))).toMatchObject({ text: '正在计算校验值 23%', listText: '计算校验值 23%' })
    expect(uploadView(snap({ phase: 'completing', sent: 3.2 * GB }))).toMatchObject({ percent: 100, canCancel: false })
  })

  it('完成：秒传和普通上传的说明；取消的不显示', () => {
    const at = new Date(2026, 11, 21, 9, 41).getTime()
    expect(uploadView(snap({ phase: 'done', instant: true, finishedAt: at, size: 2.4 * MB }))).toMatchObject({
      text: '秒传完成（服务器已有相同文件）',
      textTone: 'ok',
      listText: '秒传 · 09:41',
      group: 'done',
    })
    expect(uploadView(snap({ phase: 'done', finishedAt: at, size: 2.4 * MB })).listText).toBe('已发送 · 2.4 MB · 09:41')
    expect(uploadView(snap({ phase: 'canceled' })).group).toBe('hidden')
  })

  it('下载记录', () => {
    expect(downloadListText(1.6 * GB, new Date(2026, 11, 21, 9, 22).getTime())).toBe('已开始下载 · 1.6 GB · 09:22')
    // 桌面端下载到本机后（原型 FileTransfer 的已完成）
    expect(downloadListText(1.6 * GB, new Date(2026, 11, 21, 9, 22).getTime(), '已接收')).toBe('已接收 · 1.6 GB · 09:22')
  })
})

describe('RestClient.resolveUrl', () => {
  it('浏览器端同源原样返回；base 是绝对地址时补上源', () => {
    expect(new RestClient().resolveUrl('/api/v1/files/1/download?ticket=dt_x')).toBe('/api/v1/files/1/download?ticket=dt_x')
    const desk = new RestClient({ base: 'https://im.example.local:8443/api/v1' })
    expect(desk.resolveUrl('/api/v1/files/1/download?ticket=dt_x')).toBe('https://im.example.local:8443/api/v1/files/1/download?ticket=dt_x')
    expect(desk.resolveUrl('https://other/x')).toBe('https://other/x')
  })
})

describe('收藏表情', () => {
  it('只收 GIF、PNG、JPG、WebP，不超过 1 MB；粘贴的图片没有扩展名时看 MIME', () => {
    expect(stickerProblem('收到.gif', 48_213)).toBeUndefined()
    expect(stickerProblem('OK.JPEG', 1024 * 1024)).toBeUndefined()
    expect(stickerProblem('image', 2000, 'image/webp')).toBeUndefined()
    expect(stickerProblem('截图.bmp', 2000)).toBe('只能添加 GIF、PNG、JPG 或 WebP 图片')
    expect(stickerProblem('说明.pdf', 2000)).toBe('只能添加 GIF、PNG、JPG 或 WebP 图片')
    expect(stickerProblem('大图.png', 1024 * 1024 + 1)).toBe('表情图片不能超过 1 MB')
    expect(stickerProblem('空.png', 0)).toBe('图片是空的')
  })

  it('服务端说宽或高太大：写明上限；别的原因不管', () => {
    for (const field of ['file_id', 'content.file.id']) expect(stickerSizeError({ fields: { [field]: 'too_large_dimensions' } })).toBe('图片太大，宽和高都不能超过 2048 像素')
    for (const details of [undefined, {}, { fields: { file_id: 'not_image' } }]) expect(stickerSizeError(details)).toBeUndefined()
  })

  it('表情消息按原图比例缩进 160 × 160，小图不放大', () => {
    expect(fitImage(240, 240, STICKER_BOX)).toEqual({ width: 160, height: 160 })
    expect(fitImage(120, 90, STICKER_BOX)).toEqual({ width: 120, height: 90 })
    expect(fitImage(480, 120, STICKER_BOX)).toEqual({ width: 160, height: 48 })
  })
})
