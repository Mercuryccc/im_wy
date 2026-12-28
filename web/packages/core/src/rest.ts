/**
 * REST 请求基类（主界面、通讯录、会话列表与文本聊天交付项起，各接口组共用）。
 *
 * 规则同 docs/api/README.md：
 * - 失败响应统一 {"err": {code, msg, details}}，抛 ApiError；204 返回 undefined；
 * - 浏览器端刷新令牌在 Cookie（im_rt），请求带 credentials: include；
 * - 访问令牌只放 Authorization 头，不进 URL（头像等图片资源也走这里取回再显示）；
 * - 查询参数里的数组用逗号连接（org.md 的 user_ids、convs.md 的 msg_ids）。
 */
import type { ErrorBody } from '@im/protocol'

/** REST/WebSocket 失败的统一错误；客户端只按 code 判断，msg 可直接展示。 */
export class ApiError extends Error {
  readonly code: string
  readonly msg: string
  readonly details: Record<string, unknown>
  readonly status: number

  constructor(status: number, code: string, msg: string, details?: Record<string, unknown>) {
    super(msg)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.msg = msg
    this.details = details ?? {}
  }
}

export interface FetchLike {
  (input: string, init?: RequestInit): Promise<Response>
}

export type QueryValue = string | number | boolean | null | undefined | ReadonlyArray<string | number>

/** 查询参数：接口的 Query 类型对象（字段可选）或字面量对象都可以直接传。 */
export type QueryParams = Record<string, unknown> | object

export interface RequestOptions {
  query?: QueryParams
  body?: unknown
  /** 二进制请求体（上传头像）或需要覆盖的头。 */
  headers?: Record<string, string>
  signal?: AbortSignal
  /** 这一次不带 Cookie，也不接受响应里的 Cookie。 */
  noCookie?: boolean
}

export interface RestClientOptions {
  /** 默认 /api/v1。 */
  base?: string
  fetcher?: FetchLike
  getToken?: () => string | undefined
  /** 返回 401 unauthorized 时调用，参数是这次请求用的令牌；返回 true 就用现在的令牌重试。 */
  onUnauthorized?: (token: string | undefined) => Promise<boolean>
}

export class RestClient {
  private readonly base: string
  private readonly fetcher: FetchLike
  private readonly getToken: () => string | undefined
  private readonly onUnauthorized: RestClientOptions['onUnauthorized']
  /** 浏览器端同源，刷新令牌在 Cookie 里；桌面端跨源连服务器，令牌在请求头和请求体里，不带 Cookie。 */
  private readonly credentials: RequestCredentials

  constructor(options: RestClientOptions = {}) {
    this.base = (options.base ?? '/api/v1').replace(/\/+$/, '')
    this.credentials = /^https?:/i.test(this.base) ? 'omit' : 'include'
    this.fetcher = options.fetcher ?? ((input, init) => fetch(input, init))
    this.getToken = options.getToken ?? (() => undefined)
    this.onUnauthorized = options.onUnauthorized
  }

  private async send(method: string, path: string, opts?: RequestOptions, extra?: (init: RequestInit) => RequestInit): Promise<Response> {
    const once = (): Promise<Response> => {
      const { url, init } = this.build(method, path, opts)
      return this.fetcher(url, extra ? extra(init) : init)
    }
    // 最多重试三次：几页同时换令牌、广播又晚到时，重试前令牌会接连被别的标签页换掉。返回 unauthorized 的请求没有执行，重发写操作不会重复
    for (let left = 3; ; left -= 1) {
      const token = this.getToken()
      const res = await once()
      if (res.status !== 401 || !this.onUnauthorized || !left) return res
      const { code } = errorOf(res.status, await res.clone().text())
      if (code !== 'unauthorized' || !(await this.onUnauthorized(token))) return res
    }
  }

  /**
   * 服务端返回的根相对地址（如下载票据的 url：/api/v1/files/…）换成能直接打开的地址：
   * base 是绝对地址（桌面端、手机端连服务器）时补上它的协议和主机，否则原样返回（浏览器端同源）。
   */
  resolveUrl(path: string): string {
    if (/^https?:\/\//i.test(path)) return path
    const origin = /^https?:\/\/[^/]+/i.exec(this.base)?.[0]
    return origin ? `${origin}${path.startsWith('/') ? '' : '/'}${path}` : path
  }

  /** 拼地址；空值和空数组不出现，数组用逗号连接。 */
  url(path: string, query?: QueryParams): string {
    const parts: string[] = []
    for (const [key, raw] of Object.entries(query ?? {})) {
      const value = raw as QueryValue
      if (value === undefined || value === null || value === '') continue
      const text = Array.isArray(value) ? value.join(',') : String(value)
      if (text === '') continue
      parts.push(`${encodeURIComponent(key)}=${encodeURIComponent(text)}`)
    }
    return parts.length ? `${this.base}${path}?${parts.join('&')}` : `${this.base}${path}`
  }

  private build(
    method: string,
    path: string,
    opts: RequestOptions | undefined,
  ): { url: string; init: RequestInit } {
    const token = this.getToken()
    const body = opts?.body
    // 二进制请求体（上传头像）由调用方给 Content-Type；其余一律 JSON
    const raw = body instanceof Blob || body instanceof ArrayBuffer
    return {
      url: this.url(path, opts?.query),
      init: {
        method,
        credentials: opts?.noCookie ? 'omit' : this.credentials,
        headers: {
          ...(body === undefined ? {} : raw ? opts?.headers : { 'Content-Type': 'application/json' }),
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
          ...(body === undefined ? opts?.headers : {}),
        },
        body: body === undefined ? undefined : raw ? (body as Blob) : JSON.stringify(body),
        signal: opts?.signal,
      },
    }
  }

  private async parse<T>(res: Response): Promise<T> {
    if (res.status === 204) return undefined as T
    const text = await res.text()
    if (!res.ok) throw errorOf(res.status, text)
    return (text ? JSON.parse(text) : undefined) as T
  }

  async request<T>(method: string, path: string, opts?: RequestOptions): Promise<T> {
    // 不走浏览器缓存：410（公告已撤回、文件已过期）按 HTTP 默认会一直缓存，换个人登录也会拿到
    return this.parse<T>(await this.send(method, path, opts, (init) => ({ ...init, cache: 'no-store' })))
  }

  get<T>(path: string, query?: QueryParams, signal?: AbortSignal): Promise<T> {
    return this.request<T>('GET', path, { query, signal })
  }

  post<T>(path: string, body?: unknown, opts?: Omit<RequestOptions, 'body'>): Promise<T> {
    return this.request<T>('POST', path, { ...opts, body })
  }

  patch<T>(path: string, body?: unknown): Promise<T> {
    return this.request<T>('PATCH', path, { body })
  }

  put<T>(path: string, body?: unknown, opts?: Omit<RequestOptions, 'body'>): Promise<T> {
    return this.request<T>('PUT', path, { ...opts, body })
  }

  delete<T>(path: string, query?: QueryParams): Promise<T> {
    return this.request<T>('DELETE', path, { query })
  }

  /** 取二进制资源（头像等需要 Authorization、不能写进 <img src> 的内容）。失败同样抛 ApiError。 */
  async blob(path: string, query?: QueryParams): Promise<Blob> {
    const res = await this.send('GET', path, { query })
    if (!res.ok) throw errorOf(res.status, await res.text())
    return res.blob()
  }

  /** 取二进制内容的一段 [begin, end)，大文件边看边取。服务端没有按段返回时给出整个内容。 */
  async range(path: string, begin: number, end: number, signal?: AbortSignal): Promise<BytesPart> {
    const res = await this.send('GET', path, { signal }, (init) => {
      const headers = { ...(init.headers as Record<string, string>), Range: `bytes=${begin}-${end - 1}` }
      return { ...init, headers, cache: 'no-store' }
    })
    if (!res.ok) throw errorOf(res.status, await res.text())
    const data = await res.arrayBuffer()
    if (res.status !== 206) return { data, total: data.byteLength, whole: true }
    const total = /\/(\d+)$/.exec(res.headers.get('Content-Range') ?? '')?.[1]
    return { data, total: total ? Number(total) : undefined, whole: false }
  }

  /**
   * 断点续传：内容还是 etag 那一份时取 [begin, end)；变了返回 undefined（服务端会发来整个文件，不读它）。
   * 没收全的报 IncompleteError，和 fetch 断网一样按网络中断处理。
   */
  async part(path: string, begin: number, end: number, etag: string, signal?: AbortSignal): Promise<ArrayBuffer | undefined> {
    const res = await this.send('GET', path, { signal }, (init) => {
      const headers = { ...(init.headers as Record<string, string>), Range: `bytes=${begin}-${end - 1}`, 'If-Range': etag }
      return { ...init, headers, cache: 'no-store' }
    })
    if (!res.ok && res.status !== 416) throw errorOf(res.status, await res.text())
    if (res.status !== 206) { // 200 是内容变了，416 是变短了
      await res.body?.cancel()
      return undefined
    }
    const data = await res.arrayBuffer().catch((e: unknown) => {
      if (signal?.aborted) throw e
    })
    if (data?.byteLength !== end - begin) throw new IncompleteError('没有收全')
    return data
  }
}

/** 服务端答应给的内容没有收全：连接断在中间，或者服务端读文件出错（两种分不出来）。 */
export class IncompleteError extends TypeError {}

/** 一段二进制内容。 */
export interface BytesPart {
  data: ArrayBuffer
  /** 整个内容的大小；响应里没有 Content-Range 或读不出总数时为 undefined。 */
  total?: number
  /** data 是整个内容。 */
  whole: boolean
}

/** 失败响应转成 ApiError；代理返回的 HTML 错误页等不是 JSON 的内容按 internal 处理。 */
function errorOf(status: number, text: string): ApiError {
  let parsed: unknown
  try {
    parsed = text ? JSON.parse(text) : undefined
  } catch {
    parsed = undefined
  }
  const err = (parsed as ErrorBody | undefined)?.err
  return new ApiError(status, err?.code ?? 'internal', err?.msg ?? `请求失败（${status}）`, err?.details)
}
