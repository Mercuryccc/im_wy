// 密码要求（auth.md「密码规则」）：把当前策略变成一条条要求，注册和改密时逐条标出满足没有。
import type { AuthPasswordPolicy } from '@im/protocol'

/** 取不到策略时先按默认规则显示，提交时以服务端校验为准。 */
export const DEFAULT_PASSWORD_POLICY: AuthPasswordPolicy = { min_length: 8, rules: ['upper_lower', 'digit', 'not_username'] }

export interface PasswordRule {
  text: string
  ok: boolean
}

export function passwordRules(policy: AuthPasswordPolicy, password: string, username: string): PasswordRule[] {
  const upper = /[A-Z]/.test(password)
  const lower = /[a-z]/.test(password)
  const digit = /[0-9]/.test(password)
  const classes = [upper, lower, digit, /[^A-Za-z0-9]/.test(password)].filter(Boolean).length
  const rules: PasswordRule[] = [{ text: `${policy.min_length} 位以上`, ok: [...password].length >= policy.min_length }]
  if (policy.rules.includes('upper_lower')) rules.push({ text: '含大小写字母', ok: upper && lower })
  if (policy.rules.includes('digit')) rules.push({ text: '含数字', ok: digit })
  if (policy.rules.includes('char_classes')) {
    const need = policy.min_char_classes ?? 2
    rules.push({ text: `大写、小写、数字、符号至少 ${need} 类`, ok: classes >= need })
  }
  if (policy.rules.includes('not_username')) {
    rules.push({ text: '不能与工号相同', ok: password !== '' && username !== '' && password.toLowerCase() !== username.toLowerCase() })
  }
  return rules
}
