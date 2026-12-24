import { mount } from '@vue/test-utils'
import { appView, type AppView } from '@im/core'
import { describe, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ load: vi.fn() }))
vi.mock('../../im/images', () => ({ imageEntry: () => undefined, loadImage: h.load }))

const { default: AppCard } = await import('../AppCard.vue')
const mountCard = (kind: string, content: unknown) =>
  track(mount(AppCard, { props: { view: appView(kind, content) as Exclude<AppView, { kind: 'markdown' }>, from: '巡检脚本' } }))

describe('应用卡片', () => {
  it('标题、状态色、字段、来源；点按钮把地址交出去', async () => {
    const w = mountCard('card', {
      title: '磁盘使用率超过 90%',
      status: { text: '严重', tone: 'bad' },
      fields: [{ label: '主机', value: 'db-01' }, { label: '说明', value: '<img src=x onerror=alert(1)>' }],
      buttons: [{ text: '查看详情', url: 'https://monitor.example.local/1' }, { text: '坏的', url: 'javascript:alert(1)' }],
    })
    expect(w.get('.st').classes()).toContain('s-bad')
    expect(w.findAll('dt').map((x) => x.text())).toEqual(['主机', '说明'])
    expect(w.findAll('dd')[1]!.text()).toBe('<img src=x onerror=alert(1)>')
    expect(w.find('img').exists()).toBe(false)
    expect(w.get('.acf').text()).toContain('来自 巡检脚本')
    const links = w.findAll('a')
    expect(links.map((a) => [a.attributes('href'), a.attributes('title')])).toEqual([['https://monitor.example.local/1', 'https://monitor.example.local/1']])
    expect(links[0]!.attributes()).toMatchObject({ target: '_blank', rel: 'noopener noreferrer' })
    await links[0]!.trigger('click')
    expect(w.emitted('open')![0]![1]).toBe('https://monitor.example.local/1')
  })

  it('没有状态、字段、按钮的卡片只有标题和来源', () => {
    const w = mountCard('card', { title: '演练通知' })
    expect(w.text()).toBe('演练通知来自 巡检脚本')
  })

  it('链接：标题、描述、打开链接；有配图时去取缩略图，取到前不占位置', () => {
    const w = mountCard('link', { title: '值班表', desc: '12 月', url: 'https://a.example.local/', image: { id: 7 } })
    expect(w.get('.lkt').text()).toBe('值班表12 月')
    expect(w.get('a').text()).toBe('打开链接')
    expect(h.load).toHaveBeenCalledWith('thumb', 7)
    expect(w.find('img').exists()).toBe(false)
  })
})
