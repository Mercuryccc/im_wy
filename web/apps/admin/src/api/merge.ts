/**
 * 不让旧数据盖掉别人刚做的修改。接口没有版本号，凡是“打开、改、整份保存”的内容（名单、资料、设置）都照这个做：
 * 1. 打开编辑时先取最新的，记作 base，表单从它来；
 * 2. 点保存时再取一次（latest），和表单（mine）一起交给 merge 逐项比；
 * 3. 两边改了同一项（clash 不空）：不提交，表单换成 next，用 changedByOthers 写明哪几项换成了最新的、其他修改还在；
 * 4. 没有冲突：只提交 patch；接口只收整份内容的，提交 next。
 * 名单要按人合并时，先变成“人 → 设置”的对象再比。
 * 取最新的和提交之间还有很短的空隙，要彻底堵住得给接口加版本号。
 */
export interface Merged<T> {
  /** 只有自己改过的项留着，其余（包括两边都改了的）用最新的。 */
  next: T
  /** 自己改过、和最新的不一样的项；没有要提交的是 undefined。 */
  patch?: Partial<T>
  /** 两边都改了、改得不一样的项。 */
  clash: Array<keyof T>
}

export const same = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b)

export function merge<T extends object>(base: T, mine: T, latest: T): Merged<T> {
  const next = { ...latest }
  const patch: Partial<T> = {}
  const clash: Array<keyof T> = []
  for (const k of new Set([base, mine, latest].flatMap((o) => Object.keys(o) as Array<keyof T>))) {
    if (same(mine[k], base[k]) || same(mine[k], latest[k])) continue
    if (!same(latest[k], base[k])) clash.push(k)
    else {
      patch[k] = mine[k]
      if (k in mine) next[k] = mine[k]
      else delete next[k]
    }
  }
  return { next, patch: Object.keys(patch).length ? patch : undefined, clash }
}

/** 没有提交时的说明：哪几项换成了最新的（自己在这几项的修改没有了），其他修改还在不在。label 给出每一项在页面上的名称。 */
export function changedByOthers<T>(what: string, { patch, clash }: Pick<Merged<T>, 'patch' | 'clash'>, label: (k: keyof T) => string): string {
  if (!clash.length) return `${what}刚被别人改过，已换成最新的${patch ? '，你的修改都还在，请核对后再保存' : '，请核对'}`
  const names = [...new Set(clash.map(label))]
  const lost = `“${names.join('”“')}”已换成最新的，你在${names.length > 1 ? '这几项' : '这一项'}的修改没有保留`
  return `${what}刚被别人改过：${lost}${patch ? '；其他修改还在，请核对后再保存' : '，请核对后重新修改'}`
}
