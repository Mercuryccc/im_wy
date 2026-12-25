/** 文件库联调：目录、上传和版本、只读成员、回收站。甲开的群空间，甲是空间管理员；乙是成员，丙不在群里。 */
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { EventSpaceEntriesChanged, EventSpaceUpdated } from '@im/protocol'
import { spaceCaps } from '../src/index'
import { ACCOUNTS, DEPTS, failure, Terminal, until } from './harness'
import { addFile, groupSpace, ownSpace, upload } from './library'

let jia: Terminal
let yi: Terminal
let bing: Terminal
beforeAll(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
})
afterAll(async () => {
  for (const t of [jia, yi, bing]) await t?.close()
})

const names = async (t: Terminal, space: number, parent_id = 0): Promise<string[]> => (await t.client.spaces.entries(space, { parent_id })).items.map((e) => e.name)
async function read(t: Terminal, fileId: number): Promise<string> {
  const { url } = await t.client.files.downloadTicket(fileId)
  const res = await t.fetch(url)
  expect(res.status).toBe(200)
  return res.text()
}
const readonly = { status: 403, code: 'space_readonly' }
const missing = { status: 404, code: 'not_found' }

describe('文件库', () => {
  it('能看到的空间：本人的、所在部门的、所在群的；别人的和别的部门的都看不到', async () => {
    const { space } = await groupSpace(jia, '联调空间群一', [ACCOUNTS.yi.id])
    const seen = async (t: Terminal) => (await t.client.spaces.list()).items
    for (const t of [jia, yi]) expect((await seen(t)).map((s) => s.id)).toContain(space.id)
    expect((await seen(bing)).map((s) => s.id)).not.toContain(space.id)
    const depts = (await seen(bing)).flatMap((s) => (s.dept ? [s.dept.id] : []))
    expect(depts).toContain(DEPTS.two.id)
    expect(depts).not.toContain(DEPTS.one.id)
    // 甲是系统管理员，也进不了乙的个人空间
    const own = await ownSpace(yi)
    for (const t of [jia, bing]) expect(await failure(t.client.spaces.entries(own.id))).toMatchObject(missing)
    expect(await failure(bing.client.spaces.get(space.id))).toMatchObject(missing)
  })

  it('建目录、上传；别人传同名文件成为新版本，旧版本还能下载；群外的人列不出来也下不了', async () => {
    const { space } = await groupSpace(jia, '联调空间群二', [ACCOUNTS.yi.id])
    const dir = await jia.client.spaces.mkdir(space.id, { parent_id: 0, name: '值班安排' })
    const first = await addFile(jia, space.id, '值班表.txt', '第一版 周一甲', dir.id)
    expect(first).toMatchObject({ parent_id: dir.id, kind: 'file', version: 1 })
    await until('乙收到目录变化', () => yi.events.some((e) => e.kind === EventSpaceEntriesChanged && e.space_id === space.id && (e.dir_ids as number[]).includes(dir.id)))

    const second = await addFile(yi, space.id, '值班表.txt', '第二版 周一乙', dir.id)
    expect(second).toMatchObject({ id: first.id, version: 2, updated_by: { id: ACCOUNTS.yi.id } })
    expect(await names(jia, space.id, dir.id)).toEqual(['值班表.txt'])
    const { items } = await jia.client.spaces.versions(space.id, first.id)
    expect(items.map((v) => [v.version, v.current, v.created_by.id])).toEqual([[2, true, ACCOUNTS.yi.id], [1, false, ACCOUNTS.jia.id]])
    expect(await read(jia, items[0]!.file.id)).toBe('第二版 周一乙')
    expect(await read(yi, items[1]!.file.id)).toBe('第一版 周一甲')

    expect(await failure(bing.client.spaces.entries(space.id, { parent_id: dir.id }))).toMatchObject(missing)
    for (const v of items) expect(await failure(bing.client.files.downloadTicket(v.file.id))).toMatchObject(missing)
  })

  it('设为只读的成员：立刻收到通知，能看能下载，上传、登记、新建、改名、删除都被拒绝；恢复读写后又能传', async () => {
    const { space } = await groupSpace(jia, '联调空间群三', [ACCOUNTS.yi.id])
    const file = await addFile(jia, space.id, '说明.txt', '只读成员也能看')
    const seen = yi.events.length
    await jia.client.spaces.setMemberPerm(space.id, ACCOUNTS.yi.id, 'readonly')
    await until('乙收到权限变化', () => yi.events.slice(seen).some((e) => e.kind === EventSpaceUpdated && e.space_id === space.id))
    const { my_perm } = await yi.client.spaces.get(space.id)
    expect(spaceCaps(my_perm)).toEqual({ write: false, trash: false, manage: false }) // 界面据此不显示这些入口
    expect(await read(yi, file.file!.id)).toBe('只读成员也能看')

    expect(await upload(yi, space.id, '不该进来.txt', '不该进来')).toMatchObject({ phase: 'failed', errorCode: 'space_readonly' })
    const { spaces } = yi.client
    const own = await addFile(yi, (await ownSpace(yi)).id, '自己的.txt', '自己的')
    for (const call of [
      () => spaces.addFile(space.id, { parent_id: 0, file_id: own.file!.id }),
      () => spaces.mkdir(space.id, { parent_id: 0, name: '新目录' }),
      () => spaces.rename(space.id, file.id, '改名.txt'),
      () => spaces.remove(space.id, file.id),
      () => spaces.trash(space.id),
    ]) {
      expect(await failure(call())).toMatchObject(readonly)
    }
    expect(await names(jia, space.id)).toEqual(['说明.txt'])
    expect(await failure(spaces.setMemberPerm(space.id, ACCOUNTS.yi.id, 'readwrite'))).toMatchObject({ status: 403, code: 'forbidden' })

    await jia.client.spaces.setMemberPerm(space.id, ACCOUNTS.yi.id, 'readwrite')
    await addFile(yi, space.id, '又能传了.txt', '又能传了')
    expect((await names(jia, space.id)).sort()).toEqual(['又能传了.txt', '说明.txt'].sort())
  })

  it('删除目录：里面的文件一起进回收站，看不到也下不了；恢复后目录、文件和旧版本都在', async () => {
    const { space } = await groupSpace(jia, '联调空间群四', [ACCOUNTS.yi.id])
    const dir = await jia.client.spaces.mkdir(space.id, { parent_id: 0, name: '旧资料' })
    await addFile(jia, space.id, '清单.txt', '清单一', dir.id)
    const file = await addFile(jia, space.id, '清单.txt', '清单二', dir.id)
    await yi.client.spaces.remove(space.id, dir.id)
    expect(await names(jia, space.id)).toEqual([])
    expect(await failure(jia.client.spaces.entry(space.id, file.id))).toMatchObject(missing)
    expect(await failure(jia.client.files.downloadTicket(file.file!.id))).toMatchObject(missing)
    const { items } = await jia.client.spaces.trash(space.id)
    expect(items).toHaveLength(1) // 随目录删除的不单独列
    expect(items[0]).toMatchObject({ entry: { id: dir.id, name: '旧资料' }, original_path: '', deleted_by: { id: ACCOUNTS.yi.id } })

    expect(await jia.client.spaces.restore(space.id, dir.id)).toMatchObject({ id: dir.id, parent_id: 0 })
    expect(await names(yi, space.id, dir.id)).toEqual(['清单.txt'])
    expect(await read(yi, file.file!.id)).toBe('清单二')
    expect((await yi.client.spaces.versions(space.id, file.id)).items.map((v) => v.version)).toEqual([2, 1])
    expect((await jia.client.spaces.trash(space.id)).items).toEqual([])
  })
})
