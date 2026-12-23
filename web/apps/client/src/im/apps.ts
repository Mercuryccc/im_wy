/**
 * 应用、群机器人的名称、说明和图标：显示到谁就查谁，凑在一起批量查，结果放在内存里。
 * 重新连上服务器后全部再查一遍（可能改了名、停用了）；桌面端另存一份在本机，服务器不可达时启动也有名称。
 */
import { shallowReactive } from 'vue'
import { appNames } from '@im/core'
import type { OpenAppProfile, OpenLookupResponse, RobotProfile } from '@im/protocol'
import { im } from '../client'

/** null：查过，没有这个应用，或者没有权限看。 */
const apps = shallowReactive(new Map<number, OpenAppProfile | null>())
const robots = shallowReactive(new Map<number, RobotProfile | null>())
const wantApps = new Set<number>()
const wantRobots = new Set<number>()
let queued = false
/** 退出登录后递增，回来晚了的结果不要。 */
let generation = 0
let save: ((data: OpenLookupResponse) => void) | undefined

/** 现在是谁：查过之后界面自动更新；没查过时顺便排上。 */
export function appInfo(id: number | undefined): OpenAppProfile | undefined {
  return read(apps, wantApps, id)
}

export function robotInfo(id: number | undefined): RobotProfile | undefined {
  return read(robots, wantRobots, id)
}

function read<T>(known: Map<number, T | null>, want: Set<number>, id: number | undefined): T | undefined {
  if (!id) return undefined
  const info = known.get(id)
  if (info === undefined && !want.has(id)) {
    want.add(id)
    queue()
  }
  return info ?? undefined
}

/** 读的地方多半在计算属性里：等这一轮算完再查，也好凑成一批。 */
function queue(): void {
  if (queued) return
  queued = true
  queueMicrotask(() => {
    queued = false
    void fetchWanted()
  })
}

async function fetchWanted(): Promise<void> {
  const [appIds, robotIds, mine] = [[...wantApps], [...wantRobots], generation]
  if (!appIds.length && !robotIds.length) return
  let res: OpenLookupResponse
  try {
    res = await im.apps.lookup(appIds, robotIds)
  } catch {
    return // 留在 want 里，重新连上后再查
  }
  if (mine !== generation) return
  store(res)
  for (const id of appIds) if (wantApps.delete(id) && !res.apps.some((a) => a.id === id)) apps.set(id, null)
  for (const id of robotIds) if (wantRobots.delete(id) && !res.robots.some((r) => r.id === id)) robots.set(id, null)
  const known = <T>(m: Map<number, T | null>) => [...m.values()].filter((x) => x !== null)
  save?.({ apps: known(apps), robots: known(robots) })
}

function store(res: OpenLookupResponse): void {
  for (const a of res.apps) apps.set(a.id, a)
  for (const r of res.robots) robots.set(r.id, r)
}

/** 连上服务器后调用：没查成的、已经查过的都再查一遍。 */
export function refreshApps(): void {
  for (const id of apps.keys()) wantApps.add(id)
  for (const id of robots.keys()) wantRobots.add(id)
  queue()
}

/** 桌面端：先用上次存的，以后每次查到新的都存下来。 */
export async function keepApps(load: () => Promise<unknown>, write: (data: OpenLookupResponse) => void): Promise<void> {
  const mine = generation
  save = write
  const saved = (await load()) as OpenLookupResponse | undefined
  if (!saved || mine !== generation) return
  // 已经从服务器查到的不用旧的盖掉
  store({ apps: saved.apps.filter((a) => !apps.get(a.id)), robots: saved.robots.filter((r) => !robots.get(r.id)) })
}

export function clearApps(): void {
  generation++
  save = undefined
  for (const c of [apps, robots, wantApps, wantRobots]) c.clear()
}

/** 发送者显示用的图标和卡片底部“来自 …”；普通人没有。 */
export function appSender(kind: string | undefined, id: number | undefined): { icon?: string; from?: string } {
  if (kind === 'app') return { icon: im.apps.iconUrl(appInfo(id)), from: appInfo(id)?.name }
  if (kind !== 'robot') return {}
  const robot = robotInfo(id)
  return { from: robot?.desc || robot?.name }
}

// 会话名称、发送者名称（@im/core 的 conversationTitle、senderLabel）从这里取
appNames.app = (id) => appInfo(id)?.name
appNames.robot = (id) => robotInfo(id)?.name
