/** 工作台页头和问候语的文字（原型 Workbench）。 */

export function greeting(now: Date): string {
  const h = now.getHours()
  return h < 12 ? '上午好' : h < 18 ? '下午好' : '晚上好'
}

/** 2026 年 12 月 15 日 周二 */
export function todayText(now: Date): string {
  return `${now.getFullYear()} 年 ${now.getMonth() + 1} 月 ${now.getDate()} 日 周${'日一二三四五六'[now.getDay()]}`
}
