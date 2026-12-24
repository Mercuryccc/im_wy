/** 操作日志的接口（docs/api/http/audit.md），只有系统管理员能调。 */
import type { AuditAction, AuditActionListResponse, AuditLogListResponse, AuditLogQuery } from '@im/protocol'
import { rest } from './http'

/** 不带游标的每次查询都会写一条操作日志，不要自动刷新。 */
export const listLogs = (query: AuditLogQuery): Promise<AuditLogListResponse> => rest.get('/audit/logs', query)
export const listActions = async (): Promise<AuditAction[]> => (await rest.get<AuditActionListResponse>('/audit/actions')).items
