import { ApiError } from '@im/core'
import type { AdminLoginSettings } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import LoginPolicy from '../org/LoginPolicy.vue'
import { ipsProblem, isIpRange, splitIps, toForm, toSettings } from '../org/loginPolicy'
import { byText, click, fill, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const settings = (over: Partial<AdminLoginSettings> = {}): AdminLoginSettings => ({
  ip_allowlist: ['10.10.0.0/16'],
  device_limits: [{ class: 'windows', max: 1 }, { class: 'web', max: 2 }, { class: 'mobile', max: 1 }],
  on_exceed: 'kick_oldest',
  password: { min_length: 8, rules: ['upper_lower', 'digit', 'not_username'], lock_threshold: 5, lock_duration: 900, force_change_after_reset: true },
  ...over,
})
const pick = async (label: string, option: string): Promise<void> => {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}
const saveOff = (): boolean => (byText('button', '保存设置') as HTMLButtonElement).disabled
const box = (): string => [...document.querySelectorAll('.el-message-box')].at(-1)!.textContent!

describe('登录与密码策略', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/settings/login', () => ({ settings: settings(), defaults: settings({ ip_allowlist: [] }) }))
    on<AdminLoginSettings>('PUT /admin/settings/login', (s) => ({ settings: s, defaults: settings({ ip_allowlist: [] }) }))
  })

  it('没取到时说清楚，可以重新加载', async () => {
    on('GET /admin/settings/login', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    })
    await open(LoginPolicy)
    expect(pageText()).toContain('登录与密码策略没有取到')
    on('GET /admin/settings/login', () => ({ settings: settings(), defaults: settings() }))
    await click('button', '重新加载')
    expect(pageText()).toContain('允许登录的 IP 段')
  })

  it('保存策略：没有修改不能保存；写错的 IP 段指出来；改 IP 段先确认，整份提交', async () => {
    await open(LoginPolicy)
    expect(saveOff()).toBe(true)
    await fill('允许登录的 IP 段', '10.10.0.0/16\n\n10.10.0.0/16')
    expect(saveOff()).toBe(true)
    await fill('允许登录的 IP 段', '10.10.0.0/16\n172.16.20.0/33')
    await click('button', '保存设置')
    await shows('“172.16.20.0/33”不是 IP 地址或 IP 段')
    await fill('允许登录的 IP 段', '10.10.0.0/16, 172.16.20.0/24')
    await fill('最短长度', '99')
    await pick('至少包含字符类型', '3 类（大写、小写、数字、符号中）')
    await click('button', '保存设置')
    expect(box()).toContain('只允许从 10.10.0.0/16、172.16.20.0/24 登录？')
    await click('.el-message-box button', '确认修改')
    expect(sent('PUT /admin/settings/login')).toEqual([settings({
      ip_allowlist: ['10.10.0.0/16', '172.16.20.0/24'],
      password: { min_length: 32, rules: ['upper_lower', 'digit', 'char_classes', 'not_username'], min_char_classes: 3, lock_threshold: 5, lock_duration: 900, force_change_after_reset: true },
    })])
    expect(saveOff()).toBe(true)
  })

  it('自己的 IP 不在里面：写在 IP 段下面，填的内容还在', async () => {
    on('PUT /admin/settings/login', () => {
      throw new ApiError(409, 'self_ip_excluded', '保存后你当前的 IP 将不能再登录', { ip: '10.10.3.21' })
    })
    await open(LoginPolicy)
    await fill('允许登录的 IP 段', '192.168.1.0/24')
    await click('button', '保存设置')
    await click('.el-message-box button', '确认修改')
    await shows('你现在的 IP 10.10.3.21 不在里面')
    expect((byText('textarea', '允许登录的 IP 段') as HTMLTextAreaElement).value).toBe('192.168.1.0/24')
  })

  it('别人刚改过：改的不是同一项就合并保存；同一项换成最新的，不提交', async () => {
    await open(LoginPolicy)
    const theirs = settings({ on_exceed: 'reject' })
    on('GET /admin/settings/login', () => ({ settings: theirs, defaults: settings() }))
    await fill('浏览器同时登录数', '3')
    await click('button', '保存设置')
    const limits = [{ class: 'windows', max: 1 }, { class: 'web', max: 3 }, { class: 'mobile', max: 1 }]
    expect(sent('PUT /admin/settings/login')).toEqual([settings({ on_exceed: 'reject', device_limits: limits })])
    on('GET /admin/settings/login', () => ({ settings: { ...theirs, device_limits: [limits[0]!, { class: 'web', max: 5 }, limits[2]!] }, defaults: settings() }))
    await fill('浏览器同时登录数', '4')
    await click('button', '保存设置')
    await shows('登录与密码策略刚被别人改过：“浏览器同时登录数”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect(sent('PUT /admin/settings/login')).toHaveLength(1)
    expect((byText('input', '浏览器同时登录数') as HTMLInputElement).value).toBe('5')
  })

  it('没改 IP 段，别人刚把它改得不含自己的 IP：换成最新的，说明要加上哪个地址', async () => {
    await open(LoginPolicy)
    on('GET /admin/settings/login', () => ({ settings: settings({ ip_allowlist: ['192.168.9.0/24'] }), defaults: settings() }))
    on('PUT /admin/settings/login', () => {
      throw new ApiError(409, 'self_ip_excluded', '保存后你当前的 IP 将不能再登录', { ip: '10.10.3.21' })
    })
    await fill('最短长度', '12')
    await click('button', '保存设置')
    await shows('允许登录的 IP 段刚被别人改过，已换成最新的；你现在的 IP 10.10.3.21 不在里面')
    expect([(byText('textarea', '允许登录的 IP 段') as HTMLTextAreaElement).value, (byText('input', '最短长度') as HTMLInputElement).value]).toEqual(['192.168.9.0/24', '12'])
    // 按说明加上以后，要确认的是和最新的比改了什么
    await fill('允许登录的 IP 段', '192.168.9.0/24\n10.10.0.0/16')
    await click('button', '保存设置')
    expect(box()).toContain('只允许从 192.168.9.0/24、10.10.0.0/16 登录？')
  })

  it('锁定时长不是整分钟：没动过就原样交回，别人改了也看得出来；清空时等离开输入框才变成最小值', async () => {
    const lock = (s: number): AdminLoginSettings => settings({ password: { ...settings().password, lock_duration: s } })
    const input = (): HTMLInputElement => byText('input', '锁定时长') as HTMLInputElement
    on('GET /admin/settings/login', () => ({ settings: lock(330), defaults: settings() }))
    await open(LoginPolicy)
    expect([input().value, saveOff()]).toEqual(['6', true])
    await fill('浏览器同时登录数', '3')
    on('GET /admin/settings/login', () => ({ settings: lock(340), defaults: settings() }))
    await click('button', '保存设置')
    expect((sent('PUT /admin/settings/login').at(-1) as AdminLoginSettings).password.lock_duration).toBe(340)
    input().value = ''
    input().dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    expect(input().value).toBe('')
    await fill('锁定时长', '20')
    await click('button', '保存设置')
    expect((sent('PUT /admin/settings/login').at(-1) as AdminLoginSettings).password.lock_duration).toBe(1200)
  })

  it('同一段的两种写法：保存后不再显示有修改；服务端不认的写法也写在 IP 段下面', async () => {
    on<AdminLoginSettings>('PUT /admin/settings/login', (s) => ({ settings: { ...s, ip_allowlist: ['10.10.0.0/16', '10.10.0.0/16'] }, defaults: settings() }))
    await open(LoginPolicy)
    await fill('允许登录的 IP 段', '10.10.0.0/16\n10.10.3.5/16')
    await click('button', '保存设置')
    await click('.el-message-box button', '确认修改')
    await shows('登录与密码策略已保存')
    expect([(byText('textarea', '允许登录的 IP 段') as HTMLTextAreaElement).value, saveOff()]).toEqual(['10.10.0.0/16', true])
    on('PUT /admin/settings/login', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { ip_allowlist: 'invalid' } })
    })
    await fill('最短长度', '12')
    await click('button', '保存设置')
    await vi.waitFor(() => expect(document.querySelector('.wide .el-form-item__error')?.textContent).toContain('有的不是 IP 地址或 IP 段，没有保存'))
  })

  it('恢复默认：现在就是默认设置时照实说', async () => {
    on('GET /admin/settings/login', () => ({ settings: settings({ ip_allowlist: [] }), defaults: settings({ ip_allowlist: [] }) }))
    await open(LoginPolicy)
    await click('button', '恢复默认')
    await shows('现在就是默认设置')
    expect((byText('button', '保存设置') as HTMLButtonElement).disabled).toBe(true)
  })

  it('恢复默认：只填进表单，保存时确认不再限制 IP', async () => {
    await open(LoginPolicy)
    await click('button', '恢复默认')
    expect(sent('PUT /admin/settings/login')).toHaveLength(0)
    await click('button', '保存设置')
    expect(box()).toContain('不再限制登录的 IP？')
    await click('.el-message-box button', '确认修改')
    expect(sent('PUT /admin/settings/login')).toEqual([settings({ ip_allowlist: [] })])
  })
})

describe('IP 段和设置的转换', () => {
  it('地址、IPv4 段、IPv6 段都认，写错的不认', () => {
    for (const v of ['10.10.3.21', '10.10.0.0/16', '0.0.0.0/0', 'fd00::/8', '::1', '::ffff:10.0.0.1', '::ffff:10.0.0.0/104', '::ffff:a00:0/96', '::ffff:0:0:0/64']) expect([v, isIpRange(v)]).toEqual([v, true])
    for (const v of ['10.10.3', '256.1.1.1', '10.10.0.0/33', '10.10.0.0/08', '10.10.0.0/', '1.2.3.4/16/8', 'fd00::/129', '::1]/x', '10.10.0.0-10.10.0.9', 'pc-1', '01.2.3.4', '::ffff:10.0.0.0/95', '::FFFF:10.0.0.0/8', '::ffff:a00:0/8', '0:0:0:0:0:ffff:a00:0/8']) expect([v, isIpRange(v)]).toEqual([v, false])
    expect(splitIps(' 10.0.0.1，10.0.0.2\r\n10.0.0.1 ')).toEqual(['10.0.0.1', '10.0.0.2'])
    expect(ipsProblem(Array.from({ length: 101 }, (_, i) => `10.0.0.${i}`).join('\n'))).toBe('最多 100 条，现在有 101 条')
  })

  it('转成表单再转回去不变', () => {
    const s = settings({ password: { min_length: 10, rules: ['char_classes'], min_char_classes: 2, lock_threshold: 3, lock_duration: 300, force_change_after_reset: false } })
    expect(toSettings(toForm(s))).toEqual(s)
  })
})
