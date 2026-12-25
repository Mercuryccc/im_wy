/** 公告、文件库、搜索、知识库几组用例共用的步骤。 */
import { expect } from 'vitest'
import type { Space, SpaceEntry } from '@im/protocol'
import { blobSource, UploadManager } from '../src/index'
import { until, type Terminal } from './harness'

/** 传一个文件到空间的目录，但不登记；返回结束时的快照。 */
export async function upload(t: Terminal, spaceId: number, name: string, text: string, parentId = 0) {
  const task = new UploadManager({ api: t.client.files }).add(blobSource(new Blob([text]), name), { purpose: 'space', space_id: spaceId, parent_id: parentId })
  await until('上传结束', () => task.phase === 'done' || task.phase === 'failed')
  return task.snapshot
}

/** 上传到空间，和界面一样分两步：先传文件，再登记到目录（web/apps/client/src/files/uploads.ts）。 */
export async function addFile(t: Terminal, spaceId: number, name: string, text: string, parentId = 0): Promise<SpaceEntry> {
  const { error, file } = await upload(t, spaceId, name, text, parentId)
  expect(error).toBeUndefined()
  return t.client.spaces.addFile(spaceId, { parent_id: parentId, file_id: file!.id })
}

/** 建一个群并开群空间，owner 是空间管理员。 */
export async function groupSpace(owner: Terminal, name: string, userIds: number[]): Promise<{ conv: number; space: Space }> {
  const { id } = await owner.client.convs.createGroup({ name, user_ids: userIds })
  return { conv: id, space: await owner.client.spaces.open(id) }
}

export async function ownSpace(t: Terminal): Promise<Space> {
  return (await t.client.spaces.list({ kind: 'personal' })).items[0]!
}

/** 搜索每人每秒最多 5 次：每次之前隔开一点。 */
export async function search<T>(run: () => Promise<T>): Promise<T> {
  await new Promise((r) => setTimeout(r, 250))
  return run()
}

/** 建索引是异步的（约 1 秒）：反复搜到结果合适为止。 */
export function searched<T>(what: string, run: () => Promise<T>, ok: (res: T) => boolean): Promise<T> {
  return until(what, async () => {
    const res = await search(run)
    return ok(res) ? { res } : undefined
  }).then((x) => x.res)
}
