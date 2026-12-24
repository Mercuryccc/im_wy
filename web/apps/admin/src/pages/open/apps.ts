/** 应用的权限范围、机器人的消息格式在页面上怎么写。 */
import type { OpenApp } from '@im/protocol'

/** tag 是列表里的短名称，label 是详情里的说明。 */
export const SCOPES = [
  { key: 'msg:send', tag: '发消息', label: '发消息（通知和卡片消息）' },
  { key: 'contact:read', tag: '读通讯录', label: '读取通讯录（仅姓名、部门、工号）' },
  { key: 'file:upload', tag: '传文件', label: '上传文件' },
  { key: 'sso:login', tag: '单点登录', label: '单点登录（OIDC / CAS）' },
] as const

export const tagsOf = (app: OpenApp): string[] => SCOPES.filter((s) => app.scopes.includes(s.key)).map((s) => s.tag)
export const ROBOT_FORMATS: Record<string, string> = { native: '本系统格式', wecom: '企业微信格式', dingtalk: '钉钉格式' }
export const isOn = (app: { status: string }): boolean => app.status === 'active'
