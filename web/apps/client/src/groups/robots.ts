/**
 * 群设置里的机器人管理（docs/api/http/apps.md「群主和群管理员：群机器人」）。
 * Webhook 地址和签名密钥服务端只存哈希或密文，只在添加、重置、开启签名时返回一次：放在 secret 里，由界面提醒先复制。
 */
import { computed, ref } from 'vue'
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

export function useRobots(conv: () => number) {
  const list = ref<RobotListResponse>()
  const failed = ref(false)
  const busy = ref(false)
  /** 正在等一个只返回一次的地址或密钥。 */
  const awaiting = ref(false)
  const secret = ref<RobotSecret>()
  const errors = ref<DraftErrors>({})
  let loads = 0

  const robots = computed(() => list.value?.items ?? [])
  const blocked = computed(() => blockedText(list.value?.blocked_reason))
  const full = computed(() => !!list.value && robots.value.length >= list.value.max_robots)
  /** 现在关掉会丢掉还没复制的地址或密钥。 */
  const unsaved = computed(() => awaiting.value || [secret.value?.url, secret.value?.key].some((x) => x && !secret.value?.copied.includes(x)))

  async function load(): Promise<void> {
    const mine = ++loads
    try {
      const got = await im.convs.robots(conv())
      if (mine !== loads) return
      list.value = got
      failed.value = false
    } catch {
      if (mine === loads) failed.value = true
    }
  }

  function put(robot: Robot): void {
    if (!list.value) return
    const items = list.value.items.some((r) => r.id === robot.id) ? list.value.items.map((r) => (r.id === robot.id ? robot : r)) : [...list.value.items, robot]
    list.value = { ...list.value, items }
    refreshRobot(robot.id)
  }

  function reveal(title: string, creds: RobotCredentials | undefined): void {
    if (creds?.webhook_url || creds?.sign_secret) secret.value = { title, url: creds.webhook_url, key: creds.sign_secret, copied: [] }
  }

  /** 一次只做一件；出错时说明原因并重新取列表（可能被别人删了、停用了，或自己不再是管理员）。lost：没收到回应时的说明。 */
  async function run(work: () => Promise<void>, lost: string): Promise<boolean> {
    if (busy.value) return false
    busy.value = true
    errors.value = {}
    try {
      await work()
      loads += 1 // 之前发出的列表请求已经是旧的
      return true
    } catch (e) {
      const fields = e instanceof ApiError ? (e.details.fields as Record<string, unknown> | undefined) : undefined
      for (const [key, at, text] of FIELD_ERRORS) if (fields?.[key]) errors.value[at] = text
      if (!Object.keys(errors.value).length) toast(e instanceof ApiError && e.msg ? e.msg : lost, 'bad', 6000)
      void load()
      return false
    } finally {
      busy.value = awaiting.value = false
      robotChanges.value += 1
    }
  }

  function add(d: RobotDraft): Promise<boolean> {
    return run(async () => {
      awaiting.value = true
      const { robot, credentials } = await im.convs.addRobot(conv(), { name: d.name.trim(), desc: d.desc.trim(), format: d.format, sign_enabled: d.sign, ip_allowlist: parseIps(d.ips) })
      put(robot)
      reveal(`已添加“${robot.name}”`, credentials)
    }, '没有收到结果。如果列表里已经有这个机器人，请在它的“设置”里重置一次地址')
  }

  async function update(robot: Robot, d: RobotDraft): Promise<boolean> {
    const req: RobotUpdateRequest = {}
    const ips = parseIps(d.ips)
    if (d.name.trim() !== robot.name) req.name = d.name.trim()
    if (d.desc.trim() !== robot.desc) req.desc = d.desc.trim()
    if (d.format !== robot.format) req.format = d.format
    if (d.sign !== robot.sign_enabled) req.sign_enabled = d.sign
    if (ips.join() !== (robot.ip_allowlist ?? []).join()) req.ip_allowlist = ips
    if (!Object.keys(req).length) return true
    return run(async () => {
      awaiting.value = !!req.sign_enabled
      const res = await im.convs.updateRobot(conv(), robot.id, req)
      put(res.robot)
      reveal(`“${res.robot.name}”已启用签名校验`, res.credentials)
      if (!secret.value) toast('已保存', 'ok')
    }, '没有收到结果，请看看有没有保存上；如果刚启用签名校验，请重置一次签名密钥')
  }

  function setEnabled(robot: Robot, enabled: boolean): Promise<boolean> {
    return run(async () => put(await im.convs.enableRobot(conv(), robot.id, enabled)), '没有连上服务器，请稍后重试')
  }

  function resetUrl(robot: Robot): Promise<boolean> {
    return run(async () => {
      awaiting.value = true
      reveal(`“${robot.name}”的新地址`, await im.convs.resetRobotKey(conv(), robot.id))
    }, '没有收到结果，旧地址可能已经失效，请再重置一次')
  }

  function resetKey(robot: Robot): Promise<boolean> {
    return run(async () => {
      awaiting.value = true
      reveal(`“${robot.name}”的新签名密钥`, await im.convs.resetRobotSecret(conv(), robot.id))
    }, '没有收到结果，旧密钥可能已经失效，请再重置一次')
  }

  function remove(robot: Robot): Promise<boolean> {
    return run(async () => {
      await im.convs.removeRobot(conv(), robot.id)
      if (list.value) list.value = { ...list.value, items: robots.value.filter((r) => r.id !== robot.id) }
      toast(`已删除“${robot.name}”`, 'ok')
    }, '没有收到结果，请看看列表里还有没有')
  }

  return { list, robots, blocked, full, failed, busy, errors, secret, unsaved, load, add, update, setEnabled, resetUrl, resetKey, remove }
}
