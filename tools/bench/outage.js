// k6 脚本：1000 个终端照常聊天，另外每隔一两秒把各种功能各试一次，记下每次什么时候开始、用了多久、成没成。
// 期间 outage.sh 逐个停掉 MySQL、Redis、RabbitMQ、Elasticsearch，由 bench outage-report 对着停和恢复的时刻汇总。
import { randomBytes, sha256 } from 'k6/crypto'
import { SharedArray } from 'k6/data'
import { b64decode } from 'k6/encoding'
import exec from 'k6/execution'
import http from 'k6/http'
import { WebSocket } from 'k6/websockets'

const devices = new SharedArray('devices', () => JSON.parse(open('/data/devices.json')))
const extra = new SharedArray('extra', () => JSON.parse(open('/data/extra.json'))) // 试新建连接等用的另外几个终端
const SECONDS = Number(__ENV.SECONDS)
const SEND_EVERY = Number(__ENV.SEND_EVERY || 40)
const QUIET = 15 // 最后几秒不再发新的
const BACKOFF = [1, 2, 3, 5, 5] // 和 web/packages/core/src/ws.ts 一样
const PNG = b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==')

const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms))
const pick = (list) => list[Math.floor(Math.random() * list.length)]
const hex = (n) => Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('')
function uuid7() {
  const t = Date.now().toString(16).padStart(12, '0')
  return `${t.slice(0, 8)}-${t.slice(8)}-7${hex(3)}-8${hex(3)}-${hex(12)}`
}

// link 连上并认证。request 发一帧等响应，limit 毫秒没等到算失败；连接断了，等着的全部失败
const link = (me, onPush, onDown) =>
  new Promise((ok, no) => {
    const ws = new WebSocket(`ws://${__ENV.ADDR}/ws`)
    const waiting = new Map()
    let nextId = 1
    let ready = false
    let ended = false
    const request = (t, d, limit = 10000) =>
      new Promise((ok, no) => {
        const id = nextId++
        const timer = setTimeout(() => settle(id)?.no(new Error(`${limit / 1000} 秒没有响应`)), limit)
        waiting.set(id, { ok, no, timer })
        write(JSON.stringify({ t, id, d }))
      })
    const settle = (id) => {
      const w = waiting.get(id)
      if (w) clearTimeout(w.timer)
      waiting.delete(id)
      return w
    }
    const write = (s) => {
      try {
        ws.send(s)
      } catch {
        // 刚断开，等下面的 close
      }
    }
    const end = () => {
      if (ended) return // 连不上时 error 和 close 可能都来
      ended = true
      for (const id of [...waiting.keys()]) settle(id).no(new Error('连接断开'))
      if (ready) onDown?.()
      else no(new Error('连不上'))
    }
    ws.addEventListener('open', () =>
      request('auth', { token: me.token, device_id: me.device, client_version: '1.0.0' }).then(
        () => {
          ready = true
          ok({ request, ping: () => write('{"t":"ping"}'), close: () => ws.close() })
        },
        (e) => {
          no(e)
          ws.close()
        },
      ),
    )
    ws.addEventListener('message', (e) => {
      const f = JSON.parse(e.data)
      if (f.t !== 'res') return onPush?.(f)
      const w = settle(f.id)
      if (f.ok) w?.ok(f.d)
      else w?.no(new Error(f.err.code))
    })
    ws.addEventListener('close', end)
    ws.addEventListener('error', end)
  })

const api = async (me, method, path, status, body, more) => {
  const chunk = body instanceof ArrayBuffer
  const headers = { 'Content-Type': chunk ? 'application/octet-stream' : 'application/json' }
  if (me) headers.Authorization = `Bearer ${me.token}`
  if (chunk) headers['X-Chunk-SHA256'] = sha256(body, 'hex')
  const res = await http.asyncRequest(method, `http://${__ENV.ADDR}${path}`, chunk || !body ? body : JSON.stringify(body), { headers, timeout: '10s', ...more })
  if (res.status !== status) throw new Error(res.status ? `HTTP ${res.status}` : '10 秒没有响应或连不上')
  return res
}

// 传一张小图片（im-worker 要给它做缩略图），返回文件 ID
const upload = async (me) => {
  const data = new Uint8Array(PNG.byteLength + 4096)
  data.set(new Uint8Array(PNG))
  data.set(new Uint8Array(randomBytes(4096)), PNG.byteLength) // 内容各不相同，解码器不看结尾之后的字节
  const want = { name: '压测图片.png', size: data.length, sha256: sha256(data.buffer, 'hex'), purpose: 'chat', conv_id: me.convs[0].id }
  const path = `/api/v1/files/uploads/${(await api(me, 'POST', '/api/v1/files/uploads', 201, want)).json('upload_id')}`
  await api(me, 'PUT', `${path}/chunks/0`, 200, data.buffer)
  return (await api(me, 'POST', `${path}/complete`, 200)).json('file.id')
}

// 每种功能试一次，抛错就是没成；first 是这种功能自己的准备，只做一次。me、other 是聊天终端里的一个和另外的一个
const held = {} // 一直连着的那个终端
const PROBES = [
  { name: '新建连接', every: 2, run: async ({ other }) => (await link(other)).close() },
  {
    name: '对账、上报已读',
    every: 1,
    run: async ({ other }) => {
      held.conn = held.conn || (await link(other, null, () => (held.conn = null)))
      const [conv] = (await held.conn.request('sync.convs', {})).items
      await held.conn.request('read.mark', { conv_id: conv.id, read_seq: conv.max_seq })
    },
  },
  { name: '登录', every: 5, run: () => api(null, 'POST', '/api/v1/auth/login', 200, { username: 'BENCHLOGIN', password: __ENV.LOGIN, device: { platform: 'windows' } }) },
  { name: '通讯录', every: 1, run: ({ me }) => api(me, 'GET', '/api/v1/org/depts', 200) },
  { name: '上传图片', every: 2, run: ({ me }) => upload(me) },
  { name: '下载文件', every: 1, first: upload, run: ({ me, had }) => api(me, 'GET', `/api/v1/files/${had}/download`, 200, null, { responseType: 'none' }) },
  { name: '申请下载票据', every: 2, first: upload, run: ({ me, had }) => api(me, 'POST', `/api/v1/files/${had}/download-ticket`, 200) },
  { name: '会话内搜索', every: 1, run: ({ me }) => api(me, 'GET', `/api/v1/search/messages?q=${encodeURIComponent('会议')}&conv_id=${me.convs[0].id}`, 200) },
  { name: '全局搜索', every: 1, run: ({ me }) => api(me, 'GET', `/api/v1/search/messages?q=${encodeURIComponent('投影仪')}`, 200) },
  {
    name: 'AI写作',
    every: 4,
    run: async ({ me }) => {
      const body = { scene: 'chat', action: 'expand', text: '放假七天，各部门排好值班。', instruction: '写成通知' }
      const id = (await api(me, 'POST', '/api/v1/ai/writing', 200, body)).json('task_id')
      for (const begin = Date.now(); Date.now() - begin < 15000; await sleep(300)) {
        const state = (await api(me, 'GET', `/api/v1/ai/tasks/${id}`, 200)).json('state')
        if (state === 'done') return
        if (state !== 'queued' && state !== 'streaming') throw new Error(`任务 ${state}`)
      }
      throw new Error('15 秒没写完')
    },
  },
  { name: '就绪检查', every: 1, run: () => api(null, 'GET', '/readyz', 200) },
]

export const options = {
  scenarios: {
    chat: { executor: 'per-vu-iterations', exec: 'chat', vus: devices.length, iterations: 1, maxDuration: `${SECONDS + 60}s` },
    probe: { executor: 'per-vu-iterations', exec: 'probe', vus: PROBES.length, iterations: 1, maxDuration: `${SECONDS + 60}s` },
  },
}

// attempt 做一次并记下来：功能、开始的时刻、毫秒数、出错的原因（成了是空的）
const attempt = async (events, name, work) => {
  const at = Date.now()
  let why = ''
  try {
    await work()
  } catch (e) {
    why = String(e.message || e)
  }
  events.push([name, at, Date.now() - at, why])
  return why === ''
}

export async function probe() {
  const index = exec.scenario.iterationInTest
  const { name, every, first, run } = PROBES[index]
  const until = Date.now() + (SECONDS - QUIET) * 1000
  const who = { me: devices[2 * index + 20], other: extra[index % extra.length] } // 各用各的人，免得合起来超过限频
  const events = []
  await sleep(3000 + Math.random() * 1000)
  if (first) who.had = await first(who.me)
  while (Date.now() < until) {
    await attempt(events, name, () => run(who))
    await sleep(every * 1000)
  }
  held.conn?.close()
  console.log(JSON.stringify({ events }))
}

export async function chat() {
  const me = devices[exec.scenario.iterationInTest]
  const until = Date.now() + SECONDS * 1000
  const out = { events: [], sent: 0, acked: 0, expected: 0, pushed: 0, down: [] }
  let conn = null
  const connect = async (tries) => {
    try {
      conn = await link(me, (f) => f.t === 'msg.push' && f.d.sender_kind === 'user' && out.pushed++, () => {
        conn = null
        if (Date.now() >= until) return
        out.down.push(Date.now())
        again(0)
      })
    } catch {
      again(tries + 1)
    }
  }
  const again = (tries) => Date.now() < until && setTimeout(() => connect(tries), BACKOFF[Math.min(tries, 4)] * 1000 + Math.random() * 400)

  // 发一条，没有响应或出错就隔 3 秒用同一个 ID 再发，直到确认
  const say = async () => {
    const c = pick(me.convs)
    const d = { id: uuid7(), conv_id: c.id, kind: 'text', content: { text: '我们今天下午开会，请大家带上材料' } }
    out.sent++
    while (Date.now() < until - 1000) {
      if (conn && (await attempt(out.events, '发消息', () => conn.request('msg.send', d, 5000)))) {
        out.acked++
        out.expected += c.expect
        return
      }
      await sleep(3000)
    }
  }

  setTimeout(() => connect(0), Math.random() * 5000)
  await sleep(8000 + Math.random() * 1000)
  for (let n = 0; Date.now() < until; n++) {
    if (n % 25 === 0) conn?.ping()
    if (me.convs.length > 0 && Date.now() < until - QUIET * 1000 && Math.random() < 1 / SEND_EVERY) say()
    await sleep(1000)
  }
  conn?.close()
  console.log(JSON.stringify(out))
}
