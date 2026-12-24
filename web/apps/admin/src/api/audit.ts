/** 操作日志的接口（docs/api/http/audit.md），只有系统管理员能调。 */
import type { AuditAction, AuditActionListResponse, AuditChainStatus, AuditChainVerify, AuditLogListResponse, AuditLogQuery } from '@im/protocol'
import { rest } from './http'

/** 不带游标的每次查询都会写一条操作日志，不要自动刷新。 */
export const listLogs = (query: AuditLogQuery): Promise<AuditLogListResponse> => rest.get('/audit/logs', query)
export const listActions = async (): Promise<AuditAction[]> => (await rest.get<AuditActionListResponse>('/audit/actions')).items
export const getChain = (): Promise<AuditChainStatus> => rest.get('/audit/chain')
/** 马上校验一次；已有一次在进行时报 409 verify_running。 */
export const startVerify = (): Promise<AuditChainVerify> => rest.post('/audit/chain/verify')
