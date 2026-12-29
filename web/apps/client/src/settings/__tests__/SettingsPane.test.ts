/** 个人设置 · 个人资料：签名、分机改了还没保存时，本人资料随通讯录换了新对象也不清掉。 */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import type { OrgContact } from '@im/protocol'
import { contact, track } from '../../test/support'

const h = vi.hoisted(() => ({ save: vi.fn(), password: vi.fn() }))
vi.mock('../../client', () => ({ APP_VERSION: '0', im: { state: 'online', onStateChange: () => () => {}, onRetry: () => () => {}, onPush: () => () => {}, api: { passwordPolicy: () => new Promise(() => {}) }, rest: { resolveUrl: (p: string) => p } } }))
vi.mock('../../im/session', async () => {
  const { computed, ref, shallowRef } = await import('vue')
  return {
    avatarOf: () => undefined, book: { dept: () => undefined }, bookTick: computed(() => 0), changePassword: h.password, connection: ref('online'), connectionLabel: computed(() => '已连接'),
    meProfile: shallowRef(), saveProfile: h.save, settingsSection: ref('profile'), uploadMyAvatar: vi.fn(),
  }
})

const { meProfile, settingsSection } = (await import('../../im/session')) as unknown as { meProfile: { value: OrgContact }; settingsSection: { value: string } }
const { default: SettingsPane } = await import('../SettingsPane.vue')

const mine = (signature: string, extension: string) => (meProfile.value = contact({ id: 9, display_name: '王强', signature, extension }))
async function open() {
  const w = track(mount(SettingsPane, { attachTo: document.body, global: { stubs: { MyPresence: true } } }))
  await flushPromises()
  const input = (label: string) => w.get<HTMLInputElement>(`input[aria-label="${label}"]`)
  const values = () => [input('个性签名').element.value, input('分机').element.value]
  const button = (text: string) => w.findAll('.bar button').find((b) => b.text() === text)
  return { input, values, button }
}

beforeEach(() => {
  h.save.mockReset()
  mine('原来的', '8001')
})

it('没改过的跟着服务端变；改了没保存的留着，点“撤销”换成最新的', async () => {
  const { input, values, button } = await open()
  mine('新的', '8002')
  await flushPromises()
  expect([values(), button('保存')]).toEqual([['新的', '8002'], undefined])
  await input('个性签名').setValue('写了一半')
  mine('新的', '8002') // 别人的资料变了，内容相同的新对象
  await flushPromises()
  expect([values(), !!button('保存')]).toEqual([['写了一半', '8002'], true])
  mine('别处改的', '8003')
  await flushPromises()
  expect(values()).toEqual(['写了一半', '8003'])
  await input('分机').setValue('90') // 改了分机没保存，也一样
  mine('别处改的', '8004')
  await flushPromises()
  expect(values()).toEqual(['写了一半', '90'])
  await button('撤销')!.trigger('click')
  expect([values(), button('保存')]).toEqual([['别处改的', '8004'], undefined])
})

it('首尾带空格保存：存下去掉空格的，“保存”随后消失；没存成的留着', async () => {
  const { input, values, button } = await open()
  await input('个性签名').setValue(' 在三楼 ')
  h.save.mockResolvedValueOnce(false).mockImplementation(async (req: { signature: string; extension: string }) => !!mine(req.signature, req.extension))
  await button('保存')!.trigger('click')
  await flushPromises()
  expect(values()).toEqual([' 在三楼 ', '8001'])
  await button('保存')!.trigger('click')
  await flushPromises()
  expect([values(), button('保存')]).toEqual([['在三楼', '8001'], undefined])
})

it('改密码：结果回来前连按回车只提交一次；按住不放的不算，松开再按才再提交', async () => {
  settingsSection.value = 'password'
  const w = track(mount(SettingsPane, { attachTo: document.body, global: { stubs: { MyPresence: true } } }))
  const boxes = w.findAll('input[type="password"]')
  for (const [i, v] of ['旧的', 'New-1234', 'New-1234'].entries()) await boxes[i]!.setValue(v)
  let done = (_: boolean): void => undefined
  h.password.mockReturnValue(new Promise((r) => (done = r)))
  const enter = (repeat = false) => boxes[2]!.trigger('keydown', { key: 'Enter', repeat })
  for (let i = 0; i < 3; i++) await enter()
  expect(h.password).toHaveBeenCalledTimes(1)
  done(false)
  await flushPromises()
  await enter(true)
  expect(h.password).toHaveBeenCalledTimes(1)
  await enter()
  expect(h.password).toHaveBeenCalledTimes(2)
  settingsSection.value = 'profile'
})

it('快捷键：在浏览器里两个全局快捷键都写明桌面端提供', async () => {
  settingsSection.value = 'keys'
  const w = track(mount(SettingsPane, { global: { stubs: { MyPresence: true } } }))
  await flushPromises()
  expect(w.findAll('.prow .pl small').slice(0, 2).map((s) => s.text())).toEqual(['框选后可标注，直接发到当前会话 · 桌面端提供', '桌面端提供'])
  settingsSection.value = 'profile'
})

it('关于：有版本号和服务器；自动更新做好以前没有“检查更新”', async () => {
  settingsSection.value = 'about'
  try {
    const w = track(mount(SettingsPane, { attachTo: document.body, global: { stubs: { MyPresence: true } } }))
    await flushPromises()
    expect(w.text()).toContain('当前版本')
    expect(w.text()).not.toContain('检查更新')
  } finally {
    settingsSection.value = 'profile'
  }
})
