/** 文件库的翻页列表：每页条数，以及刷新时保留已经翻到的条数。 */

export const PAGE = 50
/** 服务端单页上限。 */
export const MAX_PAGE = 200

/**
 * 从第一页起取，取够 want() 条或没有更多为止；一页装不下时用 cursor 接着取。
 * 每取完一页重新问一次 want：取的途中又翻了一页的，也要取到那里。
 * 全部取完才返回，中途失败照样抛出，调用方可以留着原来的内容；live 返回 false（已经换了位置）时作废，返回 undefined。
 */
export async function takePages<R extends { items: unknown[]; next_cursor?: string }>(
  want: () => number,
  fetch: (limit: number, cursor: string | undefined) => Promise<R>,
  idOf: (item: R['items'][number]) => number,
  live: () => boolean,
): Promise<R | undefined> {
  const found = new Map<number, R['items'][number]>() // 两页之间列表变了，同一项可能出现两次
  let cursor: string | undefined
  for (let asked = 0; ; ) {
    const limit = Math.min(MAX_PAGE, Math.max(PAGE, want() - asked))
    const res = await fetch(limit, cursor)
    if (!live()) return undefined
    for (const item of res.items) if (!found.has(idOf(item))) found.set(idOf(item), item)
    asked += limit
    cursor = res.next_cursor || undefined
    if (asked >= want() || !cursor) return { ...res, items: [...found.values()] }
  }
}
