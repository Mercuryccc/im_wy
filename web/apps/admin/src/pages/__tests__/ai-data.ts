/** AI 后台页面测试用的示例数据。 */
import type { AIModelRef, AIProvider, AIRoute, AISensitiveWords, AISettings } from '@im/protocol'
import { on } from './fake-client'

export const provider = (over: Partial<AIProvider> = {}): AIProvider => ({
  id: 1, name: '单位大模型平台', kind: 'intranet', base_url: 'https://llm.example/v1', api_key_set: true, api_key_masked: '••••3f9a', models: ['qwen-72b', 'qwen-32b'],
  max_concurrency: 32, timeout_s: 30, use_proxy: false, enabled: true, status: 'ok', updated_at: '2026-12-20T02:00:00Z', ...over,
})
/** 别人刚保存过：更新时间变了。 */
export const LATER = '2026-12-20T03:00:00Z'
export const publicProvider = (over: Partial<AIProvider> = {}): AIProvider =>
  provider({ id: 3, name: 'DeepSeek', kind: 'public', base_url: 'https://public.example/v1', models: ['deepseek-chat'], max_concurrency: 8, use_proxy: true, status: 'public_off', ...over })

export const model = (name: string, over: Partial<AIModelRef> = {}): AIModelRef => ({ provider_id: 1, model: name, provider_name: '单位大模型平台', provider_kind: 'intranet', model_id: `1:${name}`, ...over })
export const publicModel = model('deepseek-chat', { provider_id: 3, provider_name: 'DeepSeek', provider_kind: 'public', model_id: '3:deepseek-chat' })
export const route = (feature: string, over: Partial<AIRoute> = {}): AIRoute => ({
  feature, primary: model('qwen-72b'), fallback: model('qwen-32b'), selectable_models: [], allow_public: false, public_scope: 'depts', public_depts: [], updated_at: '2026-12-20T02:00:00Z', ...over,
})
/** 接口返回的是 null，生成的类型写成了 undefined。 */
export const nil = null as unknown as undefined
export const FOUR = ['chat', 'summary', 'writing', 'kb']

export const settings = (over: Partial<AISettings> = {}): AISettings => ({
  daily_token_limit: 200000, on_overload: 'queue', context_rounds: 20, proxy_url: '', public: { enabled: false, approval_no: '', changed_by: nil, changed_at: nil },
  redaction_rules: [{ kind: 'phone', name: '手机号', placeholder: '[手机号1]' }, { kind: 'email', name: '邮箱', placeholder: '[邮箱1]' }], ...over,
})
export const words = (over: Partial<AISensitiveWords> = {}): AISensitiveWords => ({ builtin: [], custom: ['演练代号', '内部编号'], updated_at: '2026-12-20T02:00:00Z', updated_by: { id: 9, display_name: '王强' }, ...over })
/** “公网大模型”卡片打开页面就取的两个接口。 */
export function onPublic(): void {
  on('GET /admin/ai/settings', () => settings())
  on('GET /admin/ai/sensitive-words', () => words())
}
