/**
 * 改变文字显示方向的控制符：看不见，但能让文件名的后半段倒着显示，扩展名看起来是另一种。
 * 和服务端的文件名规则一致（files.md）；U+200D 不算，表情要用。
 */
const DIRECTION = /[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/gu

/** 去掉方向控制符的文件名：显示、另存为、发送前用。以前存下的文件名里可能还有。 */
export function plainName(name: string): string {
  return name.replace(DIRECTION, '')
}
