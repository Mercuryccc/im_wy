/**
 * 打开外部网址的公用函数：浏览器端开新标签页，桌面端用系统默认浏览器（Rust 的 open_external）。
 * 桌面端的窗口不接受新窗口请求，window.open 和 target=_blank 在那里都没有反应。
 * 桌面端的地址由 Rust 再校验一次（只收 http、https）；打不开时抛出错误，由调用方说明。
 */
import { im } from '../client'
import { toast } from '../im/notify'
import { invoke, isDesktop } from './bridge'

export async function openExternal(url: string): Promise<void> {
  if (isDesktop()) await invoke('open_external', { url })
  else window.open(url, '_blank', 'noopener,noreferrer')
}

/** 本服务器上的地址（如 /admin/）换成完整地址；已经是完整地址的不变。桌面端页面的来源不是服务器，不能直接用。 */
export function serverUrl(path: string): string {
  return new URL(im.rest.resolveUrl(path), location.href).href
}

/**
 * 外部链接（<a target="_blank">）的点击，click 和 auxclick（中键）都要接上；回车触发的是 click。
 * 浏览器端什么都不做，交给浏览器；桌面端不论有没有按着 Ctrl、Shift，都用系统默认浏览器打开。
 */
export function onExternalClick(e: MouseEvent, href: string): void {
  if (!isDesktop() || e.button > 1) return
  e.preventDefault()
  // 提示里不带地址
  void (async () => openExternal(serverUrl(href)))().catch(() => toast('没能打开系统的默认浏览器，请再试一次', 'bad', 6000))
}
