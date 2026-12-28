// k6 脚本：经真实的 imserver 搜索（docs/api/http/search.md），同时量新消息从发出到搜得到的时间。由 server.sh 运行。
// 只是同一台小机器上的基线，用来发现变慢；验收以测试服务器上的 4000 万条为准（search.sh）。
import { SharedArray } from 'k6/data'
import http from 'k6/http'
import { sleep } from 'k6'
import { Counter, Trend } from 'k6/metrics'
import { WebSocket } from 'k6/websockets'

const devices = new SharedArray('devices', () => JSON.parse(open('/data/devices.json')))
const API = `http://${__ENV.ADDR}/api/v1/search/`
const PROBES = 20 // 抽查的新消息条数

const kinds = {
  高频词: () => ['我们', '今天', '已经', '可以', '大家'],
  单字: () => ['我', '好', '会', '电', '章'],
  两个词: () => ['我们 会议', '今天 服务器', '我们 数据库'],
  词: () => ['投影仪', '年度工作会议', '防火墙', '发票', '机房'],
  会话内: () => ['会议', '我们', '合同'],
  文件正文: () => ['会议', '投影仪', '我们 合同'],
}
const names = Object.keys(kinds)
const took = names.map((_, i) => new Trend(`took_${i}`, true)) // 指标名只能用英文
const httpAll = new Trend('http_all', true) // 全部查询的 HTTP 用时
const whole = new Trend('whole', true) // 一次查询从开始到结束，含脚本自己的用时；明显长于上一项就是压测端慢
const fresh = new Trend('fresh', true)
const tooBroad = new Counter('too_broad')
const failed = new Counter('search_failed')
const degraded = new Counter('degraded') // 会话内搜索 3 秒没等到 Elasticsearch，退回 MySQL：结果照样给出，是慢，不是出错
const lost = new Counter('fresh_lost')

export const options = {
  scenarios: {
    search: { executor: 'constant-arrival-rate', exec: 'search', rate: 20, duration: '60s', preAllocatedVUs: 50, maxVUs: 100 },
    fresh: { executor: 'per-vu-iterations', exec: 'probe', vus: 1, iterations: PROBES, maxDuration: '3m' },
  },
  summaryTrendStats: ['count', 'med', 'p(95)', 'p(99)', 'max'],
}

const pick = (list) => list[Math.floor(Math.random() * list.length)]
// 时间到了以后 k6 只再等 30 秒，卡住的查询要在那之前超时，算进失败；中途被掐掉的哪里都不计
const get = (token, q, conv, path = 'messages?') =>
  http.get(`${API}${path}q=${encodeURIComponent(q)}${conv ? `&conv_id=${conv}` : ''}`, { headers: { Authorization: `Bearer ${token}` }, timeout: '20s' })

export function search() {
  const began = Date.now()
  const i = Math.floor(Math.random() * names.length)
  // 第一个人的两个终端留给 probe，每人每秒最多 5 次。只按下标取一个：SharedArray 每取一个元素都要重新解析，
  // 先 slice 就是每次查询解析全部 1000 个终端，CPU 会被压测脚本自己占满。
  const me = devices[2 + Math.floor(Math.random() * (devices.length - 2))]
  const inConv = names[i] === '会话内' && me.convs.length > 0
  const res = get(me.token, pick(kinds[names[i]]()), inConv ? pick(me.convs).id : 0, names[i] === '文件正文' ? 'files?scope=space&' : undefined)
  if (res.status === 422) tooBroad.add(1) // “结果过多，请缩小范围”，用时照样算
  else if (res.status !== 200) return failed.add(1)
  else if (inConv && res.json('degraded')) degraded.add(1)
  took[i].add(res.timings.duration)
  httpAll.add(res.timings.duration)
  whole.add(Date.now() - began)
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
  const none = (...counters) => counters.every((m) => value(m).count === 0)
  const clean = value('fresh').count === PROBES && none('search_failed', 'fresh_lost')
  // 写法和 mixed.js 一样：机器太慢时由 bench judge 换成“没有判定”，写了原因的照样不达标，见 score.go
  const slowest = Math.max(...names.map((_, i) => value(`took_${i}`)['p(95)']))
  const why = !(slowest >= 0) ? '没有测到' : slowest >= 3000 ? '到了 3 秒' : value('fresh')['p(95)'] >= 5000 ? '新消息的 P95 到了 5 秒' : ''
  // 没发出去的，是前面的查询都没做完，压测端排不下了
  const fast = slowest < 1000 && value('fresh').max < 5000 && none('degraded', 'dropped_iterations')
  const speed = why ? `**不达标，${why}**` : fast ? '达标' : '**不达标**'
  return {
    stdout: [
      '| 查询 | 次数 | P50 | P95 | P99 | 最长 |\n| --- | --- | --- | --- | --- | --- |',
      ...names.map((n, i) => row(n, value(`took_${i}`))),
      row('全部查询', value('http_all')),
      row('全部查询，加上压测脚本自己的用时', value('whole')),
      row('新消息发出到搜得到', value('fresh')),
      '',
      `- “结果过多” ${value('too_broad').count} 次，会话内退回 MySQL ${value('degraded').count} 次，没发出去的查询 ${value('dropped_iterations').count} 次；失败 ${value('search_failed').count} 次，没搜到的新消息 ${value('fresh_lost').count} 条`,
      `- 没丢、没有出错：${clean ? '达标' : '**不达标**'}`,
      `- 快慢（每一种查询 P95 < 1 秒，没有退回 MySQL 和没发出去的，新消息 5 秒内搜到）：${speed}\n`,
    ].join('\n'),
  }
}
