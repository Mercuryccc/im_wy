import { describe, expect, it } from 'vitest'
import { blobSource } from './file-hash'
import { plainName } from './file-name'
import { messageFile } from './media'
import { messageSummary } from './present'

const ODD = '工资表\u202excod.exe'
const PLAIN = '工资表xcod.exe'

describe('文件名里改变显示方向的控制符', () => {
  it('显示时去掉，扩展名看起来就是真的；别的字不动', () => {
    expect(plainName(ODD)).toBe(PLAIN)
    expect(plainName('\u061c\u200e\u200fa\u202a\u202b\u202c\u202db\u2066\u2067\u2068\u2069c.txt')).toBe('abc.txt')
    expect(plainName('全家👨\u200d👩\u200d👧 1.png')).toBe('全家👨\u200d👩\u200d👧 1.png')
  })

  it('消息里的文件、会话列表的摘要、要发送的本机文件都去掉', () => {
    const content = { file: { id: 7, name: ODD, size: 9 } }
    expect(messageFile('file', content)?.name).toBe(PLAIN)
    expect(messageSummary({ kind: 'file', content })).toBe(`[文件] ${PLAIN}`)
    expect(blobSource(new Blob(['x']), ODD).name).toBe(PLAIN)
  })
})
