/** 恢复说明是服务端固定写好的 Markdown，只用到标题、段落、编号列表和行内代码，按这几样拆开显示，不生成 HTML。 */
export interface Part {
  code: boolean
  text: string
}
export interface Block {
  kind: 'h' | 'p' | 'li'
  parts: Part[]
}

export function parseGuide(text: string): Block[] {
  return text.split('\n').map((s) => s.trim()).filter(Boolean).map((line) => {
    const [, mark = '', rest = ''] = /^(#+ |\d+\. )?(.*)$/.exec(line)!
    const parts = rest.split('`').map((t, i) => ({ code: i % 2 === 1, text: t })).filter((p) => p.text)
    return { kind: mark.startsWith('#') ? 'h' : mark ? 'li' : 'p', parts }
  })
}
