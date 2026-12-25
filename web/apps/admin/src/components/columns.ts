/** 柱图（ColumnChart）的数据和刻度。 */
export interface Column {
  key: string
  n: number
  /** 横轴上写什么，空的不写。 */
  tick: string
  /** 鼠标停上去、键盘选到时的完整说明。 */
  say: string
}

/** 纵轴的刻度：0 到最高一格，分四格，每格是 1、2、5 乘 10 的几次方。 */
export function ticks(max: number): number[] {
  let step = 1
  for (let i = 0; step * 4 < max; i++) step = [2, 5, 10][i % 3]! * 10 ** Math.floor(i / 3)
  return [0, 1, 2, 3, 4].map((k) => k * step)
}
