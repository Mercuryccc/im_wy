/** 运行概览、告警、死信、集群和备份的接口（docs/api/http/monitor.md），只有系统管理员能调。读接口不写操作日志，可以定时刷新。 */
import type { MonitorOnlineHistoryResponse, MonitorOnlinePoint, MonitorOverview } from '@im/protocol'
import { rest } from './http'

/** 服务端每 30 秒更新一次，不要取得更勤。 */
export const getOverview = (): Promise<MonitorOverview> => rest.get('/admin/monitor/overview')
/** 最近 24 小时，每小时一项，从早到晚；最后一项是现在这一小时。 */
export const getOnlineHistory = async (): Promise<MonitorOnlinePoint[]> => (await rest.get<MonitorOnlineHistoryResponse>('/admin/monitor/online-history')).items
