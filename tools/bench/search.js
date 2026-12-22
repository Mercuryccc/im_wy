// k6 脚本：经真实的 imserver 搜索（docs/api/http/search.md），同时量新消息从发出到搜得到的时间。由 server.sh 运行。
// 只是同一台小机器上的基线，用来发现变慢；验收以测试服务器上的 4000 万条为准（search.sh）。
import { SharedArray } from 'k6/data'
import http from 'k6/http'
import { sleep } from 'k6'
import { Counter, Trend } from 'k6/metrics'
import { WebSocket } from 'k6/websockets'

const devices = new SharedArray('devices', () => JSON.parse(open('/data/devices.json')))
const API = `http://${__ENV.ADDR}/api/v1/search/messages`
const PROBES = 20 // 抽查的新消息条数

const kinds = {
  高频词: () => ['我们', '今天', '已经', '可以', '大家'],
  单字: () => ['我', '好', '会', '电', '章'],
  两个词: () => ['我们 会议', '今天 服务器', '我们 数据库'],
  词: () => ['投影仪', '年度工作会议', '防火墙', '发票', '机房'],
  会话内: () => ['会议', '我们', '合同'],
}
const names = Object.keys(kinds)
const took = names.map((_, i) => new Trend(`took_${i}`, true)) // 指标名只能用英文
const fresh = new Trend('fresh', true)
const tooBroad = new Counter('too_broad')
const failed = new Counter('search_failed')
const lost = new Counter('fresh_lost')

export const options = {
  scenarios: {
    search: { executor: 'constant-arrival-rate', exec: 'search', rate: 20, duration: '60s', preAllocatedVUs: 50, maxVUs: 100 },
    fresh: { executor: 'per-vu-iterations', exec: 'probe', vus: 1, iterations: PROBES, maxDuration: '3m' },
  },
  summaryTrendStats: ['count', 'med', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    ...Object.fromEntries(names.map((_, i) => [`took_${i}`, ['p(95)<1000']])),
    fresh: ['max<5000'],
    search_failed: ['count==0'],
    fresh_lost: ['count==0'],
    dropped_iterations: ['count==0'],
  },
}

const pick = (list) => list[Math.floor(Math.random() * list.length)]
const get = (token, q, conv) =>
  http.get(`${API}?q=${encodeURIComponent(q)}${conv ? `&conv_id=${conv}` : ''}`, { headers: { Authorization: `Bearer ${token}` } })

export function search() {
  const i = Math.floor(Math.random() * names.length)
  const me = pick(devices.slice(2)) // 第一个人留给 probe，每人每秒最多 5 次
  const inConv = names[i] === '会话内' && me.convs.length > 0
  const res = get(me.token, pick(kinds[names[i]]()), inConv ? pick(me.convs).id : 0)
  if (res.status === 422) tooBroad.add(1) // “结果过多，请缩小范围”，用时照样算
  else if (res.status !== 200 || (inConv && res.json('degraded'))) return failed.add(1)
  took[i].add(res.timings.duration)
}

const hex = (n) => Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('')

export function probe() {
  const me = devices[0]
  const conv = me.convs[0].id
  const t = Date.now().toString(16).padStart(12, '0')
  const id = `${t.slice(0, 8)}-${t.slice(8)}-7${hex(3)}-8${hex(3)}-${hex(12)}`
  const word = `x${hex(11)}`
  const ws = new WebSocket(`ws://${__ENV.ADDR}/ws`)
  let at = 0
  let ended = false
  ws.addEventListener('error', () => ended || lost.add(1))
  ws.addEventListener('open', () =>
    ws.send(JSON.stringify({ t: 'auth', id: 1, d: { token: me.token, device_id: me.device, client_version: '1.0.0' } })),
  )
  ws.addEventListener('message', (e) => {
    const f = JSON.parse(e.data)
    if (f.t !== 'res') return
    if (!f.ok) {
      ended = true
      lost.add(1)
      return ws.close()
    }
    if (f.id === 1) {
      at = Date.now()
      return ws.send(JSON.stringify({ t: 'msg.send', id: 2, d: { id, conv_id: conv, kind: 'text', content: { text: `新消息 ${word}` } } }))
    }
    ended = true
    let found = false
    while (!found && Date.now() - at < 15000) {
      const res = get(me.token, word, conv)
      found = res.status === 200 && !res.json('degraded') && (res.json('items') || []).some((x) => x.message.id === id)
      if (!found) sleep(0.25)
    }
    if (found) fresh.add(Date.now() - at)
    else lost.add(1)
    ws.close()
  })
}

export function handleSummary(data) {
  const value = (m) => (data.metrics[m] ? data.metrics[m].values : { count: 0 })
  const ms = (v) => (v === undefined ? '—' : `${Math.round(v)} 毫秒`)
  const row = (name, v) => `| ${name} | ${v.count || 0} | ${ms(v.med)} | ${ms(v['p(95)'])} | ${ms(v['p(99)'])} | ${ms(v.max)} |`
  const ok = value('fresh').count === PROBES && Object.values(data.metrics).every((m) => Object.values(m.thresholds || {}).every((x) => x.ok))
  return {
    stdout: [
      '| 查询 | 次数 | P50 | P95 | P99 | 最长 |\n| --- | --- | --- | --- | --- | --- |',
      ...names.map((n, i) => row(n, value(`took_${i}`))),
      row('新消息发出到搜得到', value('fresh')),
      '',
      `“结果过多” ${value('too_broad').count} 次，失败 ${value('search_failed').count} 次，没搜到的新消息 ${value('fresh_lost').count} 条，没发出去的查询 ${value('dropped_iterations').count} 次`,
      '',
      `每一种查询 P95 < 1 秒，新消息 5 秒内搜到：${ok ? '达标' : '**不达标**'}\n`,
    ].join('\n'),
  }
}
