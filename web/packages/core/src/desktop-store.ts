/**
 * 桌面端的本地存储（「本地加密库、登录态与本地搜索」）：经 Tauri 命令读写 desktop/src-tauri 的 store 插件。
 *
 * - createDesktopSyncStore：同步引擎的存储适配，数据在本账号的 SQLCipher 本地库里（消息、会话、已读、联系人、
 *   地址表缓存），退出登录后还在，下次登录先显示本地缓存再对账；另有本地搜索。
 * - createSecretStore：连接层 runtime.store 的实现，设备 ID 和刷新令牌经 DPAPI 加密后保存在本机。
 *
 * invoke 由应用传入（apps/client 的 desktop/bridge.ts），这里不碰 Tauri 的全局对象，测试里换成假的。
 */
import { compareMessageOrder } from './hlc'
import type { Store } from './runtime'
import { createMemorySyncStore, type LocalUsage, type SyncStore } from './store-adapter'

export type Invoke = <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>

/** 本地搜索的条件：同 GET /api/v1/search/messages 的筛选，翻页用本地偏移。 */
export interface LocalSearchQuery {
  q: string
  conv_id?: number
  sender_id?: number
  from?: string
  to?: string
  offset?: number
  limit?: number
}

/** 本地搜索的一页：text 是这条消息的检索文本，用来生成高亮片段。 */
export interface LocalSearchPage<M = unknown> {
  items: Array<{ message: M; text: string }>
  total: number
  next_offset?: number
}

export interface DesktopSyncStore extends SyncStore {
  /**
   * 登录后打开该账号的本地库（首次登录时生成密钥、建库）。不用等：其他方法排在打开之后。
   * 打不开时这次登录改用内存，不落盘，界面照常可用。
   */
  open(userId: number): Promise<void>
  /** 退出登录：只关库，本地库和密钥都留着。 */
  close(): Promise<void>
  /** 远程擦除：关库，删除本机全部本地数据（本地库、库密钥、令牌、设备 ID、上传记录、WebView 缓存）。 */
  wipe(): Promise<void>
  /** 本地库检索；用内存时（库打不开）没有结果。 */
  searchMessages(query: LocalSearchQuery): Promise<LocalSearchPage>
}

/** 合并写入时 undefined 要表示“删掉这个字段”（同内存实现的展开覆盖），JSON 里没有 undefined，转成 null。 */
function nullify<T extends object>(obj: T): Record<string, unknown> {
  return Object.fromEntries(Object.entries(obj).map(([k, v]) => [k, v === undefined ? null : v]))
}

const NO_RESULTS: LocalSearchPage = { items: [], total: 0 }

export function createDesktopSyncStore(invoke: Invoke, onOpenFailed?: (e: unknown) => void): DesktopSyncStore {
  const call = <T>(op: string, args: Record<string, unknown> = {}): Promise<T> =>
    invoke<T>('local_db_call', { op, args })
  const local: SyncStore & Pick<DesktopSyncStore, 'searchMessages'> = {
    putConversation: (conv) => call('putConversation', { conv: nullify(conv) }),
    getConversation: async (id) => (await call<never>('getConversation', { id })) ?? undefined,
    listConversations: () => call('listConversations'),
    removeConversation: (id) => call('removeConversation', { id }),
    putMessage: (msg) => call('putMessage', { msg: nullify(msg) }),
    getMessage: async (convId, msgId) => (await call<never>('getMessage', { convId, msgId })) ?? undefined,
    listMessages: (convId) => call('listMessages', { convId }),
    removeMessage: (convId, msgId) => call('removeMessage', { convId, msgId }),
    listPending: () => call('listPending'),
    pruneMessagesBefore: (cutoff) => call('pruneMessagesBefore', { cutoff }),
    getLocalMaxSeq: async (convId) => (await call<number | null>('getLocalMaxSeq', { convId })) ?? undefined,
    setLocalMaxSeq: (convId, seq) => call('setLocalMaxSeq', { convId, seq }),
    getReadSeq: async (convId) => (await call<number | null>('getReadSeq', { convId })) ?? undefined,
    setReadSeq: (convId, readSeq, unread) => call('setReadSeq', { convId, readSeq, unread }),
    putMemberReads: (convId, reads) => call('putMemberReads', { convId, reads }),
    listMemberReads: (convId) => call('listMemberReads', { convId }),
    putContacts: (contacts) => call('putContacts', { contacts }),
    listContacts: () => call('listContacts'),
    replacePeers: (peers) => call('replacePeers', { peers }),
    updatePeers: (peers, removed) => call('updatePeers', { peers, removed }),
    listPeers: () => call('listPeers'),
    getMeta: async (key) => (await call<unknown>('getMeta', { key })) ?? undefined,
    putMeta: (key, value) => call('putMeta', { key, value: value ?? null }),
    usage: () => call('usage'),
    clearSynced: () => call('clearSynced'),
    clear: () => call('clear'),
    searchMessages: (query) => call('searchMessages', { ...query }),
  }

  /** 当前用的实现：undefined 表示没登录（库已关）。 */
  let current: Promise<SyncStore | undefined> = Promise.resolve(undefined)
  /** 每次打开、关闭、擦除加一：之前发出的调用失败时（库已经关了）按没登录处理，不报错。 */
  let gen = 0
  /** 打开、关闭、擦除按调用顺序到 Rust（退出后马上换账号登录时，关库不会关掉新开的库）。 */
  let chain: Promise<unknown> = Promise.resolve()
  function queue<T>(run: () => Promise<T>): Promise<T> {
    const next = chain.then(run, run)
    chain = next.catch(() => undefined)
    return next
  }

  async function use<T>(fallback: T, run: (store: SyncStore) => Promise<T>): Promise<T> {
    const at = gen
    const store = await current
    if (!store || at !== gen) return fallback
    try {
      return await run(store)
    } catch (e) {
      if (at !== gen) return fallback
      throw e
    }
  }

  const store: DesktopSyncStore = {
    open(userId) {
      gen += 1
      current = queue(() =>
        invoke('local_db_open', { userId }).then(
          (): SyncStore => local,
          (e) => {
            onOpenFailed?.(e)
            return createMemorySyncStore(compareMessageOrder)
          },
        ),
      )
      return current.then(() => undefined)
    },
    close() {
      gen += 1
      const prev = current
      current = Promise.resolve(undefined)
      return queue(async () => {
        if ((await prev) === local) await invoke('local_db_close')
      })
    },
    wipe() {
      gen += 1
      current = Promise.resolve(undefined)
      return queue(() => invoke<void>('local_wipe'))
    },
    searchMessages: (query) => use(NO_RESULTS, (s) => (s === local ? local.searchMessages(query) : Promise.resolve(NO_RESULTS))),
    putConversation: (conv) => use(undefined, (s) => s.putConversation(conv)),
    getConversation: (id) => use(undefined, (s) => s.getConversation(id)),
    listConversations: () => use([], (s) => s.listConversations()),
    removeConversation: (id) => use(undefined, (s) => s.removeConversation(id)),
    putMessage: (msg) => use(undefined, (s) => s.putMessage(msg)),
    getMessage: (convId, msgId) => use(undefined, (s) => s.getMessage(convId, msgId)),
    listMessages: (convId) => use([], (s) => s.listMessages(convId)),
    removeMessage: (convId, msgId) => use(undefined, (s) => s.removeMessage(convId, msgId)),
    listPending: () => use([], (s) => s.listPending()),
    pruneMessagesBefore: (cutoff) => use(undefined, (s) => s.pruneMessagesBefore(cutoff)),
    getLocalMaxSeq: (convId) => use(undefined, (s) => s.getLocalMaxSeq(convId)),
    setLocalMaxSeq: (convId, seq) => use(undefined, (s) => s.setLocalMaxSeq(convId, seq)),
    getReadSeq: (convId) => use(undefined, (s) => s.getReadSeq(convId)),
    setReadSeq: (convId, readSeq, unread) => use(undefined, (s) => s.setReadSeq(convId, readSeq, unread)),
    putMemberReads: (convId, reads) => use(undefined, (s) => s.putMemberReads(convId, reads)),
    listMemberReads: (convId) => use([], (s) => s.listMemberReads(convId)),
    putContacts: (contacts) => use(undefined, (s) => s.putContacts(contacts)),
    listContacts: () => use([], (s) => s.listContacts()),
    replacePeers: (peers) => use(undefined, (s) => s.replacePeers(peers)),
    updatePeers: (peers, removed) => use(undefined, (s) => s.updatePeers(peers, removed)),
    listPeers: () => use([], (s) => s.listPeers()),
    getMeta: (key) => use<unknown>(undefined, (s) => s.getMeta(key)),
    putMeta: (key, value) => use(undefined, (s) => s.putMeta(key, value)),
    usage: () => use<LocalUsage | undefined>(undefined, async (s) => s.usage?.()),
    clearSynced: () => use<number | undefined>(undefined, async (s) => s.clearSynced?.()),
    clear: () => use(undefined, (s) => s.clear()),
  }
  return store
}

/** runtime.store 的桌面端实现：经 secret_get / secret_set 读写 DPAPI 加密的 secrets.bin；undefined 表示删掉。 */
export function createSecretStore(invoke: Invoke): Store {
  return {
    async get(key) {
      return (await invoke<unknown>('secret_get', { key })) ?? undefined
    },
    async set(key, value) {
      await invoke('secret_set', { key, value: value ?? null })
    },
  }
}
