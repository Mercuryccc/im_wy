/**
 * 隐藏到托盘后的心跳兜底（「托盘常驻、通知与开机自启」）：WebView 隐藏后页面里的定时器会被节流，
 * Rust 每 25 秒向页面派发一次 im-keepalive 事件（tray.rs 的 start_keepalive），这里让 @im/core 补发到期的心跳、
 * 执行到期的重连，托盘常驻过夜也不断线。
 */
import { im } from '../client'

export function installKeepalive(): void {
  window.addEventListener('im-keepalive', () => im.keepalive())
}
