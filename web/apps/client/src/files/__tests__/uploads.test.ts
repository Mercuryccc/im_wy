import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type UploadSnapshot } from '@im/core'

type Listener = (s: UploadSnapshot) => void

const h = vi.hoisted(() => ({ listener: undefined as unknown, check: vi.fn(), add: vi.fn(), get: vi.fn(), addFile: vi.fn(), toast: vi.fn(), refresh: vi.fn(), cancel: vi.fn() }))

vi.mock('../../client', () => ({ im: { spaces: { addFile: h.addFile } } }))
vi.mock('../../im/notify', () => ({ toast: h.toast }))
vi.mock('../state', () => ({ refresh: h.refresh }))
vi.mock('../../im/transfers', async () => {
  const { ref } = await import('vue')
  return {
    uploadSnapshots: ref([]),
    unfinished: {},
    cancelUpload: h.cancel,
    uploads: { check: h.check, add: h.add, get: h.get, onChange: (fn: Listener) => (h.listener = fn) },
  }
})

const transfers = await import('../../im/transfers')
const { discardUpload, fileUpload, spaceUploads, uploadTo } = await import('../uploads')
const list = transfers.uploadSnapshots as unknown as { value: UploadSnapshot[] }

function finish(id: string, meta: Record<string, unknown> = { spaceId: 3, parentId: 880 }): void {
  const s = { id, name: '巡检表.xlsx', size: 10, phase: 'done', file: { id: 7001 }, meta } as unknown as UploadSnapshot
  list.value = [...list.value, s]
  ;(h.listener as Listener)(s)
}
const settle = () => new Promise((r) => setTimeout(r, 0))

beforeEach(() => {
  vi.clearAllMocks()
  list.value = []
  h.addFile.mockResolvedValue({ name: '巡检表.xlsx', version: 1 })
})

describe('上传到空间', () => {
  it('带上空间和目录；不合规的跳过并说明是哪个文件', async () => {
    h.check.mockResolvedValueOnce('不能上传 exe 文件').mockResolvedValueOnce(undefined)
    expect(await uploadTo(3, 880, [new File([], 'a.exe'), new File(['1'], 'b.txt')])).toBe(1)
    expect(h.toast).toHaveBeenCalledWith('a.exe：不能上传 exe 文件', 'warn', 4000)
    expect(h.add.mock.calls[0]!.slice(1)).toEqual([{ purpose: 'space', space_id: 3, parent_id: 880 }, { spaceId: 3, parentId: 880 }])
  })

  it('传完登记到目录一次，成功后卡片消失并刷新', async () => {
    finish('u1')
    ;(h.listener as Listener)(list.value[0]!)
    expect(spaceUploads.value).toHaveLength(1)
    await settle()
    expect(h.addFile).toHaveBeenCalledTimes(1)
    expect(h.addFile).toHaveBeenCalledWith(3, { parent_id: 880, file_id: 7001 })
    expect(spaceUploads.value).toHaveLength(0)
    expect(h.refresh).toHaveBeenCalled()
  })

  it('同名文件成为新版本时说清楚是第几版', async () => {
    h.addFile.mockResolvedValue({ name: '巡检表.xlsx', version: 4 })
    finish('u2')
    await settle()
    expect(h.toast).toHaveBeenCalledWith('巡检表.xlsx 已更新为第 4 版', 'ok')
  })

  it('名称里的方向控制符：提示里去掉', async () => {
    h.check.mockResolvedValueOnce('不能上传 exe 文件').mockResolvedValueOnce(undefined)
    await uploadTo(3, 880, [new File([], 'a\u202e.exe'), new File(['1'], 'b.txt')])
    expect(h.toast).toHaveBeenLastCalledWith('a.exe：不能上传 exe 文件', 'warn', 4000)
    h.addFile.mockResolvedValue({ name: '巡检表\u202e.xlsx', version: 1 })
    finish('u9')
    await settle()
    expect(h.toast).toHaveBeenLastCalledWith('巡检表.xlsx 已上传', 'ok')
  })

  it('有同名文件夹时用建议的名称再试；容量不够时说明原因，可以去掉', async () => {
    h.addFile.mockRejectedValueOnce(new ApiError(409, 'space_name_exists', '', { suggested_name: '巡检表 (1).xlsx' }))
    finish('u3')
    await settle()
    expect(spaceUploads.value[0]).toMatchObject({ suggested: '巡检表 (1).xlsx', problem: '这里已经有同名的文件夹' })
    h.addFile.mockRejectedValueOnce(new ApiError(409, 'space_quota_exceeded', ''))
    await fileUpload('u3', '巡检表 (1).xlsx')
    expect(h.addFile).toHaveBeenLastCalledWith(3, { parent_id: 880, file_id: 7001, name: '巡检表 (1).xlsx' })
    expect(spaceUploads.value[0]!.problem).toContain('容量不够')
    h.get.mockReturnValue({ snapshot: list.value[0] })
    discardUpload('u3')
    expect(spaceUploads.value).toHaveLength(0)
    expect(h.cancel).not.toHaveBeenCalled()
  })

  it('很多文件几乎同时传完：同时只登记 2 个，其余排队，重试的也排', async () => {
    const done: Array<(v: unknown) => void> = []
    h.addFile.mockImplementation(() => new Promise((resolve) => done.push(resolve)))
    for (let i = 0; i < 20; i++) finish(`q${i}`)
    await settle()
    expect([h.addFile.mock.calls.length, spaceUploads.value.length]).toEqual([2, 20])
    expect(spaceUploads.value.every((u) => !u.problem)).toBe(true)
    done.shift()!({ name: 'a.txt' })
    await settle()
    expect([h.addFile.mock.calls.length, spaceUploads.value.length]).toEqual([3, 19])
    // 退出登录：排着的不再发
    list.value = []
    for (const next of done.splice(0)) next({ name: 'a.txt' })
    await settle()
    expect(h.addFile).toHaveBeenCalledTimes(3)
    expect(h.toast).toHaveBeenCalledTimes(1)
    // 名额都还回来了
    finish('q20')
    finish('q21')
    expect(h.addFile).toHaveBeenCalledTimes(5)
    for (const next of done.splice(0)) next({ name: 'a.txt' })
    await settle()
  })

  it('被限制：隔 1 秒再试，不显示失败；一直不行才算失败；等的时候取消了就不再试', async () => {
    vi.useFakeTimers()
    try {
      const limited = new ApiError(429, 'rate_limited', '')
      h.addFile.mockRejectedValueOnce(limited).mockRejectedValueOnce(limited)
      finish('r1')
      for (let i = 0; i < 2; i++) {
        await vi.advanceTimersByTimeAsync(999)
        expect(spaceUploads.value).toMatchObject([{ problem: '' }])
        expect(h.addFile).toHaveBeenCalledTimes(i + 1)
        await vi.advanceTimersByTimeAsync(1)
      }
      expect([h.addFile.mock.calls.length, spaceUploads.value.length]).toEqual([3, 0])

      h.addFile.mockReset().mockRejectedValue(limited)
      finish('r2')
      await vi.advanceTimersByTimeAsync(29_999)
      expect(spaceUploads.value).toMatchObject([{ problem: '' }])
      await vi.advanceTimersByTimeAsync(1)
      expect(h.addFile).toHaveBeenCalledTimes(31)
      expect(spaceUploads.value[0]!.problem).not.toBe('')

      void fileUpload('r2')
      await vi.advanceTimersByTimeAsync(1500)
      h.get.mockReturnValue({ snapshot: list.value[1] })
      discardUpload('r2')
      const before = h.addFile.mock.calls.length
      await vi.advanceTimersByTimeAsync(10_000)
      expect([h.addFile.mock.calls.length, spaceUploads.value.length]).toEqual([before, 0])
    } finally {
      vi.useRealTimers()
    }
  })

  it('聊天里的上传不归这里管', async () => {
    finish('u4', { convId: 1024, kind: 'file' })
    await settle()
    expect(h.addFile).not.toHaveBeenCalled()
    expect(spaceUploads.value).toHaveLength(0)
  })
})
