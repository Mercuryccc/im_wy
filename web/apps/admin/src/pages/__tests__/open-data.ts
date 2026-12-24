/** 开放平台页面测试用的示例数据。 */
import type { OpenApp } from '@im/protocol'

export const app = (over: Partial<OpenApp> = {}): OpenApp => ({
  id: 5, app_id: 'app7c2e91d4b03a', name: '巡检脚本', desc: '', contact: '', kinds: ['server'], scopes: ['msg:send'],
  visible_scope: { all: false, dept_ids: [3], user_ids: [], depts: [{ id: 3, name: '信息技术部' }], users: [] },
  group_ids: [], groups: [], ip_allowlist: ['10.10.2.0/24'], redirect_uris: [], logout_url: '', home_url: '', sso_protocol: '', oidc_public_client: false,
  status: 'active', secret_last4: '1a2b', created_by: { id: 9, display_name: '王强' },
  created_at: '2026-12-01T01:00:00Z', updated_at: '2026-12-01T01:00:00Z', ...over,
})
