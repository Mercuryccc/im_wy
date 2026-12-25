/**
 * 原型用的线性图标：24 栅格、描边 1.6（个别 1.75 / 2）、圆角端点；路径逐个取自原型标记。
 * 不引入图标库：浏览器端与桌面端共用这一份，离线可用。
 */
export interface IconDef {
  /** <svg> 内部的标记（path、circle、rect…）。 */
  body: string
  /** 描边宽度，默认 1.6。 */
  sw?: number
  /** 实心图标（不描边）。 */
  fill?: boolean
}

export const ICONS = {
  // ---- 导航 ----
  chat: { body: '<path d="M4 5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5v9a1.5 1.5 0 0 1-1.5 1.5H9l-5 4z"/>' },
  contacts: { body: '<circle cx="9" cy="8" r="3.5"/><path d="M3 20c0-3.3 2.7-6 6-6s6 2.7 6 6M16 4.5a3.5 3.5 0 0 1 0 7M21 20c0-2.6-1.6-4.8-4-5.6"/>' },
  workbench: { body: '<rect x="4" y="4" width="7" height="7" rx="1.5"/><rect x="13" y="4" width="7" height="7" rx="1.5"/><rect x="4" y="13" width="7" height="7" rx="1.5"/><rect x="13" y="13" width="7" height="7" rx="1.5"/>' },
  files: { body: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>' },
  spark: { body: '<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8zM19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z"/>' },
  sliders: { body: '<path d="M4 6h10M18 6h2M4 12h4M12 12h8M4 18h12"/><circle cx="16" cy="6" r="2"/><circle cx="10" cy="12" r="2"/><circle cx="18" cy="18" r="2"/>' },
  // ---- AI 写作（原型 AIWriting） ----
  'write-rewrite': { body: '<path d="M4 20h4L19 9l-4-4L4 16zM13.5 6.5l4 4"/>' },
  'write-polish': { body: '<path d="M4 20L15 9M13 7l2-2 4 4-2 2M17 3v2M21 7h-2M19.5 4.5l-1 1"/>' },
  'write-shorten': { body: '<path d="M4 7h16M4 12h10M4 17h6"/>' },
  'write-expand': { body: '<path d="M4 6h16M4 10h16M4 14h16M4 18h10"/>' },
  'write-translate': { body: '<path d="M4 6h9M8.5 4v2M6 6c.6 3.5 3 6 6 7.5M11 6c-.6 3.5-3 6-6 7.5M13 20l3.5-8 3.5 8M14.2 17.5h4.6"/>' },
  'write-reply': { body: '<path d="M4 5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5v9a1.5 1.5 0 0 1-1.5 1.5H9l-5 4zM8.5 9h7M8.5 12h4"/>' },
  // ---- 操作 ----
  search: { body: '<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4-4"/>' },
  plus: { body: '<path d="M12 5v14M5 12h14"/>', sw: 1.75 },
  minus: { body: '<path d="M5 12h14"/>', sw: 1.75 },
  'arrow-left': { body: '<path d="M19 12H5M11 6l-6 6 6 6"/>' },
  close: { body: '<path d="M6 6l12 12M18 6L6 18"/>', sw: 1.75 },
  more: { body: '<circle cx="5.5" cy="12" r="1.5"/><circle cx="12" cy="12" r="1.5"/><circle cx="18.5" cy="12" r="1.5"/>', fill: true },
  'chevron-right': { body: '<path d="M9 6l6 6-6 6"/>', sw: 1.75 },
  'chevron-down': { body: '<path d="M6 9l6 6 6-6"/>', sw: 1.75 },
  check: { body: '<path d="M5 12.5l4 4 10-11"/>', sw: 2 },
  'check-read': { body: '<path d="M2.5 12.5l4 4 8-9M11.5 15.5l1 1 8-9"/>', sw: 2 },
  'x-circle': { body: '<circle cx="12" cy="12" r="9"/><path d="M8.5 8.5l7 7M15.5 8.5l-7 7"/>', sw: 2 },
  'check-circle': { body: '<circle cx="12" cy="12" r="9"/><path d="M8 12.5l2.5 2.5 5-5.5"/>', sw: 2 },
  logout: { body: '<path d="M14 4.5h3.5A1.5 1.5 0 0 1 19 6v12a1.5 1.5 0 0 1-1.5 1.5H14M10 8l-4 4 4 4M6 12h9"/>', sw: 1.75 },
  power: { body: '<path d="M12 4v7M7.5 6.5a7 7 0 1 0 9 0"/>', sw: 1.75 },
  refresh: { body: '<path d="M20 12a8 8 0 1 1-2.3-5.6M20 4v5h-5"/>' },
  // ---- 会话与消息 ----
  pin: { body: '<path d="M9 3h6l-.9 5.6L17.5 12v1.8h-4.6V21h-1.8v-7.2H6.5V12l3.4-3.4z"/>', fill: true },
  mute: { body: '<path d="M6.5 16.5V11a5.5 5.5 0 0 1 9.4-3.9M17.5 11v5.5l1.5 1.5H8M10 20.5h4M4 4l16 16"/>', sw: 1.75 },
  transfer: { body: '<path d="M4 8h14M14.5 4.5L18 8l-3.5 3.5M20 16H6M9.5 12.5L6 16l3.5 3.5"/>', sw: 1.75 },
  'send-file': { body: '<path d="M4 11.5L20 4l-6.5 16-2.6-6.9z"/><path d="M10.9 13.1L20 4"/>' },
  emoji: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M8.5 14.5c1 1.2 2.1 1.8 3.5 1.8s2.5-.6 3.5-1.8M9 9.5h.01M15 9.5h.01"/>' },
  file: { body: '<path d="M6 3.5h8l4.5 4.5v12.5H6zM14 3.5V8h4.5"/>' },
  screenshot: { body: '<path d="M7 3v14h14M3 7h14v14"/>' },
  history: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/>' },
  'notice-horn': { body: '<path d="M4 9.5h3l7-4.5v14l-7-4.5H4zM17.5 9a4 4 0 0 1 0 6"/>' },
  quote: { body: '<path d="M9 6.5h11M4 12h11M4 17.5h11"/>' },
  copy: { body: '<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>' },
  undo: { body: '<path d="M9 7L4 12l5 5M4 12h10a6 6 0 0 1 0 12"/>' },
  reply: { body: '<path d="M10 8L5 12l5 4M5 12h9a5 5 0 0 1 5 5v1"/>' },
  forward: { body: '<path d="M14 8l5 4-5 4M19 12h-9a5 5 0 0 0-5 5v1"/>' },
  'multi-select': { body: '<rect x="4" y="4" width="16" height="16" rx="3"/><path d="M8.5 12l2.5 2.5 4.5-5"/>' },
  folder: { body: '<path d="M3.5 7a2 2 0 0 1 2-2h3.6l2 2h7.4a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/>' },
  store: { body: '<path d="M3.5 7a2 2 0 0 1 2-2h3.6l2 2h7.4a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2zM12 10.5v5M9.5 13h5"/>' },
  recall: { body: '<path d="M9 14L4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3"/>' },
  remind: { body: '<path d="M6.5 16.5V11a5.5 5.5 0 0 1 11 0v5.5l1.5 1.5H5zM10 20.5h4"/>', sw: 1.75 },
  // ---- 文件库（原型 Files） ----
  share: { body: '<circle cx="17" cy="6" r="2.5"/><circle cx="7" cy="12" r="2.5"/><circle cx="17" cy="18" r="2.5"/><path d="M9.2 10.8l5.6-3.4M9.2 13.2l5.6 3.4"/>' },
  'list-ul': { body: '<path d="M9 6h11M9 12h11M9 18h11M4.5 6h.01M4.5 12h.01M4.5 18h.01"/>', sw: 2 },
  'list-ol': { body: '<path d="M10 6h10M10 12h10M10 18h10M4 5l1.5-1v5M3.5 14.5c.4-.6 1-.9 1.6-.9.8 0 1.4.5 1.4 1.2 0 1.2-3 2.2-3 3.7h3"/>', sw: 1.75 },
  clip: { body: '<path d="M20 11.5l-7.8 7.8a5 5 0 0 1-7.1-7.1l8.5-8.5a3.3 3.3 0 0 1 4.7 4.7l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8"/>', sw: 1.75 },
  direct: { body: '<rect x="3" y="3.5" width="7.5" height="6" rx="1.2"/><rect x="13.5" y="14.5" width="7.5" height="6" rx="1.2"/><path d="M6.75 9.5V12h10.5v2.5"/>' },
  link: { body: '<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>', sw: 1.75 },
  upload: { body: '<path d="M12 16V4M7 9l5-5 5 5M5 20h14"/>', sw: 1.75 },
  archive: { body: '<rect x="3.5" y="4" width="17" height="5" rx="1.5"/><path d="M5 9v9.5A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5V9M10 13h4"/>' },
  // ---- 群与成员 ----
  'add-member': { body: '<circle cx="10" cy="8" r="3.5"/><path d="M3.5 20c0-3.6 2.9-6.5 6.5-6.5 1.5 0 2.9.5 4 1.4M18.5 14v6M15.5 17h6"/>', sw: 1.75 },
  crown: { body: '<path d="M4 8l4 4 4-6 4 6 4-4-1.5 10h-13z"/>', sw: 1.75 },
  leave: { body: '<path d="M14 4.5h4A1.5 1.5 0 0 1 19.5 6v12a1.5 1.5 0 0 1-1.5 1.5h-4M10 16l-4-4 4-4M6 12h9"/>', sw: 1.75 },
  trash: { body: '<path d="M4.5 7h15M9.5 7V4.5h5V7M6.5 7l1 12.5h9l1-12.5M10 11v5M14 11v5"/>', sw: 1.75 },
  desktop: { body: '<rect x="3" y="4" width="18" height="12" rx="1.5"/><path d="M8 20h8M12 16v4"/>' },
  phone: { body: '<rect x="7" y="3" width="10" height="18" rx="2"/><path d="M11 18h2"/>' },
  globe: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M3.5 12h17M12 3.5c2.5 2.5 2.5 14.5 0 17M12 3.5c-2.5 2.5-2.5 14.5 0 17"/>' },
  // ---- 状态与提示 ----
  info: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M12 11v5M12 8h.01"/>' },
  shield: { body: '<path d="M12 3.5l7 2.8v5.2c0 4.2-2.9 7.7-7 9-4.1-1.3-7-4.8-7-9V6.3z"/>', sw: 1.75 },
  'shield-check': { body: '<path d="M12 3.5l7 2.8v5.2c0 4.2-2.9 7.7-7 9-4.1-1.3-7-4.8-7-9V6.3z"/><path d="M9.5 12l1.8 1.8 3.4-3.6"/>' },
  server: { body: '<rect x="4" y="4" width="16" height="7" rx="1.5"/><rect x="4" y="13" width="16" height="7" rx="1.5"/><path d="M8 7.5h.01M8 16.5h.01"/>' },
  clock: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/>', sw: 1.75 },
  lock: { body: '<rect x="5" y="10.5" width="14" height="10" rx="2"/><path d="M8.5 10.5V8a3.5 3.5 0 0 1 7 0v2.5"/>' },
  moon: { body: '<path d="M19.5 14.6A7.5 7.5 0 0 1 9.4 4.5a7.5 7.5 0 1 0 10.1 10.1z"/>', sw: 1.75 },
  // 托盘菜单（原型「Windows 桌面端：托盘与消息提醒」）：打开主界面、关闭免打扰、设置
  window: { body: '<rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><path d="M3.5 9h17"/>', sw: 1.75 },
  'moon-off': { body: '<path d="M19.5 14.6A7.5 7.5 0 0 1 9.4 4.5a7.5 7.5 0 1 0 10.1 10.1z"/><path d="M4 4l16 16"/>', sw: 1.75 },
  settings: { body: '<circle cx="12" cy="12" r="3"/><path d="M12 2.8v2.4M12 18.8v2.4M2.8 12h2.4M18.8 12h2.4M5.5 5.5l1.7 1.7M16.8 16.8l1.7 1.7M5.5 18.5l1.7-1.7M16.8 7.2l1.7-1.7"/>', sw: 1.75 },
  sun: { body: '<circle cx="12" cy="12" r="4"/><path d="M12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4"/>', sw: 1.75 },
  // ---- 个人设置 ----
  user: { body: '<circle cx="12" cy="8.5" r="3.75"/><path d="M4.5 20c.9-3.6 3.9-5.75 7.5-5.75S18.6 16.4 19.5 20"/>' },
  devices: { body: '<rect x="2.5" y="5" width="13" height="9.5" rx="1.5"/><path d="M8 20h8M12 16v4"/><rect x="16.5" y="8.5" width="5" height="11" rx="1.2"/>' },
  appearance: { body: '<circle cx="12" cy="12" r="8.5"/><path d="M12 3.5a8.5 8.5 0 0 1 0 17z" fill="currentColor" stroke="none"/>' },
  bell: { body: '<path d="M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 2h-15z"/><path d="M10 20.5a2 2 0 0 0 4 0"/>' },
  keyboard: { body: '<rect x="2.5" y="6" width="19" height="12" rx="2"/><path d="M6.5 10h.01M10 10h.01M13.5 10h.01M17 10h.01M8 14h8"/>' },
  database: { body: '<ellipse cx="12" cy="6.5" rx="7.5" ry="3"/><path d="M4.5 6.5v11c0 1.7 3.4 3 7.5 3s7.5-1.3 7.5-3v-11M4.5 12c0 1.7 3.4 3 7.5 3s7.5-1.3 7.5-3"/>' },
  camera: { body: '<path d="M4 8.5A1.5 1.5 0 0 1 5.5 7h2l1.5-2h6l1.5 2h2A1.5 1.5 0 0 1 20 8.5v9a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 17.5z"/><circle cx="12" cy="12.5" r="3.25"/>', sw: 1.75 },
  collapse: { body: '<rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><path d="M14.5 4.5v15M17 9.5l-1.2 2.5 1.2 2.5"/>' },
  // ---- 文件传输（原型 FileTransfer） ----
  download: { body: '<path d="M12 4v11M7 10l5 5 5-5M5 20h14"/>', sw: 1.75 },
  // ---- 截图（原型 Screenshot） ----
  send: { body: '<path d="M4 12l16-8-6 16-2.5-6.5z"/>', sw: 1.75 },
  cancel: { body: '<path d="M7 7l10 10M17 7L7 17"/>', sw: 1.75 },
  // ---- 截图标注（原型 Screenshot 的工具条：18px、描边 2） ----
  'mark-rect': { body: '<rect x="4" y="6" width="16" height="12" rx="1"/>', sw: 2 },
  'mark-arrow': { body: '<path d="M5 19L19 5M10 5h9v9"/>', sw: 2 },
  'mark-text': { body: '<path d="M5 6V4h14v2M12 4v16M9 20h6"/>', sw: 2 },
  'mark-mosaic': {
    body: '<rect x="4" y="4" width="5" height="5"/><rect x="14" y="4" width="5" height="5" opacity=".5"/><rect x="9" y="9" width="5" height="5" opacity=".5"/><rect x="4" y="14" width="5" height="5" opacity=".5"/><rect x="14" y="14" width="5" height="5"/>',
    fill: true,
  },
  'mark-undo': { body: '<path d="M9 14L4 9l5-5M4 9h10a6 6 0 0 1 0 12h-3"/>', sw: 2 },
  eye: { body: '<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="3"/>', sw: 1.75 },
  'eye-off': { body: '<path d="M10.2 5.7c.6-.1 1.2-.2 1.8-.2 6 0 9.5 6.5 9.5 6.5s-1 1.8-2.8 3.5M6 7.6C3.7 9.4 2.5 12 2.5 12S6 18.5 12 18.5c1.7 0 3.2-.5 4.5-1.2M9.9 9.9a3 3 0 0 0 4.2 4.2M4 4l16 16"/>', sw: 1.75 },
  /** 停止生成。 */
  stop: { body: '<rect x="7" y="7" width="10" height="10" rx="2"/>' },
  /** 知识库问答。 */
  book: { body: '<path d="M12 6.5C10.2 5.2 7.7 4.5 4.5 4.5v13c3.2 0 5.7.7 7.5 2 1.8-1.3 4.3-2 7.5-2v-13c-3.2 0-5.7.7-7.5 2zM12 6.5v13"/>' },
  pause: { body: '<path d="M9 6.5v11M15 6.5v11"/>', sw: 1.75 },
  play: { body: '<path d="M8.5 6v12l9.5-6z"/>', sw: 1.75 },
  warn: { body: '<path d="M12 4.5l8.5 15h-17z"/><path d="M12 10.5v4M12 17h.01"/>', sw: 1.75 },
  image: { body: '<rect x="3.5" y="4.5" width="17" height="15" rx="2.5"/><circle cx="9" cy="10" r="1.75"/><path d="M20.5 15.5l-4.5-4.5-8.5 8.5"/>' },
  'zoom-in': { body: '<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4-4M11 8.5v5M8.5 11h5"/>' },
  'zoom-out': { body: '<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4-4M8.5 11h5"/>' },
  'chevron-left': { body: '<path d="M15 6l-6 6 6 6"/>', sw: 1.75 },
} satisfies Record<string, IconDef>

export type IconName = keyof typeof ICONS
