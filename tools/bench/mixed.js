// k6 脚本：500 人各两个终端，同时聊天、上报已读、搜索、传文件、用 AI，和真实的一天一样混在一起。由 mixed.sh 运行。
// 单独一项一项压的见 chat.js、search.js 和 bench ai；这里看它们互相影响多少，时间长了有没有出错、掉线。
import { randomBytes, sha256 } from 'k6/crypto'
import { SharedArray } from 'k6/data'
import exec from 'k6/execution'
import http from 'k6/http'
import { Counter, Trend } from 'k6/metrics'
import { WebSocket } from 'k6/websockets'

const load = () => JSON.parse(open('/data/devices.json'))
const devices = new SharedArray('devices', load)
// 会话 ID → 在里面的人，发文件时挑一个人来下载
const members = new SharedArray('members', () => {
  const out = []
  for (const d of load()) for (const c of d.convs) (out[c.id] = out[c.id] || new Set()).add(d.user)
  return Array.from(out, (users) => [...(users || [])])
})

const num = (name, fallback) => Number(__ENV[name] || fallback)
const SECONDS = num('SECONDS', 600)
// 每个终端平均多少秒做一次；1000 个终端时 20 就是每秒 50 次。0 是不做
const SEND_EVERY = num('SEND_EVERY', 20)
const SEARCH_EVERY = num('SEARCH_EVERY', 200)
const FILE_EVERY = num('FILE_EVERY', 1000)
const FILE_KB = num('FILE_KB', 512)
const NOTICE_EVERY = num('NOTICE_EVERY', 10) // 500 人的群里多少秒来一条通知，半数终端开着这个群，收到就上报已读
const AI_USERS = num('AI_USERS', 40) // 多少人在用写作辅助，一次写完歇 AI_PAUSE 秒再来
const AI_PAUSE = num('AI_PAUSE', 10)
const QUIET = 20 // 最后几秒不再发起新的，等手上的做完
const BIG = 1 // 全体成员的群
const BACKOFF = [1, 2, 3, 5, 5] // 断开后隔几秒重连，和 web/packages/core/src/ws.ts 一样
const WORDS = ['我们', '今天', '可以', '我', '会', '电', '我们 会议', '今天 服务器', '投影仪', '年度工作会议', '防火墙', '发票', '机房', '合同']

const trend = (name) => new Trend(name, true)
const took = { ack: trend('ack'), push: trend('push'), mark: trend('mark'), search: trend('search'), fresh: trend('fresh'), upload: trend('upload'), download: trend('download'), first: trend('ai_first') }
// 挂几个小时时另外比一比开头和最后各一成时间里的延迟，看有没有越来越慢
const LONG = SECONDS >= 3600
const ends = LONG ? { head: trend('push_head'), tail: trend('push_tail'), searchHead: trend('search_head'), searchTail: trend('search_tail') } : null
const speed = new Trend('ai_speed')
const count = Object.fromEntries(['sent', 'acked', 'expected', 'pushed', 'dropped', 'broad', 'degraded'].map((n) => [n, new Counter(n)]))
const KINDS = { conn: '连接', msg: '消息', mark: '上报已读', search: '搜索', fresh: '新消息没搜到', upload: '上传', download: '下载', ai: 'AI' }
const failed = Object.fromEntries(Object.keys(KINDS).map((k) => [k, new Counter(`failed_${k}`)]))

export const options = {
  scenarios: { all: { executor: 'per-vu-iterations', vus: devices.length, iterations: 1, maxDuration: `${SECONDS + 120}s` } },
  summaryTrendStats: ['count', 'med', 'p(5)', 'p(95)', 'p(99)', 'max'],
}

const pick = (list) => list[Math.floor(Math.random() * list.length)]
const chance = (every) => every > 0 && Math.random() < 1 / every // 每秒问一次
const hex = (n) => Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('')
function uuid7() {
  const t = Date.now().toString(16).padStart(12, '0')
  return `${t.slice(0, 8)}-${t.slice(8)}-7${hex(3)}-8${hex(3)}-${hex(12)}`
}

export default function () {
  const index = exec.vu.idInTest
  const me = devices[index - 1]
  const first = index % 2 === 1 // 每人的第一个终端
  const watching = first ? BIG : me.convs.length > 0 ? pick(me.convs).id : 0
  const until = Date.now() + SECONDS * 1000
  let shown = 0
  const fail = (kind, why) => {
    failed[kind].add(1)
    if (shown++ < 3) console.error(`${KINDS[kind]}：${why}`)
  }

  const api = async (method, path, body, extra) => {
    const chunk = body instanceof ArrayBuffer
    const headers = { Authorization: `Bearer ${me.token}`, 'Content-Type': chunk ? 'application/octet-stream' : 'application/json' }
    if (chunk) headers['X-Chunk-SHA256'] = sha256(body, 'hex')
    return http.asyncRequest(method, `http://${__ENV.ADDR}/api/v1${path}`, chunk || !body ? body : JSON.stringify(body), { headers, timeout: '60s', ...extra })
  }
  const must = (res, status) => {
    if (res.status !== status) throw new Error(`${res.request.method} 返回 ${res.status || res.error}：${String(res.body).slice(0, 200)}`)
    return res
  }
  const compare = (head, tail, ms) => {
    const left = (until - Date.now()) / 1000
    if (LONG && left > SECONDS * 0.9) ends[head].add(ms)
    if (LONG && left < SECONDS * 0.1) ends[tail].add(ms)
  }
  // 做一件事，出错只记下来，不影响别的
  const run = (kind, work) => work().catch((e) => fail(kind, e.message || e))

  // ---- 长连接：认证、心跳、断开重连 ----

  let ws = null
  let online = false
  let tries = 0
  let nextId = 1
  let waiting = new Map() // 请求 ID → 帧的种类、发出时间和应收到推送的连接数

  const request = (t, d, extra) => {
    const id = nextId++
    waiting.set(id, { t, at: Date.now(), ...extra })
    try {
      ws.send(JSON.stringify({ t, id, d }))
    } catch {
      online = false // 刚断开、还没收到 close
    }
  }

  const connect = () => {
    const sock = new WebSocket(`ws://${__ENV.ADDR}/ws`)
    let ended = false
    ws = sock
    sock.addEventListener('open', () =>
      sock.send(JSON.stringify({ t: 'auth', id: 0x7fffffff, d: { token: me.token, device_id: me.device, client_version: '1.0.0' } })),
    )
    sock.addEventListener('message', (e) => receive(JSON.parse(e.data), Date.now()))
    const end = () => {
      if (ended) return // 连不上时 error 和 close 可能都来
      ended = true
      if (Date.now() >= until) return
      if (online) count.dropped.add(1)
      else fail('conn', '连不上')
      online = false
      for (const w of waiting.values()) if (w.t === 'msg.send') fail('msg', '断开时还没确认')
      waiting = new Map()
      const wait = BACKOFF[Math.min(tries++, BACKOFF.length - 1)] * 1000 + Math.floor(Math.random() * 400)
      if (Date.now() + wait < until) setTimeout(connect, wait)
    }
    sock.addEventListener('close', end)
    sock.addEventListener('error', end)
  }

  const receive = (f, now) => {
    if (f.t === 'msg.push') return onMessage(f.d, now)
    if (f.t === 'ai.delta') return onAI(f.d, now)
    if (f.t !== 'res') return
    if (f.id === 0x7fffffff) {
      if (!f.ok) return fail('conn', `认证 ${f.err.code}`)
      online = true
      tries = 0
      if (watching) request('conv.watch', { conv_id: watching })
      return
    }
    const w = waiting.get(f.id)
    waiting.delete(f.id)
    if (!f.ok) return fail(w.t === 'msg.send' ? 'msg' : 'mark', `${w.t} ${f.err.code}`)
    if (w.t === 'read.mark') took.mark.add(now - w.at)
    if (w.t !== 'msg.send') return
    count.acked.add(1)
    count.expected.add(w.expect)
    took.ack.add(now - w.at)
  }

  // ---- 聊天、已读 ----

  const send = (conv, expect, kind, content) => {
    const id = uuid7()
    count.sent.add(1)
    request('msg.send', { id, conv_id: conv, kind, content }, { expect })
    return id
  }
  const talk = (conv, expect, words) => send(conv, expect, 'text', { text: `${Date.now()}|${words}` })

  const onMessage = (m, now) => {
    count.pushed.add(1)
    if (m.kind === 'text') {
      const ms = now - Number(m.content.text.split('|')[0])
      took.push.add(ms)
      compare('head', 'tail', ms)
    }
    if (m.kind === 'file' && first) {
      const [, to, sum] = m.content.file.name.split(/[ .]/) // “压测 收件人 校验和.bin”
      if (Number(to) === me.user) run('download', () => download(m.content.file, sum))
    }
    if (m.conv_id === watching) mark(m.seq)
  }

  // 开着的会话来了消息，等 1 秒再上报，期间又来的合成一次，和客户端一样（web/packages/core/src/sync.ts 的 markRead）
  let top = 0
  let marking = false
  const mark = (seq) => {
    top = Math.max(top, seq)
    if (marking) return
    marking = true
    setTimeout(() => {
      marking = false
      if (online) request('read.mark', { conv_id: watching, read_seq: top })
    }, 1000)
  }

  // ---- 搜索 ----

  const find = async (q, conv, files) => {
    const res = await api('GET', `/search/${files ? 'files?scope=space&' : 'messages?'}q=${encodeURIComponent(q)}${conv ? `&conv_id=${conv}` : ''}`)
    if (res.status === 422) count.broad.add(1) // “结果过多，请缩小范围”，用时照样算
    else if (must(res, 200).json('degraded')) count.degraded.add(1) // 3 秒没等到 Elasticsearch，退回 MySQL：结果照样给出，是慢，不是出错
    return res
  }
  const search = async () => {
    const files = Math.random() < 0.2
    const conv = !files && Math.random() < 0.25 && me.convs.length > 0 ? pick(me.convs).id : 0
    const ms = (await find(pick(WORDS), conv, files)).timings.duration
    took.search.add(ms)
    compare('searchHead', 'searchTail', ms)
  }
  // 第一个终端隔一阵发一条带特别的词的消息，看多久搜得到。每人每秒最多搜 5 次
  let probing = false
  const probe = async () => {
    const conv = me.convs[0]
    const word = `x${hex(11)}`
    const at = Date.now()
    const id = talk(conv.id, conv.expect, `新消息 ${word}`)
    while (Date.now() - at < 15000) {
      await new Promise((ok) => setTimeout(ok, 300))
      const res = await find(word, conv.id, false)
      if (res.json('degraded')) continue // 是在 MySQL 里找到的，索引里不一定有
      if ((res.json('items') || []).some((x) => x.message.id === id)) return took.fresh.add(Date.now() - at)
    }
    fail('fresh', '15 秒还没搜到')
  }

  // ---- 文件：传一份发到会话里，由会话里的一个人下载，核对内容 ----

  const upload = async () => {
    const conv = pick(me.convs)
    const others = members[conv.id].filter((u) => u !== me.user)
    if (others.length === 0) return
    const data = randomBytes(FILE_KB * 1024)
    const sum = sha256(data, 'hex')
    const at = Date.now()
    const want = { name: `压测 ${pick(others)} ${sum}.bin`, size: data.byteLength, sha256: sum, purpose: 'chat', conv_id: conv.id }
    const path = `/files/uploads/${must(await api('POST', '/files/uploads', want), 201).json('upload_id')}`
    must(await api('PUT', `${path}/chunks/0`, data), 200)
    const id = must(await api('POST', `${path}/complete`), 200).json('file.id')
    took.upload.add(Date.now() - at)
    if (online) send(conv.id, conv.expect, 'file', { file: { id } })
  }
  const download = async (file, sum) => {
    const at = Date.now()
    const res = must(await api('GET', `/files/${file.id}/download`, null, { responseType: 'binary' }), 200)
    took.download.add(Date.now() - at)
    if (sha256(res.body, 'hex') !== sum) throw new Error('下载的内容和上传的不一样')
  }

  // ---- AI 写作辅助，结果从 ai.delta 推送里看 ----

  const asks = first && index <= 2 * AI_USERS
  let nextAsk = Date.now() + (10 + Math.random() * 20) * 1000
  let ai = null
  const ask = async () => {
    ai = { at: Date.now(), seen: 0, early: 0, chars: 0 }
    const body = { scene: 'chat', action: 'expand', text: '放假七天，各部门排好值班，离开前关好水电和门窗。', instruction: '写成约 300 字的通知' }
    try {
      must(await api('POST', '/ai/writing', body), 200)
    } catch (e) {
      answered(Date.now())
      throw e
    }
  }
  const answered = (now) => {
    ai = null
    nextAsk = now + AI_PAUSE * 1000
  }
  const onAI = (d, now) => {
    if (!ai) return
    ai.chars += Array.from(d.text || '').length
    if (ai.chars > 0 && !ai.seen) {
      Object.assign(ai, { seen: now, early: ai.chars })
      took.first.add(now - ai.at)
    }
    if (d.state === 'queued' || d.state === 'streaming') return
    if (d.state !== 'done') fail('ai', `${d.state} ${JSON.stringify(d.err)}`)
    else if (now > ai.seen) speed.add(((ai.chars - ai.early) * 1000) / (now - ai.seen))
    answered(now)
  }

  // ---- 每秒看一次该做什么 ----

  let ticks = Math.floor(Math.random() * 25)
  const tick = () => {
    const now = Date.now()
    if (now >= until) {
      clearInterval(timer)
      if (online) ws.close()
      else fail('conn', '结束时不在线')
      return
    }
    if (online && ++ticks % 25 === 0) ws.send('{"t":"ping"}')
    if (ai && now - ai.at > 60000) {
      fail('ai', '60 秒还没写完')
      answered(now)
    }
    if (!online || now < until - (SECONDS - 10) * 1000 || now > until - QUIET * 1000) return // 开场 10 秒等大家都连上
    if (me.convs.length > 0) {
      if (chance(SEND_EVERY)) {
        const c = pick(me.convs)
        talk(c.id, c.expect, '我们今天下午开会，请大家带上材料')
      }
      if (chance(FILE_EVERY)) run('upload', upload)
    }
    if (index === 10 && ticks % NOTICE_EVERY === 0) talk(BIG, devices.length - 1, '请大家看一下这条通知')
    if (index === 1 && SEARCH_EVERY > 0 && !probing && ticks % 15 === 0) {
      probing = true
      run('fresh', probe).then(() => (probing = false))
    } else if (index > 2 && chance(SEARCH_EVERY)) run('search', search)
    if (asks && !ai && now > nextAsk) run('ai', ask)
  }
  let timer = 0
  setTimeout(() => {
    connect()
    timer = setInterval(tick, 1000)
  }, Math.random() * 5000) // 开场在 5 秒内陆续连上
}

export function handleSummary(data) {
  const value = (m) => (data.metrics[m] ? data.metrics[m].values : { count: 0 })
  const ms = (v) => (v === undefined ? '—' : `${Math.round(v)} 毫秒`)
  // 机器太慢时，“达标”“**不达标**”由 bench judge 换成“没有判定”；写了原因的，机器再慢也算不达标，见 score.go
  let speed = '达标'
  const grade = (good, why) => {
    const text = good ? '达标' : why ? `**不达标，${why}**` : '**不达标**'
    if (!good && !speed.includes('，')) speed = text
    return text
  }
  const row = (label, m, limit, stat = 'p(95)') => {
    const v = value(m)
    const top = Math.max(limit, 3000)
    const why = !v.count ? '没有测到' : v['p(95)'] >= top ? `P95 到了 ${top / 1000} 秒` : ''
    const verdict = limit ? `${stat === 'max' ? '最长' : 'P95'} < ${limit / 1000} 秒：${grade(v.count > 0 && v[stat] < limit, why)}` : ''
    return `| ${label} | ${v.count} | ${ms(v.med)} | ${ms(v['p(95)'])} | ${ms(v['p(99)'])} | ${ms(v.max)} | ${verdict} |`
  }
  const n = (m) => value(m).count || 0
  const rows = [
    row('消息：发出到收到确认', 'ack', 1000),
    row('消息：发出到对方收到', 'push', 1000),
    row('上报已读到确认', 'mark', 1000),
    ...(SEARCH_EVERY > 0 ? [row('搜索', 'search', 1000), row('新消息发出到搜得到', 'fresh', 5000, 'max')] : []),
    row(`上传 ${FILE_KB} KB，三个请求合计`, 'upload'),
    row(`下载 ${FILE_KB} KB`, 'download'),
    ...(AI_USERS > 0 ? [row('AI 出第一个字', 'ai_first', 3000)] : []),
    ...(LONG ? [row('对方收到，开头一成时间', 'push_head'), row('对方收到，最后一成时间', 'push_tail', 1000)] : []),
    ...(LONG && SEARCH_EVERY > 0 ? [row('搜索，开头一成时间', 'search_head'), row('搜索，最后一成时间', 'search_tail', 1000)] : []),
  ]
  const errors = Object.keys(KINDS).map((k) => [KINDS[k], n(`failed_${k}`)])
  const all = n('acked') === n('sent') && n('pushed') === n('expected')
  const clean = all && n('dropped') === 0 && errors.every(([, x]) => x === 0)
  const slow = value('ai_speed')['p(5)']
  return {
    stdout: [
      '| 项目 | 次数 | P50 | P95 | P99 | 最长 | 要求 |\n| --- | --- | --- | --- | --- | --- | --- |',
      ...rows,
      '',
      `- 发出 ${n('sent')} 条、确认 ${n('acked')} 条；应收到推送 ${n('expected')} 次，实际 ${n('pushed')} 次；中途掉线 ${n('dropped')} 次`,
      `- 出错：${errors.map(([k, x]) => `${k} ${x}`).join('，')}；搜索“结果过多” ${n('broad')} 次`,
      ...(SEARCH_EVERY > 0 ? [`- 会话内搜索没等到 Elasticsearch、退回 MySQL ${n('degraded')} 次；应为 0：${grade(n('degraded') === 0)}`] : []),
      ...(AI_USERS > 0 ? [`- AI 输出速度：95% 的不低于每秒 ${Math.round(slow)} 字；≥ 15 字：${grade(slow >= 15, '不到 15 字')}`] : []),
      `- 没丢、没有出错、没有掉线：${clean ? '达标' : '**不达标**'}`,
      `- 快慢合起来：${speed}\n`,
    ].join('\n'),
  }
}
