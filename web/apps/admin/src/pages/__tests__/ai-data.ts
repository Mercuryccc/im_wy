/** AI 后台页面测试用的示例数据。 */
import type { AIProvider } from '@im/protocol'

export const provider = (over: Partial<AIProvider> = {}): AIProvider => ({
  id: 1, name: '单位大模型平台', kind: 'intranet', base_url: 'https://llm.example/v1', api_key_set: true, api_key_masked: '••••3f9a', models: ['qwen-72b', 'qwen-32b'],
  max_concurrency: 32, timeout_s: 30, use_proxy: false, enabled: true, status: 'ok', updated_at: '2026-12-20T02:00:00Z', ...over,
})
/** 别人刚保存过：更新时间变了。 */
export const LATER = '2026-12-20T03:00:00Z'
export const publicProvider = (over: Partial<AIProvider> = {}): AIProvider =>
  provider({ id: 3, name: 'DeepSeek', kind: 'public', base_url: 'https://public.example/v1', models: ['deepseek-chat'], max_concurrency: 8, use_proxy: true, status: 'public_off', ...over })
