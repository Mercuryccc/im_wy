/** 开放平台页面测试用的示例数据。 */
import type { OpenApp, OpenCallRecord, Robot, RobotAdminItem, RobotSettings, SSOLoginRecord, SSOOverview } from '@im/protocol'
import { on } from './fake-client'

export const app = (over: Partial<OpenApp> = {}): OpenApp => ({
  id: 5, app_id: 'app7c2e91d4b03a', name: '巡检脚本', desc: '', contact: '', kinds: ['server'], scopes: ['msg:send'],
  visible_scope: { all: false, dept_ids: [3], user_ids: [], depts: [{ id: 3, name: '信息技术部' }], users: [] },
  group_ids: [], groups: [], ip_allowlist: ['10.10.2.0/24'], redirect_uris: [], logout_url: '', home_url: '', sso_protocol: '', oidc_public_client: false,
  status: 'active', secret_last4: '1a2b', created_by: { id: 9, display_name: '王强' },
  created_at: '2026-12-01T01:00:00Z', updated_at: '2026-12-01T01:00:00Z', ...over,
})

export const robot = (over: Partial<Robot> = {}): Robot => ({
  id: 21, conv_id: 40, name: '告警机器人', desc: '巡检脚本', format: 'wecom', sign_enabled: false, ip_allowlist: [], status: 'active', disabled_by_admin: false,
  created_by: { id: 17, display_name: '张伟' }, created_at: '2026-12-01T01:00:00Z', ...over,
})
export const robotSettings = (over: Partial<RobotSettings> = {}): RobotSettings => ({ enabled: true, scope: 'all', dept_ids: [], depts: [], ...over })

export const call = (over: Partial<OpenCallRecord> = {}): OpenCallRecord => ({
  id: 301, at: '2026-12-15T01:58:40Z', app: { id: 7, name: '巡检脚本' }, event: 'send_group', summary: '发消息给群 · 监控告警群', result: 'success', attempts: 1, can_retry: false,
  ip: '10.10.2.7', request_id: 'req-7f', http_status: 200, latency_ms: 18, ...over,
})

export const sso = (over: Partial<SSOOverview> = {}): SSOOverview => ({
  issuer: 'https://im.example', discovery_url: 'https://im.example/.well-known/openid-configuration', cas_url: 'https://im.example/cas',
  settings: { session_ttl: 28800, idle_timeout: 7200, slo_enabled: true, workbench_login_enabled: true },
  keys: { current: { kid: 'k-20261201-01', alg: 'RS256', created_at: '2026-12-01T01:00:00Z' } }, today: { logins: 15, rejected: 2 },
  apps: [
    { app: { id: 5, name: '单点登录测试系统' }, protocol: 'oidc', client_id: 'sso-test', visible_scope: { all: false, dept_ids: [3], user_ids: [17], depts: [{ id: 3, name: '信息技术部' }], users: [{ id: 17, display_name: '张伟' }] }, today_logins: 12, status: 'active' },
    { app: { id: 6, name: 'CAS 测试客户端' }, protocol: 'cas', service_url: 'https://cas-test.example/login', visible_scope: { all: true, dept_ids: [], user_ids: [] }, today_logins: 0, status: 'disabled' },
  ], ...over,
})

export const login = (over: Partial<SSOLoginRecord> = {}): SSOLoginRecord => ({
  id: 401, at: '2026-12-15T01:20:31Z', user: { id: 21, display_name: '李娜' }, username: 'IT0033', app: { id: 5, name: '单点登录测试系统' }, protocol: 'oidc', event: 'login', method: 'password', result: 'success', ip: '10.10.3.21', ...over,
})

/** 登记“应用与机器人”页打开就会取的内容：应用由各个用例自己登记。 */
export function robots(...items: RobotAdminItem[]): void {
  on('GET /admin/robots/settings', () => robotSettings())
  on('GET /admin/robots', () => ({ items }))
}
