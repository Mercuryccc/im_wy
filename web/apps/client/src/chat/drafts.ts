/** 没发出去的草稿：按会话各存各的，换会话、去别的页面、临时不能发言，回来还在。只放内存，退出登录就清空。 */

export interface Draft {
  text: string
  mentions: number[]
  mentionAll: boolean
  mentionAi: boolean
}

const drafts = new Map<number, Draft>()
let login = 0

/** 取这个会话的草稿；save 存回去，没有文字的删掉。退出登录后才存的不算，免得留给下一个账号。 */
export function useDraft(convId: number): { draft: Draft | undefined; save: (draft: Draft) => void } {
  const mine = login
  return {
    draft: drafts.get(convId),
    save(draft) {
      if (mine !== login) return
      if (draft.text.trim()) drafts.set(convId, draft)
      else drafts.delete(convId)
    },
  }
}

export function clearDrafts(): void {
  drafts.clear()
  login += 1
}
