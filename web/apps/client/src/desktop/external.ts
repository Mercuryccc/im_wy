/**
 * 打开外部网址的公用函数：浏览器端开新标签页，桌面端用系统默认浏览器（Rust 的 open_external）。
 * 桌面端的窗口不接受新窗口请求，window.open 和 target=_blank 在那里都没有反应。
 * 桌面端的地址由 Rust 再校验一次（只收 http、https）；打不开时抛出错误，由调用方说明。
 */
import { invoke, isDesktop } from './bridge'

export async function openExternal(url: string): Promise<void> {
  if (isDesktop()) await invoke('open_external', { url })
  else window.open(url, '_blank', 'noopener,noreferrer')
}
