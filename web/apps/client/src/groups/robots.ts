/**
 * 群设置里的机器人管理（docs/api/http/apps.md「群主和群管理员：群机器人」）。
 * Webhook 地址和签名密钥服务端只存哈希或密文，只在添加、重置、开启签名时返回一次：放在 secret 里，由界面提醒先复制。
 */
import { computed, getCurrentScope, onScopeDispose, ref, shallowRef } from 'vue'
import { ApiError } from '@im/core'
import type { Robot, RobotCredentials, RobotListResponse, RobotUpdateRequest } from '@im/protocol'
import { im } from '../client'
import { refreshRobot } from '../im/apps'
import { toast } from '../im/notify'

export const ROBOT_FORMATS: Record<string, string> = { native: '本系统格式', wecom: '企业微信格式', dingtalk: '钉钉格式' }

/** 机器人有增减或改动的次数：群信息栏据此重新取。 */
export const robotChanges = ref(0)

/** 本群不能用机器人的原因；能用时为空。 */
export function blockedText(reason: string | undefined): string {
  if (!reason) return ''
  return reason === 'robot_dept_not_allowed' ? '本群所在部门不能使用群机器人' : '系统管理员已关闭群机器人'
}

export interface RobotDraft {
  name: string
  desc: string
  format: string
  sign: boolean
  /** 每行一个，也认逗号、分号和空格。 */
  ips: string
}
export type DraftErrors = Partial<Record<'name' | 'desc' | 'ips', string>>

export function draftOf(robot?: Robot): RobotDraft {
  if (!robot) return { name: '', desc: '', format: 'native', sign: false, ips: '' }
  return { name: robot.name, desc: robot.desc, format: robot.format, sign: robot.sign_enabled, ips: (robot.ip_allowlist ?? []).join('\n') }
}

const same = (key: keyof RobotDraft, a: RobotDraft, b: RobotDraft): boolean =>
  key === 'ips' ? parseIps(a.ips).join() === parseIps(b.ips).join() : key === 'name' || key === 'desc' ? a[key].trim() === b[key].trim() : a[key] === b[key]

const KEYS = ['name', 'desc', 'format', 'sign', 'ips'] as const

/** 本人改过的栏目：和打开表单时的值比，不和后来取到的比。 */
export function changedKeys(base: RobotDraft, draft: RobotDraft): Array<keyof RobotDraft> {
  return KEYS.filter((key) => !same(key, base, draft))
}

/**
 * 表单开着时机器人被别人改了：本人没动过的栏目换成新值，动过的留着。base 跟着换成新值。
 * 返回两人改得不一样的栏目，由界面提醒核对。
 */
export function rebase(base: RobotDraft, draft: RobotDraft, now: RobotDraft): Array<keyof RobotDraft> {
  const mine = changedKeys(base, draft)
  const theirs = changedKeys(base, now)
  const take = (to: RobotDraft, keys: Array<keyof RobotDraft>) => Object.assign(to, Object.fromEntries(keys.map((key) => [key, now[key]])))
  take(draft, theirs.filter((key) => !mine.includes(key)))
  take(base, theirs)
  return theirs.filter((key) => mine.includes(key) && !same(key, draft, now))
}

const MAX_IPS = 20
const IPV4 = /^(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?!$|\/)|(?=$|\/))){4}(?:\/(?:3[0-2]|[12]?\d))?$/

export function parseIps(text: string): string[] {
  return [...new Set(text.split(/[\s,;，；、]+/).filter(Boolean))]
}

/** 先在本机查一遍，好指出是哪一个写错；带冒号的（IPv6）交给服务端查。 */
export function checkDraft(d: RobotDraft): DraftErrors {
  const errors: DraftErrors = {}
  if (!d.name.trim()) errors.name = '请填写名称'
  const ips = parseIps(d.ips)
  const bad = ips.find((ip) => !ip.includes(':') && !IPV4.test(ip))
  if (bad) errors.ips = `“${bad}”不是正确的 IP 或网段`
  else if (ips.length > MAX_IPS) errors.ips = `最多 ${MAX_IPS} 条，现在有 ${ips.length} 条`
  return errors
}

const FIELD_ERRORS: Array<[string, keyof DraftErrors, string]> = [
  ['name', 'name', '名称要 1–16 个字'],
  ['desc', 'desc', '说明最多 32 个字'],
  ['ip_allowlist', 'ips', '有不正确的 IP 或网段，或超过 20 条'],
]

/** 只显示一次的地址和密钥；copied：已经复制过的。 */
export interface RobotSecret {
  title: string
  url?: string
  key?: string
  copied: string[]
}

/** me：本人的 ID。lost：重新取列表时发现自己已经不在群里，或群已经没有了。 */
export function useRobots(conv: () => number, me: () => number, lost?: () => void) {
  const list = ref<RobotListResponse>()
  const failed = ref(false)
  const busy = ref(false)
  /** 正在等一个只返回一次的地址或密钥。 */
  const awaiting = ref(false)
  const secret = ref<RobotSecret>()
  /** 启用了签名、但没拿到密钥的机器人：提醒去重置一次。 */
  const keyless = ref<number[]>([])
  const errors = ref<DraftErrors>({})
  /** 添加了但没有收到结果：取到新的列表以前不能再添加，免得建出两个。 */
  const unsureAdd = shallowRef<{ had: number[]; name: string; sign: boolean }>()
  let loads = 0
  let closed = false
  if (getCurrentScope()) onScopeDispose(() => (closed = true))

  const robots = computed(() => list.value?.items ?? [])
  const blocked = computed(() => blockedText(list.value?.blocked_reason))
  const full = computed(() => !!list.value && robots.value.length >= list.value.max_robots)
  /** 现在关掉会丢掉还没复制的地址或密钥。 */
  const unsaved = computed(() => awaiting.value || [secret.value?.url, secret.value?.key].some((x) => x && !secret.value?.copied.includes(x)))

  /** 返回有没有取到；中途又取了一次、这一次作废时为 undefined。 */
  async function load(): Promise<boolean | undefined> {
    const mine = ++loads
    try {
      const got = await im.convs.robots(conv())
      if (mine !== loads) return undefined
      list.value = got
      failed.value = false
      const last = unsureAdd.value
      unsureAdd.value = undefined
      // 其实加上了，还启用了签名：密钥没有人拿到
      // 手上的列表可能是旧的，别人也可能加了同名的：只认本人加的、最新的那个
      const made = last?.sign ? got.items.filter((r) => r.created_by.id === me() && r.name === last.name && r.sign_enabled && !last.had.includes(r.id)) : []
      if (made.length) noKey(Math.max(...made.map((r) => r.id)))
      return true
    } catch (e) {
      if (mine !== loads) return undefined
      failed.value = true
      if (list.value?.can_manage && e instanceof ApiError && ['not_member', 'not_found'].includes(e.code)) {
        list.value = { ...list.value, can_manage: false }
        lost?.()
      }
      return false
    }
  }

  function noKey(id: number): void {
    if (!keyless.value.includes(id)) keyless.value = [...keyless.value, id]
  }

  /** 保存前取一次最新的，返回有没有取到；取的时候算正在处理，不能重复点。forKey：接着要提交的会返回密钥，从现在起就算在等。 */
  async function recheck(forKey = false): Promise<boolean> {
    if (busy.value) return false
    busy.value = true
    awaiting.value = forKey
    try {
      for (;;) {
        const got = await load()
        if (got !== undefined) return got
      }
    } finally {
      busy.value = awaiting.value = false
    }
  }

  function put(robot: Robot): void {
    if (!list.value) return
    const items = list.value.items.some((r) => r.id === robot.id) ? list.value.items.map((r) => (r.id === robot.id ? robot : r)) : [...list.value.items, robot]
    list.value = { ...list.value, items }
    refreshRobot(robot.id)
  }

  function reveal(id: number, title: string, creds: RobotCredentials | undefined): void {
    if (!creds?.webhook_url && !creds?.sign_secret) return
    secret.value = { title, url: creds.webhook_url, key: creds.sign_secret, copied: [] }
    if (creds.sign_secret) keyless.value = keyless.value.filter((x) => x !== id)
    // 等结果时界面已经关掉：没有地方显示了
    if (closed) toast(`${title}：地址或密钥没有显示出来，要用的话请到群设置里重置一次`, 'warn', 6000)
  }

  /**
   * 一次只做一件；出错时说明原因并重新取列表（可能被别人删了、停用了，或自己不再是管理员）。
   * unsure：结果不确定时的说明——没收到回应，或 5xx（中间的代理超时、服务端正在切换，可能已经生效）。
   * refused：被拒绝时写在原因前面的话。等结果时可能已经打开了别的机器人，unsure 和它都要写明说的是哪个。
   */
  async function run(work: () => Promise<void>, unsure: string, onUnsure?: () => void, refused?: string): Promise<boolean> {
    if (busy.value) return false
    busy.value = true
    errors.value = {}
    try {
      await work()
      loads += 1 // 之前发出的列表请求已经是旧的
      if (failed.value || unsureAdd.value) void load() // 手上的列表本来就不是最新的
      return true
    } catch (e) {
      const known = e instanceof ApiError && e.status < 500
      if (!known) onUnsure?.()
      const fields = e instanceof ApiError ? (e.details.fields as Record<string, unknown> | undefined) : undefined
      for (const [key, at, text] of FIELD_ERRORS) if (fields?.[key]) errors.value[at] = text
      if (!Object.keys(errors.value).length) toast(known && e.msg ? (refused ? `${refused}：${e.msg}` : e.msg) : unsure, 'bad', 6000)
      void load()
      return false
    } finally {
      busy.value = awaiting.value = false
      robotChanges.value += 1
    }
  }

  async function add(d: RobotDraft): Promise<boolean> {
    if (unsureAdd.value) return false
    const last = { had: robots.value.map((r) => r.id), name: d.name.trim(), sign: d.sign }
    return run(async () => {
      awaiting.value = true
      const { robot, credentials } = await im.convs.addRobot(conv(), { name: d.name.trim(), desc: d.desc.trim(), format: d.format, sign_enabled: d.sign, ip_allowlist: parseIps(d.ips) })
      put(robot)
      reveal(robot.id, `已添加“${robot.name}”`, credentials)
    }, `没有收到结果。请看看列表里有没有这个机器人，有的话在它的“设置”里把${d.sign ? '地址和签名密钥各' : '地址'}重置一次`, () => (unsureAdd.value = last))
  }

  /** base：打开表单时的值，只提交和它不同的栏目，不把别人刚改的盖掉。 */
  async function update(robot: Robot, base: RobotDraft, d: RobotDraft): Promise<boolean> {
    const all: Required<RobotUpdateRequest> = { name: d.name.trim(), desc: d.desc.trim(), format: d.format, sign_enabled: d.sign, ip_allowlist: parseIps(d.ips) }
    const field = { name: 'name', desc: 'desc', format: 'format', sign: 'sign_enabled', ips: 'ip_allowlist' } as const
    const keys = changedKeys(base, d)
    if (!keys.length) return true
    const req = Object.fromEntries(keys.map((key) => [field[key], all[field[key]]])) as RobotUpdateRequest
    return run(async () => {
      awaiting.value = !!req.sign_enabled
      const res = await im.convs.updateRobot(conv(), robot.id, req)
      put(res.robot)
      reveal(robot.id, `“${res.robot.name}”已启用签名校验`, res.credentials)
      if (secret.value) return
      // 上一次其实已经启用，只是没收到回应：这一次不会再给密钥
      if (!req.sign_enabled) return toast('已保存', 'ok')
      noKey(robot.id)
      toast(`已保存。“${res.robot.name}”的签名校验之前已经启用，没有新的密钥，请重置一次签名密钥`, 'warn', 6000)
    }, `没有收到“${robot.name}”的保存结果，请看看有没有保存上${req.sign_enabled ? '；签名校验如果已经启用，请重置一次它的签名密钥' : ''}`, () => req.sign_enabled && noKey(robot.id), `“${robot.name}”没有保存`)
  }

  function setEnabled(robot: Robot, enabled: boolean): Promise<boolean> {
    const what = enabled ? '启用' : '停用'
    return run(async () => put(await im.convs.enableRobot(conv(), robot.id, enabled)), `没有收到“${robot.name}”的${what}结果，请看看列表里是不是已经${what}`, undefined, `“${robot.name}”没有${what}`)
  }

  function resetUrl(robot: Robot): Promise<boolean> {
    return run(async () => {
      awaiting.value = true
      reveal(robot.id, `“${robot.name}”的新地址`, await im.convs.resetRobotKey(conv(), robot.id))
    }, `没有收到“${robot.name}”的重置结果，旧地址可能已经失效，请再重置一次它的地址`, undefined, `“${robot.name}”的地址没有重置`)
  }

  function resetKey(robot: Robot): Promise<boolean> {
    return run(async () => {
      awaiting.value = true
      reveal(robot.id, `“${robot.name}”的新签名密钥`, await im.convs.resetRobotSecret(conv(), robot.id))
    }, `没有收到“${robot.name}”的重置结果，旧密钥可能已经失效，请再重置一次它的签名密钥`, undefined, `“${robot.name}”的签名密钥没有重置`)
  }

  function remove(robot: Robot): Promise<boolean> {
    return run(async () => {
      await im.convs.removeRobot(conv(), robot.id)
      if (list.value) list.value = { ...list.value, items: robots.value.filter((r) => r.id !== robot.id) }
      toast(`已删除“${robot.name}”`, 'ok')
    }, `没有收到“${robot.name}”的删除结果，请看看列表里还有没有`, undefined, `“${robot.name}”没有删除`)
  }

  return { list, robots, blocked, full, failed, busy, errors, secret, unsaved, keyless, unsureAdd, load, recheck, add, update, setEnabled, resetUrl, resetKey, remove }
}
