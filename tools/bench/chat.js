// k6 脚本：1000 个终端连上真实的 imserver，按 docs/api/ws.md 认证、心跳、发消息；断开后按 1、2、3、5、5…… 秒
// 加随机抖动重连（和 web/packages/core/src/ws.ts 相同）。由 server.sh 运行。
//
// 每个终端结束时把原始数据打印成一行 JSON，由 bench chat-report 汇总：k6 自带的汇总按终端分不开，也比不出重连的先后。
import { SharedArray } from 'k6/data'
import exec from 'k6/execution'
import { WebSocket } from 'k6/websockets'

const devices = new SharedArray('devices', () => JSON.parse(open('/data/devices.json')))
const URL = __ENV.WS_URL
const SECONDS = Number(__ENV.SECONDS)
const SEND_EVERY = Number(__ENV.SEND_EVERY) // 每个终端平均多少秒发一条
const QUIET = 5 // 最后几秒不再发，等推送到齐
const BACKOFF = [1, 2, 3, 5, 5]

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
  const me = devices[exec.vu.idInTest - 1]
  const out = { device: me.device, sent: 0, acked: 0, expected: 0, pushed: 0, ack: [], push: [], down: [], up: [], errors: {} }
  const fail = (what) => (out.errors[what] = (out.errors[what] || 0) + 1)
  const until = Date.now() + SECONDS * 1000
  let ws = null
  let online = false
  let tries = 0
  let nextId = 1
  let waiting = new Map() // 请求 ID → 发出时间和应收到推送的连接数

  const write = (s) => {
    try {
      ws.send(s)
    } catch {
      online = false // 刚断开、还没收到 close
    }
  }

  const connect = () => {
    const sock = new WebSocket(URL)
    let ended = false
    ws = sock
    sock.addEventListener('open', () =>
      sock.send(JSON.stringify({ t: 'auth', id: 0x7fffffff, d: { token: me.token, device_id: me.device, client_version: '1.0.0' } })),
    )
    sock.addEventListener('message', (e) => {
      const f = JSON.parse(e.data)
      const now = Date.now()
      if (f.t === 'msg.push') {
        out.pushed++
        if (f.d.kind === 'text') out.push.push(now - Number(f.d.content.text.split('|')[0]))
      } else if (f.t === 'res' && f.id === 0x7fffffff) {
        if (!f.ok) return fail(`auth ${f.err.code}`)
        online = true
        tries = 0
        out.up.push(now)
      } else if (f.t === 'res') {
        const w = waiting.get(f.id)
        waiting.delete(f.id)
        if (!f.ok) return fail(`msg.send ${f.err.code}`)
        out.acked++
        out.expected += w.expect
        out.ack.push(now - w.at)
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
      const id = nextId++
      waiting.set(id, { at: Date.now(), expect: c.expect })
      out.sent++
      const text = `${Date.now()}|我们今天下午开会，请大家带上材料`
      write(JSON.stringify({ t: 'msg.send', id, d: { id: uuid7(), conv_id: c.id, kind: 'text', content: { text } } }))
    }
    setTimeout(send, SEND_EVERY * 1000 * (0.5 + Math.random()))
  }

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
