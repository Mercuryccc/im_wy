/**
 * 密码规则 → 一句话说明（auth.md 的 password policy）。登录页和个人设置共用。
 */
export interface PasswordPolicyLike {
  min_length: number
  rules: string[]
  min_char_classes?: number
}

const DEFAULT_TEXT = '8 位以上，含大小写字母和数字'

export function policyText(policy: PasswordPolicyLike | undefined): string {
  if (!policy) return DEFAULT_TEXT
  const parts: string[] = [`${policy.min_length} 位以上`]
  if (policy.rules.includes('upper_lower')) parts.push('含大小写字母')
  if (policy.rules.includes('digit')) parts.push('含数字')
  if (policy.rules.includes('char_classes')) parts.push(`含 ${policy.min_char_classes ?? 2} 类字符（大写、小写、数字、符号）`)
  if (policy.rules.includes('not_username')) parts.push('不能与工号相同')
  return parts.join('，')
}
