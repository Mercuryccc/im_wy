// k6 脚本：1000 个终端连上真实的 imserver，按 docs/api/ws.md 认证、心跳、发消息；断开后按 1、2、3、5、5…… 秒
// 加随机抖动重连（和 web/packages/core/src/ws.ts 相同）。由 server.sh 运行。
//
// 设了 READ_CONV 时另外模拟“大群里同时上报已读”：每 10 个终端有 9 个打开着这个会话，第 10 个终端每 3 秒往里发一条，
// 打开着的收到就上报已读（最多 1 秒一次，和客户端一样）；没打开的不上报，也不应收到成员已读的变化。
//
// 每个终端结束时把原始数据打印成一行 JSON，由 bench chat-report 汇总：k6 自带的汇总按终端分不开，也比不出重连的先后。
import { SharedArray } from 'k6/data'
import exec from 'k6/execution'
import { WebSocket } from 'k6/websockets'

const load = () => JSON.parse(open(__ENV.DEVICES || '/data/devices.json'))
const devices = new SharedArray('devices', load)
const URL = __ENV.WS_URL
const SECONDS = Number(__ENV.SECONDS)
const SEND_EVERY = Number(__ENV.SEND_EVERY) // 每个终端平均多少秒发一条
const QUIET = 5 // 最后几秒不再发，等推送到齐
const BACKOFF = [1, 2, 3, 5, 5]
const READ_CONV = Number(__ENV.READ_CONV || 0)
const NOTICE = '请大家看一下这条通知' // 第 10 个终端发的那些
const opens = (i) => READ_CONV > 0 && i % 10 !== 0 // i 是第几个终端，从 1 起
const readers = new SharedArray('readers', () => [...new Set(load().filter((_, i) => opens(i + 1)).map((d) => d.user))])

export const options = {
  scenarios: {
    chat: { executor: 'per-vu-iterations', vus: devices.length, iterations: 1, maxDuration: `${SECONDS + 60}s` },
  },
}

const hex = (n) => Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('')
function uuid7() {
  const t = Date.now().toString(16).padStart(12, '0')
  return `${t.slice(0, 8)}-${t.slice(8)}-7${hex(3)}-8${hex(3)}-${hex(12)}`
}

export default function () {
  const index = exec.vu.idInTest
  const me = devices[index - 1]
  const out = { device: me.device, sent: 0, acked: 0, expected: 0, pushed: 0, ack: [], push: [], down: [], up: [], errors: {} }
  // notices 是发了几条通知，marks、mark 是上报次数和各次用时，reads、bytes 是收到的成员已读推送；
  // sample 是抽查的 20 个终端，每条通知都看它发出后多久“全部已读”，记在 full。1000 个终端都算的话，压测脚本自己就把 CPU 占满了。
  const read = { open: opens(index), sample: opens(index) && index % 50 === 1, notices: 0, marks: 0, mark: [], reads: 0, bytes: 0, full: [] }
  if (READ_CONV) out.read = read
  const fail = (what) => (out.errors[what] = (out.errors[what] || 0) + 1)
  const until = Date.now() + SECONDS * 1000
  let ws = null
  let online = false
  let tries = 0
  let nextId = 1
  let waiting = new Map() // 请求 ID → 帧的种类、发出时间，和应收到推送的连接数或上报的序号

  const write = (s) => {
    try {
      ws.send(s)
    } catch {
      online = false // 刚断开、还没收到 close
    }
  }

  const request = (t, d, extra) => {
    const id = nextId++
    waiting.set(id, { t, at: Date.now(), ...extra })
    write(JSON.stringify({ t, id, d }))
  }

  const say = (conv, expect, words) => {
    out.sent++
    request('msg.send', { id: uuid7(), conv_id: conv, kind: 'text', content: { text: `${Date.now()}|${words}` } }, { expect })
  }

  let top = 0 // READ_CONV 里看到的最大序号
  let marking = false
  let lastMark = 0
  const mark = (seq) => {
    top = Math.max(top, seq)
    if (marking) return
    marking = true
    setTimeout(() => {
      marking = false
      lastMark = Date.now()
      read.marks++
      request('read.mark', { conv_id: READ_CONV, read_seq: top }, { seq: top })
    }, Math.max(0, lastMark + 1000 - Date.now()))
  }

  const seqs = new Map() // 其他人 → 已读到的序号
  const notices = [] // 还没有全部已读的通知
  const onReads = (data, now) => {
    read.reads++
    read.bytes += data.length
    if (!read.sample) return
    for (const m of JSON.parse(data).d.members) seqs.set(m.user_id, m.read_seq)
    const done = (n) => [...seqs.values()].filter((s) => s >= n.seq).length >= readers.length - 1 // 推来的不含本人
    while (notices.length > 0 && done(notices[0])) read.full.push(now - notices.shift().at)
  }

  const connect = () => {
    const sock = new WebSocket(URL)
    let ended = false
    ws = sock
    sock.addEventListener('open', () =>
      sock.send(JSON.stringify({ t: 'auth', id: 0x7fffffff, d: { token: me.token, device_id: me.device, client_version: '1.0.0' } })),
    )
    sock.addEventListener('message', (e) => {
      const now = Date.now()
      if (READ_CONV && e.data.startsWith('{"t":"read.push"') && e.data.includes('"members"')) return onReads(e.data, now)
      const f = JSON.parse(e.data)
      if (f.t === 'msg.push') {
        out.pushed++
        if (f.d.kind !== 'text') return
        const [at, words] = f.d.content.text.split('|')
        out.push.push(now - Number(at))
        if (!read.open || f.d.conv_id !== READ_CONV) return
        if (words === NOTICE) notices.push({ seq: f.d.seq, at: Number(at) })
        mark(f.d.seq)
      } else if (f.t === 'res' && f.id === 0x7fffffff) {
        if (!f.ok) return fail(`auth ${f.err.code}`)
        online = true
        tries = 0
        out.up.push(now)
        if (read.open) request('conv.watch', { conv_id: READ_CONV })
      } else if (f.t === 'res') {
        const w = waiting.get(f.id)
        waiting.delete(f.id)
        if (!f.ok) return fail(`${w.t} ${f.err.code}`)
        if (w.t === 'msg.send') {
          out.acked++
          out.expected += w.expect
          out.ack.push(now - w.at)
        } else if (w.t === 'read.mark') {
          read.mark.push(now - w.at)
          if (f.d.read_seq < w.seq) fail('已读没有记到上报的序号')
        }
      }
    })
    const end = () => {
      if (ended) return // 连不上时 error 和 close 可能都来
      ended = true
      const now = Date.now()
      if (now >= until) return
      if (online) out.down.push(now)
      online = false
      waiting = new Map()
      const wait = BACKOFF[Math.min(tries++, BACKOFF.length - 1)] * 1000 + Math.floor(Math.random() * 400)
      if (now + wait < until) setTimeout(connect, wait)
    }
    sock.addEventListener('close', end)
    sock.addEventListener('error', end)
  }

  const send = () => {
    if (Date.now() > until - QUIET * 1000) return
    if (online && me.convs.length > 0) {
      const c = me.convs[Math.floor(Math.random() * me.convs.length)]
      say(c.id, c.expect, '我们今天下午开会，请大家带上材料')
    }
    setTimeout(send, SEND_EVERY * 1000 * (0.5 + Math.random()))
  }

  const notify = () => {
    if (Date.now() > until - (QUIET + 5) * 1000) return // 成员已读每 2 秒合并推一次，留够时间
    read.notices++
    say(READ_CONV, devices.length - 1, NOTICE)
    setTimeout(notify, 3000)
  }
  if (READ_CONV && index === 10) setTimeout(notify, 10000)

  setTimeout(connect, Math.random() * 5000) // 开场在 5 秒内陆续连上
  setTimeout(send, 8000 + Math.random() * SEND_EVERY * 1000)
  const ping = setInterval(() => online && write('{"t":"ping"}'), 25000)
  setTimeout(() => {
    clearInterval(ping)
    if (!online) fail('结束时不在线')
    console.log(JSON.stringify(out))
    if (online) ws.close()
  }, SECONDS * 1000)
}
