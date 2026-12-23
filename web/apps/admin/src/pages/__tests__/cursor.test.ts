import { ApiError } from '@im/core'
import { beforeEach, describe, expect, it } from 'vitest'
import { defineComponent, h } from 'vue'
import { CursorPagination, useCursorPages, type CursorPage } from '../../components/common'
import { dayTime } from '../../format'
import { byText, click, open, pageText, reset, settle, shows } from './fake'

type Row = { id: number }
/** 5 条数据，每页 2 条，游标就是下一条的位置；fail 不为空时报错。 */
const asked: Array<string | undefined> = []
let fail = ''
let hold: Promise<void> | undefined
async function fetch(cursor?: string): Promise<CursorPage<Row>> {
  asked.push(cursor)
  const wait = hold
  if (fail) throw new ApiError(500, 'internal', fail)
  await wait
  const at = Number(cursor ?? 0)
  return { items: [1, 2, 3, 4, 5].slice(at, at + 2).map((id) => ({ id })), next_cursor: at + 2 < 5 ? String(at + 2) : undefined }
}
let list: ReturnType<typeof useCursorPages<Row>>
const Page = defineComponent(() => {
  list = useCursorPages<Row>(fetch)
  void list.first()
  return () => h('div', [
    `现在是${list.rows.value.map((r) => r.id).join('、')}。`,
    h(CursorPagination, { page: list.page.value, hasNext: list.hasNext.value, loading: list.loading.value, failed: list.failed.value, onPrev: list.prev, onNext: list.next }, () => '说明'),
  ])
})
const off = (text: string): boolean => (byText('button', text) as HTMLButtonElement).disabled

describe('游标翻页', () => {
  beforeEach(() => {
    reset()
    asked.length = 0
    fail = ''
    hold = undefined
  })

  it('往后翻带上一页给的游标；上一页和再往后翻用取过的，不重新请求', async () => {
    await open(Page)
    expect(pageText()).toContain('现在是1、2。说明第 1 页')
    expect([off('上一页'), off('下一页')]).toEqual([true, false])
    await click('button', '下一页')
    await click('button', '下一页')
    expect(pageText()).toContain('现在是5。说明第 3 页，没有更多了')
    expect(off('下一页')).toBe(true)
    await click('button', '上一页')
    await click('button', '上一页')
    expect(pageText()).toContain('现在是1、2。')
    await click('button', '下一页')
    expect(pageText()).toContain('现在是3、4。')
    expect(asked).toEqual([undefined, '2', '4'])
  })

  it('下一页没有取到：留在原来的一页，可以再点一次', async () => {
    await open(Page)
    fail = '服务器出错了'
    await click('button', '下一页')
    await shows('服务器出错了')
    expect(pageText()).toContain('现在是1、2。说明第 1 页')
    fail = ''
    await click('button', '下一页')
    expect(pageText()).toContain('现在是3、4。')
    expect(asked).toEqual([undefined, '2', '2'])
  })

  it('重新查询从第一页开始；途中重新查询的，先发出去的结果不要；第一页没取到时不能翻页', async () => {
    await open(Page)
    let go = (): void => undefined
    hold = new Promise((r) => (go = r))
    await click('button', '下一页')
    expect([off('上一页'), off('下一页')]).toEqual([true, true])
    hold = undefined
    await list.first()
    go()
    await settle()
    expect(pageText()).toContain('现在是1、2。说明第 1 页')
    expect(list.loading.value).toBe(false)
    fail = '服务器出错了'
    await list.first()
    await settle()
    expect(pageText()).toContain('现在是。说明')
    expect(() => byText('button', '下一页')).toThrow()
  })

  it('日志里的时间：不写今天、昨天，不是今年的带年份', () => {
    const now = new Date(2026, 11, 15, 12)
    expect(dayTime(new Date(2026, 11, 15, 10, 52).toISOString(), now)).toBe('12-15 10:52')
    expect(dayTime(new Date(2025, 11, 31, 9, 5).toISOString(), now)).toBe('2025-12-31 09:05')
  })
})
