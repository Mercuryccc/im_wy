/**
 * 头像取色：按姓名哈希从规范色板（--av-1…--av-10）取色，同一个人在所有界面同色。
 * 人（圆形）和群、应用（圆角方块）都用这一条规则；有头像图片时不用色块。
 */
const PALETTE_SIZE = 10

export function avatarColorVar(name: string): string {
  let hash = 0
  for (const ch of name) hash = (hash * 31 + ch.codePointAt(0)!) >>> 0
  return `var(--av-${(hash % PALETTE_SIZE) + 1})`
}

/** 没有头像图片时显示的字：取姓名的第一个字。 */
export function avatarInitial(name: string): string {
  return name.slice(0, 1)
}
