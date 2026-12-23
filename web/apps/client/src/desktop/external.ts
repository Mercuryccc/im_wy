/** 桌面端用系统默认浏览器打开网址；桌面端自己的窗口不接受新窗口请求，window.open 在这里没有反应。 */
import { invoke } from './bridge'

export function openExternal(url: string): Promise<void> {
  return invoke('open_external', { url })
}
