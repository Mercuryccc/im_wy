import { describe, expect, it } from 'vitest'
import { appCopyText, appView } from './app-content'

const card = {
  title: '数据库主机磁盘使用率超过 90%',
  status: { text: '严重', tone: 'bad' },
  fields: [{ label: '主机', value: 'db-01' }, { label: '指标', value: '92%' }],
  buttons: [{ text: '查看详情', url: 'https://monitor.example.local/alert/123' }],
}

describe('应用消息的显示数据', () => {
  it('卡片：标题、状态、字段、按钮；不认识的状态色按中性', () => {
    expect(appView('card', card)).toEqual({
      kind: 'card', title: card.title, status: { text: '严重', tone: 'bad' }, fields: card.fields, buttons: [{ text: '查看详情', href: 'https://monitor.example.local/alert/123' }],
    })
    expect(appView('card', { title: 'a', status: { text: 'b', tone: 'neutral' } })).toMatchObject({ status: { tone: 'neu' }, fields: [], buttons: [] })
    expect(appView('card', { title: 'a', status: { text: 'b', tone: 'toString' } })).toMatchObject({ status: { tone: 'neu' } })
    expect(appView('card', { title: 'a', status: { text: '', tone: 'ok' } })).toMatchObject({ status: undefined })
  })

  it('按钮最多 3 个，地址不是 http、https 的不显示', () => {
    const buttons = ['javascript:alert(1)', 'https://a.cn', '/notices/1', 'https://b.cn', 'http://c.cn', 'https://d.cn'].map((url, i) => ({ text: `${i}`, url }))
    expect(appView('card', { title: 'a', buttons })).toMatchObject({ buttons: [{ text: '1', href: 'https://a.cn/' }, { text: '3', href: 'https://b.cn/' }, { text: '4', href: 'http://c.cn/' }] })
  })

  it('链接：地址不能用时只显示文字', () => {
    expect(appView('link', { title: '值班表', desc: '12 月', url: 'https://a.cn/x', image: { id: 7 } })).toEqual({ kind: 'link', title: '值班表', desc: '12 月', href: 'https://a.cn/x', imageId: 7 })
    expect(appView('link', { title: '值班表', url: 'file:///c:/x' })).toEqual({ kind: 'link', title: '值班表', desc: '', href: undefined, imageId: undefined })
  })

  it('缺字段、类型不对的不报错；其他类型的消息没有', () => {
    expect(appView('card', { fields: [null, { label: 1 }], buttons: 'x', status: 3 })).toEqual({ kind: 'card', title: '卡片', status: undefined, fields: [{ label: '', value: '' }], buttons: [] })
    expect(appView('link', {})).toMatchObject({ title: '链接', href: undefined })
    expect(appView('markdown', { text: null })).toEqual({ kind: 'markdown', text: '' })
    expect([appView('text', { text: 'a' }), appView('card', undefined)]).toEqual([undefined, undefined])
  })

  it('复制的文字', () => {
    expect(appCopyText(appView('card', card)!)).toBe('【严重】数据库主机磁盘使用率超过 90%\n主机：db-01\n指标：92%')
    expect(appCopyText(appView('markdown', { title: 't', text: '**a**' })!)).toBe('**a**')
    expect(appCopyText(appView('link', { title: '值班表', url: 'https://a.cn/x' })!)).toBe('值班表\nhttps://a.cn/x')
  })
})
