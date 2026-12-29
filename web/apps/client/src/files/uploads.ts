/**
 * 上传到空间（spaces.md「上传到空间」）：先走通用的上传引擎，传完再登记到目录。
 * 同名文件成为新版本；目录里有同名文件夹时登记不了，给出服务端建议的名称。
 */
import { computed, reactive } from 'vue'
import { ApiError, blobSource, plainName, spaceErrorText, type UploadSnapshot } from '@im/core'
import type { SpaceAddFileRequest } from '@im/protocol'
import { im } from '../client'
import { toast } from '../im/notify'
import { cancelUpload, unfinished, uploadSnapshots, uploads } from '../im/transfers'
import { refresh } from './state'

/** 上传任务带的信息（meta）；和聊天的上传（带 convId）分开。 */
interface SpaceUploadMeta {
  spaceId: number
  parentId: number
}

export interface SpaceUpload {
  snapshot: UploadSnapshot
  /** 传完以后登记失败的原因；还在传、正在登记时为空字符串。 */
  problem: string
  /** 同名冲突时建议的名称。 */
  suggested: string
}

interface Filing {
  state: 'busy' | 'failed' | 'done'
  problem: string
  suggested: string
}

const filings = reactive(new Map<string, Filing>())

function metaOf(s: UploadSnapshot): SpaceUploadMeta | undefined {
  const meta = s.meta as Partial<SpaceUploadMeta> | undefined
  return meta?.spaceId ? { spaceId: meta.spaceId, parentId: meta.parentId ?? 0 } : undefined
}

// 没登记好的一直留着：失败的要能看到原因、能重试；刚传完、还没开始登记的也算
unfinished.test = (s) => !!metaOf(s) && filings.get(s.id)?.state !== 'done'

/** 主区下面的上传卡片：正在传的、没传成的、传完还没登记好的。 */
export const spaceUploads = computed<SpaceUpload[]>(() =>
  uploadSnapshots.value
    .filter((s) => metaOf(s) && filings.get(s.id)?.state !== 'done')
    .map((snapshot) => ({ snapshot, problem: filings.get(snapshot.id)?.problem ?? '', suggested: filings.get(snapshot.id)?.suggested ?? '' })),
)

/** 逐个检查大小和类型，不合规的提示原因后跳过，其余加入上传队列；返回加入的个数。 */
export async function uploadTo(spaceId: number, parentId: number, files: File[]): Promise<number> {
  let added = 0
  for (const file of files) {
    const problem = await uploads.check(file)
    if (problem) {
      toast(files.length > 1 ? `${plainName(file.name)}：${problem}` : problem, 'warn', 4000)
      continue
    }
    const meta: SpaceUploadMeta = { spaceId, parentId }
    uploads.add(blobSource(file, file.name), { purpose: 'space', space_id: spaceId, parent_id: parentId }, { ...meta })
    added++
  }
  return added
}

/** 同时最多登记几个：服务端限制每人同时的写请求，一次传很多小文件时不能一起发。 */
const MAX_FILING = 2
/** 被限制时隔 1 秒再试，最多这么多次（同 @im/core 的上传）。 */
const RATE_LIMIT_RETRIES = 30
let filingNow = 0
const queue: Array<() => void> = []

/** 登记到目录，排队进行；name 用于换个名称再试。 */
export async function fileUpload(id: string, name?: string): Promise<void> {
  const find = () => uploadSnapshots.value.find((x) => x.id === id)
  const s = find()
  const meta = s && metaOf(s)
  if (!s?.file || !meta || filings.get(id)?.state === 'busy' || filings.get(id)?.state === 'done') return
  filings.set(id, { state: 'busy', problem: '', suggested: '' })
  const req: SpaceAddFileRequest = { parent_id: meta.parentId, file_id: s.file.id }
  if (name) req.name = name
  if (filingNow < MAX_FILING) filingNow++
  else await new Promise<void>((resolve) => queue.push(resolve)) // 前一个登记完，名额直接给它
  try {
    for (let limited = 0; ; limited++) {
      // 等的时候取消了，或者退出了登录
      if (!find() || filings.get(id)?.state !== 'busy') return
      try {
        const entry = await im.spaces.addFile(meta.spaceId, req)
        if (!find()) return
        filings.set(id, { state: 'done', problem: '', suggested: '' })
        toast((entry.version ?? 1) > 1 ? `${plainName(entry.name)} 已更新为第 ${entry.version} 版` : `${plainName(entry.name)} 已上传`, 'ok')
        refresh()
        return
      } catch (e) {
        if (e instanceof ApiError && e.code === 'rate_limited' && limited < RATE_LIMIT_RETRIES) {
          await new Promise((resolve) => setTimeout(resolve, 1000))
          continue
        }
        if (!find() || filings.get(id)?.state !== 'busy') return
        const suggested = e instanceof ApiError && e.code === 'space_name_exists' ? String(e.details.suggested_name ?? '') : ''
        filings.set(id, { state: 'failed', problem: suggested ? '这里已经有同名的文件夹' : spaceErrorText(e, '没有存进文件库'), suggested })
        return
      }
    }
  } finally {
    const next = queue.shift()
    if (next) next()
    else filingNow--
  }
}

/** 取消上传；传完但登记不了的，从列表里去掉（没登记的文件由服务端清理）。 */
export function discardUpload(id: string): void {
  if (uploads.get(id)?.snapshot.phase === 'done') filings.set(id, { state: 'done', problem: '', suggested: '' })
  else cancelUpload(id)
}

uploads.onChange((s) => {
  if (s.phase === 'done' && metaOf(s) && !filings.has(s.id)) void fileUpload(s.id)
})
