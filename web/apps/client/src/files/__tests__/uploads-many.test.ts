// @vitest-environment node
// 用真实的上传引擎和传输列表，只把接口换成假的
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({ addFile: vi.fn(), made: 0 }))

vi.mock('../../client', () => ({
  im: {
    state: 'online',
    files: {
      policy: async () => ({ max_file_size: 1 << 30, type_rule: 'blacklist', extensions: [], chunk_size: 1024, upload_parallel: 3 }),
      createUpload: async (req: { name: string; size: number }) => ({ status: 'completed', file: { id: ++h.made, name: req.name, size: req.size, mime: 'text/plain' } }),
    },
    spaces: { addFile: h.addFile },
  },
}))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../state', () => ({ refresh: vi.fn() }))

const { resetTransfers, uploadSnapshots } = await import('../../im/transfers')
const { fileUpload, spaceUploads, uploadTo } = await import('../uploads')

const files = (n: number) => Array.from({ length: n }, (_, i) => new File([`第 ${i} 个`], `${i}.txt`))
const names = () => spaceUploads.value.map((u) => u.snapshot.name)
const landed = () => new Set(h.addFile.mock.calls.map(([, req]) => (req as { file_id: number }).file_id)).size

afterEach(() => {
  resetTransfers()
  h.addFile.mockReset()
  h.made = 0
})

describe('一次传很多个', { timeout: 20_000 }, () => {
  it('有一个登记失败：后面又传完 100 多个，它的卡片还在，能重试', async () => {
    h.addFile.mockImplementation(async (_space, req: { file_id: number }) => {
      if (req.file_id === 5 && h.addFile.mock.calls.length < 150) throw new ApiError(409, 'space_name_exists', '', { suggested_name: '4 (1).txt' })
      return { name: 'a.txt' }
    })
    await uploadTo(3, 880, files(150))
    await vi.waitFor(() => expect([landed(), spaceUploads.value.length]).toEqual([150, 1]), 10_000)
    expect(spaceUploads.value[0]).toMatchObject({ suggested: '4 (1).txt', snapshot: { file: { id: 5 } } })
    expect(uploadSnapshots.value.length).toBeLessThan(110) // 登记好的仍只留最近 100 个左右
    await fileUpload(spaceUploads.value[0]!.snapshot.id, '4 (1).txt')
    expect([names(), h.addFile.mock.lastCall]).toEqual([[], [3, { parent_id: 880, file_id: 5, name: '4 (1).txt' }]])
  })

  it('登记得很慢，传完的超过 100 个：一个不少，全部登记', async () => {
    const waiting: Array<() => void> = []
    let slow = true
    h.addFile.mockImplementation(() => new Promise((resolve) => (slow ? waiting.push(() => resolve({ name: 'a.txt' })) : resolve({ name: 'a.txt' }))))
    await uploadTo(3, 880, files(150))
    await vi.waitFor(() => expect(uploadSnapshots.value.filter((s) => s.phase === 'done')).toHaveLength(150), 10_000)
    expect(names()).toHaveLength(150)
    slow = false
    for (const go of waiting) go()
    await vi.waitFor(() => expect([landed(), names()]).toEqual([150, []]), 10_000)
  })
})
