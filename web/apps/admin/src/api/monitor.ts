/** 运行概览、告警、死信、集群和备份的接口（docs/api/http/monitor.md），只有系统管理员能调。读接口不写操作日志，可以定时刷新。 */
import type {
  MonitorAlertRuleListResponse, MonitorBackup, MonitorBackupListResponse, MonitorCluster, MonitorDeadTaskActionRequest, MonitorDeadTaskActionResponse, MonitorDeadTaskListRequest, MonitorDeadTaskListResponse,
  MonitorEvent, MonitorEventListResponse, MonitorOnlineHistoryResponse, MonitorOnlinePoint, MonitorOverview,
} from '@im/protocol'
import { rest } from './http'

/** 服务端每 30 秒更新一次，不要取得更勤。 */
export const getOverview = (signal?: AbortSignal): Promise<MonitorOverview> => rest.get('/admin/monitor/overview', undefined, signal)
/** 最近 24 小时，每小时一项，从早到晚；最后一项是现在这一小时。 */
export const getOnlineHistory = async (signal?: AbortSignal): Promise<MonitorOnlinePoint[]> => (await rest.get<MonitorOnlineHistoryResponse>('/admin/monitor/online-history', undefined, signal)).items
/** 接口一次最多给这么多条。 */
export const EVENTS_MAX = 200
/** 最近 7 天，从新到旧。 */
export const listEvents = async (signal?: AbortSignal): Promise<MonitorEvent[]> => (await rest.get<MonitorEventListResponse>('/admin/monitor/events', { limit: EVENTS_MAX }, signal)).items
export const getAlertRules = (): Promise<MonitorAlertRuleListResponse> => rest.get('/admin/alert-rules')

/** 待处理的死信，从新到旧。 */
export const listDead = (query: MonitorDeadTaskListRequest): Promise<MonitorDeadTaskListResponse> => rest.get('/admin/dead-tasks', query)
export const requeueDead = (body: MonitorDeadTaskActionRequest): Promise<MonitorDeadTaskActionResponse> => rest.post('/admin/dead-tasks/requeue', body)
export const discardDead = (body: MonitorDeadTaskActionRequest): Promise<MonitorDeadTaskActionResponse> => rest.post('/admin/dead-tasks/discard', body)

/** 主机上的 imctl 每分钟上报一次。 */
export const getCluster = (signal?: AbortSignal): Promise<MonitorCluster> => rest.get('/admin/cluster', undefined, signal)
/** 从新到旧，不带日志；策略、恢复说明和命令提示也在里面。 */
export const listBackups = (cursor?: string, signal?: AbortSignal): Promise<MonitorBackupListResponse> => rest.get('/admin/backups', { cursor }, signal)
/** 带日志的最后 100 行。 */
export const getBackup = (id: number): Promise<MonitorBackup> => rest.get(`/admin/backups/${id}`)
