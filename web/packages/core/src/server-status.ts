// 登录前的服务器状态：真的探测过才说“正常”。用不登录就能访问的 GET /readyz（monitor.md「健康与就绪」）。
import type { FetchLike } from './rest'

/** checking 还没有结果；ready 正常；unready 有应答但没有就绪：只停了 Redis 或 RabbitMQ 时登录和聊天照常，所以不说“不能用”；down 连不上；unknown 应答认不出来，不下结论。 */
export type ServerState = 'checking' | 'ready' | 'unready' | 'down' | 'unknown'

export async function probeServer(url: string, fetcher: FetchLike = (u, i) => fetch(u, i), timeoutMs = 5000): Promise<ServerState> {
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), timeoutMs)
  try {
    const res = await fetcher(url, { cache: 'no-store', credentials: 'omit', signal: abort.signal })
    if (res.status >= 500) return 'unready'
    if (!res.ok) return 'unknown'
    const body = (await res.json().catch(() => undefined)) as { status?: unknown } | undefined
    return body?.status === 'ready' ? 'ready' : 'unknown'
  } catch {
    return 'down'
  } finally {
    clearTimeout(timer)
  }
}

/** 状态后面跟服务器名；host 为空（桌面端还没有配置服务器地址）时不写。 */
export function serverStateText(state: ServerState, host: string): string {
  const name = host ? `服务器 ${host}` : ''
  const text = {
    checking: '正在检查内网连接…',
    ready: '内网连接正常',
    unready: '服务器状态不正常，有的功能可能用不了',
    down: host ? `连不上服务器 ${host}` : '连不上服务器',
    unknown: '',
  }[state]
  return state === 'down' || state === 'checking' ? text : [text, name].filter(Boolean).join(' · ')
}
