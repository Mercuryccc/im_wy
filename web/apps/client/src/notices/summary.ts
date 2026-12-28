/** 摘要是正文的前 100 字，没写完的加省略号。 */
export function summaryText(summary: string): string {
  return [...summary].length >= 100 ? `${summary}……` : summary
}
