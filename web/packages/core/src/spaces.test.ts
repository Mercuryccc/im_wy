import { describe, expect, it } from 'vitest'
import type { Space } from '@im/protocol'
import { ApiError, RestClient } from './rest'
import { SpaceApi } from './space-api'
import {
  countText,
  kbView,
  parseAppLink,
  previewKind,
  quotaView,
  spaceCaps,
  spaceErrorText,
  spaceHint,
  spaceNameProblem,
  spaceNote,
  spaceTitle,
  staleCursor,
  stemLength,
} from './spaces'

const GB = 1024 ** 3
const dept: Space = {
  id: 3,
  kind: 'dept',
  name: '信息技术部空间',
  state: 'active',
  member_count: 23,
  my_perm: 'readwrite',
  quota_bytes: 200 * GB,
  used_bytes: 46 * GB,
  created_at: '2026-12-21T02:00:00.000Z',
}

describe('权限', () => {
  it('按空间权限和共享权限决定能做什么', () => {
    expect(spaceCaps('admin')).toEqual({ write: true, trash: true, manage: true })
    expect(spaceCaps('readwrite')).toEqual({ write: true, trash: true, manage: false })
    expect(spaceCaps('edit')).toEqual({ write: true, trash: false, manage: false })
    for (const perm of ['readonly', 'view', undefined, 'unknown']) {
      expect(spaceCaps(perm)).toEqual({ write: false, trash: false, manage: false })
    }
  })
})

describe('空间显示', () => {
  it('名称：只有本人的个人空间叫“我的文件”', () => {
    const mine = { kind: 'personal', name: '王强的个人空间', owner: { id: 9, display_name: '王强' } }
    expect(spaceTitle(mine, 9)).toBe('我的文件')
    expect(spaceTitle(mine, 21)).toBe('王强的个人空间')
    expect(spaceTitle(dept, 9)).toBe('信息技术部空间')
  })

  it('说明随权限和状态变化', () => {
    expect(spaceHint(dept)).toBe('23 人 · 可上传和编辑')
    expect(spaceHint({ ...dept, my_perm: 'readonly' })).toBe('23 人 · 只能浏览和下载')
    const group = { ...dept, kind: 'group', member_count: 7, quota_bytes: 20 * GB, used_bytes: 3 * GB }
    expect(spaceHint(group)).toBe('7 人 · 3 / 20 GB')
    expect(spaceHint({ ...group, state: 'group_dissolved' })).toContain('群已解散')
    expect(spaceNote(dept)).toBe('部门成员可上传和编辑 · 其他部门不可见')
    expect(spaceNote({ ...dept, my_perm: 'readonly' })).toContain('只读成员')
  })

  it('容量用上限的单位；没满不显示 100%，用了一点不显示 0', () => {
    expect(quotaView(46 * GB, 200 * GB)).toEqual({ text: '46 / 200 GB', percent: 23, tone: '' })
    expect(quotaView(0, 5 * GB)).toEqual({ text: '0 / 5 GB', percent: 0, tone: '' })
    expect(quotaView(1024, 5 * GB)).toEqual({ text: '0.1 / 5 GB', percent: 1, tone: '' })
    expect(quotaView(4.999 * GB, 5 * GB)).toMatchObject({ percent: 99, tone: 's-warn' })
    expect(quotaView(6 * GB, 5 * GB)).toEqual({ text: '6 / 5 GB', percent: 100, tone: 's-bad' })
    expect(quotaView(10, 0)).toMatchObject({ percent: 100, tone: 's-bad' })
  })

  it('知识库状态和数量', () => {
    expect(kbView('done')).toEqual({ text: '已入库', tone: 's-ok' })
    expect(kbView(undefined)).toBeUndefined()
    expect(countText(3, 8)).toBe('3 个文件夹 · 8 个文件')
    expect(countText(0, 12)).toBe('12 个文件')
    expect(countText()).toBe('空文件夹')
  })
})

describe('名称规则', () => {
  it('拒绝空名称、超长、保留名和不能用在 Windows 文件名里的字符', () => {
    expect(spaceNameProblem('  ')).toBe('请输入名称')
    expect(spaceNameProblem('a'.repeat(129))).toContain('128')
    expect(spaceNameProblem('..')).toBeDefined()
    for (const ch of ['/', '\\', ':', '*', '?', '"', '<', '>', '|', '\n', '\u007f']) expect(spaceNameProblem(`a${ch}b`)).toBeDefined()
  })

  it('按字计数，首尾空白不算', () => {
    expect(spaceNameProblem(` ${'😀'.repeat(128)} `)).toBeUndefined()
    expect(spaceNameProblem('V1 技术设计（定稿）.docx')).toBeUndefined()
  })

  it('改名时选中扩展名之前的部分', () => {
    expect(stemLength({ kind: 'file', name: '技术设计.v2.docx' })).toBe(7)
    expect(stemLength({ kind: 'file', name: '.gitignore' })).toBe(10)
    expect(stemLength({ kind: 'dir', name: '2026.12' })).toBe(7)
  })
})

describe('预览类型', () => {
  it('按扩展名分类，HTML 和 SVG 不预览', () => {
    expect(previewKind('现场.PNG')).toBe('image')
    expect(previewKind('网络拓扑.pdf')).toBe('pdf')
    expect(previewKind('V1 技术设计.docx')).toBe('office')
    expect(previewKind('笔记.md')).toBe('text')
    for (const name of ['a.html', 'a.svg', 'a.zip', '没有扩展名']) expect(previewKind(name)).toBe('none')
  })
})

describe('应用内链接', () => {
  const origin = 'https://im.local'
  it('识别本服务器的文件库和公告链接', () => {
    expect(parseAppLink('https://im.local/spaces/3/entries/901', origin)).toEqual({ kind: 'space', spaceId: 3, entryId: 901 })
    expect(parseAppLink('/notices/88/', origin)).toEqual({ kind: 'notice', noticeId: 88 })
  })

  it('别的主机、协议、端口和路径都不认', () => {
    for (const url of [
      'https://evil.example/spaces/3/entries/901',
      'http://im.local/spaces/3/entries/901',
      'https://im.local:8443/spaces/3/entries/901',
      'https://im.local/spaces/3',
      'https://im.local/spaces/0/entries/1',
      'https://im.local/x/notices/88',
      'javascript:alert(1)',
      'https://',
    ])
      expect(parseAppLink(url, origin)).toBeUndefined()
  })
})

describe('错误说明', () => {
  it('按错误码给出说法', () => {
    const err = (code: string, details?: Record<string, unknown>) => new ApiError(409, code, '服务端说明', details)
    expect(spaceErrorText(err('space_readonly'))).toContain('只读')
    expect(spaceErrorText(err('not_found'))).toBe('无权访问，或文件已删除')
    expect(spaceErrorText(err('invalid_request', { fields: { parent_id: 'inside_self' } }))).toContain('它自己')
    expect(spaceErrorText(err('invalid_request', { fields: { name: 'invalid_char' } }))).toBe('名称里有不能用的字符，请先改名')
    expect(spaceErrorText(err('invalid_request', { fields: { name: 'too_long' } }))).toBe('名称超过 128 字，请先改短')
    expect(spaceErrorText(err('invalid_request', { fields: { name: 'required' } }))).toBe('服务端说明')
    expect(spaceErrorText(err('conflict'))).toBe('服务端说明')
    expect(spaceErrorText(new TypeError('fetch'))).toContain('网络')
    expect([err('invalid_request', { fields: { cursor: 'invalid' } }), err('invalid_request', { fields: { limit: 'invalid' } }), err('conflict'), new TypeError('fetch')].map(staleCursor)).toEqual([true, false, false, false])
  })
})

describe('SpaceApi', () => {
  it('路径、方法和请求体按接口文档', async () => {
    const calls: Array<[string, string, unknown]> = []
    const api = new SpaceApi(
      new RestClient({
        fetcher: async (url, init) => {
          calls.push([init?.method ?? 'GET', url, init?.body ? JSON.parse(String(init.body)) : undefined])
          return new Response(null, { status: 204 })
        },
      }),
    )
    await api.entries(3, { parent_id: 880, sort: 'name' })
    await api.addFile(3, { parent_id: 0, file_id: 6001 })
    await api.move(3, 901, 0)
    await api.restoreVersion(3, 901, 1)
    await api.setShares(40, 1201, [])
    await api.restore(3, 907)
    await api.restore(3, 907, '旧版拓扑 (1).png')
    await api.emptyTrash(3)
    expect(calls).toEqual([
      ['GET', '/api/v1/spaces/3/entries?parent_id=880&sort=name', undefined],
      ['POST', '/api/v1/spaces/3/files', { parent_id: 0, file_id: 6001 }],
      ['POST', '/api/v1/spaces/3/entries/901/move', { parent_id: 0 }],
      ['POST', '/api/v1/spaces/3/entries/901/versions/1/restore', undefined],
      ['PUT', '/api/v1/spaces/40/entries/1201/shares', { items: [] }],
      ['POST', '/api/v1/spaces/3/trash/907/restore', undefined],
      ['POST', '/api/v1/spaces/3/trash/907/restore', { name: '旧版拓扑 (1).png' }],
      ['DELETE', '/api/v1/spaces/3/trash', undefined],
    ])
  })
})
