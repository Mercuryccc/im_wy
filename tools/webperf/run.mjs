// 浏览器端的内存和 CPU：大群、大量历史、来回切换、长时间挂机。用法见 README.md；只用 Node 自带的能力。
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { cpus, tmpdir, totalmem } from 'node:os'
import { join } from 'node:path'
import { parseArgs } from 'node:util'

const { values: opt } = parseArgs({
  options: {
    server: { type: 'string', default: 'http://localhost:8080' },
    browser: { type: 'string', default: 'edge' },
    password: { type: 'string', default: process.env.IM_STUB_PASSWORD ?? '' },
    members: { type: 'string', default: '500' },
    messages: { type: 'string', default: '10000' },
    switches: { type: 'string', default: '200' },
    rounds: { type: 'string', default: '30' },
    idle: { type: 'string', default: '10' },
    hidden: { type: 'string', default: '10' },
    every: { type: 'string', default: '10' },
  },
})
const num = (k) => Number(opt[k])
const PATHS = {
  edge: ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'],
  chrome: ['C:/Program Files/Google/Chrome/Application/chrome.exe'],
}
const ME = 'IT0021' // 系统管理员，看页面的人
const OTHER = 'IT0002' // 发消息的人
const DEPT = 32 // 新建的人放进哪个部门

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const js = JSON.stringify
const mb = (bytes) => (bytes / 1048576).toFixed(1)

// ---- 接口桩：建群、造消息 ----

function uuid7() {
  const t = Date.now().toString(16).padStart(12, '0')
  const r = [...crypto.getRandomValues(new Uint8Array(10))].map((b) => b.toString(16).padStart(2, '0')).join('')
  return `${t.slice(0, 8)}-${t.slice(8)}-7${r.slice(0, 3)}-8${r.slice(3, 6)}-${r.slice(6, 18)}`
}

async function login(username) {
  let token = ''
  const api = async (method, path, body) => {
    const res = await fetch(`${opt.server}/api/v1${path}`, { method, headers: { 'Content-Type': 'application/json', ...(token && { Authorization: `Bearer ${token}` }) }, body: body && js(body) })
    const text = await res.text()
    if (!res.ok) throw new Error(`${method} ${path} 返回 ${res.status}：${text.slice(0, 200)}`)
    return text ? JSON.parse(text) : undefined
  }
  // 登记成桌面端，不会把浏览器里的同一账号挤下线
  const session = await api('POST', '/auth/login', { username, password: opt.password, device: { platform: 'windows' } })
  token = session.access_token
  const ws = new WebSocket(`${opt.server.replace(/^http/, 'ws')}/ws`)
  await new Promise((ok, fail) => Object.assign(ws, { onopen: ok, onerror: () => fail(new Error('连不上 /ws')) }))
  const waiting = new Map()
  let last = 0
  ws.onmessage = (m) => {
    const frame = JSON.parse(m.data)
    if (frame.t !== 'res') return
    const w = waiting.get(frame.id)
    waiting.delete(frame.id)
    if (frame.ok) w?.ok(frame.d)
    else w?.fail(new Error(`${w.t} 没有成功：${js(frame.err)}`))
  }
  ws.onclose = (e) => {
    for (const w of waiting.values()) w.fail(new Error(`${w.t} 没有收到响应，连接断开了（${e.code}）`))
    waiting.clear()
  }
  // 有一条没成功就停下：少了消息，量到的数就对不上表里写的条数
  const request = (t, d) =>
    new Promise((ok, fail) => {
      if (ws.readyState !== WebSocket.OPEN) return fail(new Error(`${t} 发不出去，连接已经断开`))
      waiting.set(++last, { t, ok, fail })
      ws.send(js({ t, id: last, d }))
    })
  await request('auth', { token, device_id: session.device_id ?? session.device?.id, client_version: '1.0.0' })
  setInterval(() => void request('ping', {}).catch(() => undefined), 25_000).unref() // 断开了由下一次发消息报错
  const send = (convId, text) => request('msg.send', { id: uuid7(), conv_id: convId, kind: 'text', content: { text } })
  return { api, send }
}

/** 建两个群：一个人多，一个消息多。 */
async function seed(me, other) {
  const ids = [17, 21]
  // 手机号和接口桩的示例同一段（1380000 开头，2000 以前留给示例）；按现有人数往后排，重复跑也不撞号
  let no = 2000 + (await me.api('GET', '/admin/users?page=1&page_size=1')).total
  if (no + num('members') > 10_000) throw new Error('接口桩里的人太多，虚构的手机号用完了，重启一下接口桩')
  while (ids.length < num('members') - 1) {
    no++
    const { user } = await me.api('POST', '/admin/users', { display_name: `测试${String(ids.length).padStart(4, '0')}`, employee_no: `T${no}`, phone: `1380000${no}`, depts: [{ dept_id: DEPT, title: '测试', primary: true }] })
    ids.push(user.id)
  }
  const crowd = await me.api('POST', '/convs/groups', { name: '人多的群', user_ids: ids })
  const history = await me.api('POST', '/convs/groups', { name: '消息多的群', user_ids: [17, 21] })
  for (let i = 1; i <= 60; i++) await other.send(crowd.id, `大群消息 ${i}`)
  for (let i = 1; i <= num('messages'); i++) await (i % 3 ? other : me).send(history.id, `历史消息 ${i}${i % 7 ? '' : '，这一条长一些，用来看换行以后的高度：请各部门在本周五下班前把值班表交到综合办公室，逾期不候。'}`)
  return { crowd: crowd.id, history: history.id }
}

// ---- 浏览器 ----

async function devtools(url) {
  const ws = new WebSocket(url)
  await new Promise((ok, fail) => Object.assign(ws, { onopen: ok, onerror: fail }))
  const waiting = new Map()
  let last = 0
  ws.onmessage = (m) => {
    const { id, result, error } = JSON.parse(m.data)
    const w = waiting.get(id)
    waiting.delete(id)
    if (error) w?.fail(new Error(error.message))
    else w?.ok(result)
  }
  return (method, params = {}) =>
    new Promise((ok, fail) => {
      waiting.set(++last, { ok, fail })
      ws.send(js({ id: last, method, params }))
    })
}

async function openBrowser(profile) {
  const exe = PATHS[opt.browser]?.[0] ?? opt.browser
  const port = 9300 + (process.pid % 500)
  const args = ['--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`, '--no-first-run', '--disable-sync', '--disable-background-networking', '--disable-component-update', '--disable-extensions', '--window-size=1920,1080']
  // 除了被测的服务，什么地址都不许连
  const proc = spawn(exe, [...args, `--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE ${new URL(opt.server).hostname}, EXCLUDE 127.0.0.1`, 'about:blank'], { stdio: 'ignore' })
  for (let i = 0; i < 100; i++) {
    await sleep(150)
    const version = await fetch(`http://127.0.0.1:${port}/json/version`).then((r) => r.json()).catch(() => undefined)
    if (version) return { proc, port, name: version.Browser, browser: await devtools(version.webSocketDebuggerUrl) }
  }
  proc.kill()
  throw new Error(`没能启动浏览器：${exe}`)
}

/** 一个进程的专用内存（MB）；Linux 上是常驻内存。 */
function processMemory(pid) {
  const out = process.platform === 'win32' ? execFileSync('powershell', ['-NoProfile', '-Command', `(Get-Process -Id ${pid}).PrivateMemorySize64`]) : execFileSync('ps', ['-o', 'rss=', '-p', String(pid)])
  return Math.round(Number(out.toString().trim()) / (process.platform === 'win32' ? 1048576 : 1024))
}

async function openPage({ browser, port }) {
  const { targetId } = await browser('Target.createTarget', { url: 'about:blank' })
  const page = await devtools(`ws://127.0.0.1:${port}/devtools/page/${targetId}`)
  for (const domain of ['Page', 'Runtime', 'Performance']) await page(`${domain}.enable`)
  await page('Page.addScriptToEvaluateOnNewDocument', { source: `window.__long=[];new PerformanceObserver(l=>{for(const e of l.getEntries())__long.push(Math.round(e.duration))}).observe({type:'longtask',buffered:true})` })
  const run = async (expression) => {
    const r = await page('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description?.slice(0, 300) ?? '页面里出错')
    return r.result.value
  }
  const until = async (expression, ms = 30_000) => {
    for (const end = Date.now() + ms; Date.now() < end; await sleep(20)) if (await run(expression).catch(() => false)) return
    throw new Error(`等不到：${expression}\n页面：${await run('document.body.innerText.slice(0,300)')}`)
  }
  const renderers = async () => (await browser('SystemInfo.getProcessInfo')).processInfo.filter((p) => p.type === 'renderer')
  // 浏览器会预先开着空的页面进程：被测的是 CPU 用得最多的那个
  const own = async () => (await renderers()).sort((a, b) => b.cpuTime - a.cpuTime)[0]
  /** 记一行：强制回收以后还占多少。 */
  const mark = async (name, started) => {
    const took = started ? `${Date.now() - started} 毫秒` : ''
    const long = await run('__long.splice(0)')
    await sleep(400)
    await page('HeapProfiler.collectGarbage')
    await sleep(300)
    const m = Object.fromEntries((await page('Performance.getMetrics')).metrics.map((x) => [x.name, x.value]))
    const row = { heap: m.JSHeapUsedSize, memory: processMemory((await own()).id), nodes: m.Nodes, listeners: m.JSEventListeners }
    console.log(`| ${[name, took, mb(row.heap), row.memory, row.nodes, row.listeners, long.length ? `${long.length} 次，最长 ${Math.max(...long)} 毫秒` : '无'].join(' | ')} |`)
    return row
  }
  const cpu = async () => (await own()).cpuTime
  const type = async (selector, text) => {
    await run(`document.querySelector(${js(selector)}).focus()`)
    await page('Input.insertText', { text })
  }
  return { targetId, page, run, until, mark, cpu, type }
}

// ---- 场景 ----

const bubble = (text) => `[...document.querySelectorAll('.bub')].some((b)=>b.innerText.includes(${js(text)}))`

async function openConv({ run, until }, id, has) {
  const started = Date.now()
  await run(`location.hash='#/messages/${id}'`)
  await until(bubble(has))
  return started
}

async function scenario(p, convs, me, other, other2hide) {
  const { run, until, mark } = p
  const lastOf = { [convs.crowd]: '大群消息 60', [convs.history]: `历史消息 ${num('messages')}` }
  const open = (id) => openConv(p, id, lastOf[id])
  const post = async (who, id, text) => {
    await who.send(id, text)
    lastOf[id] = text
  }

  await p.page('Page.navigate', { url: opt.server })
  await until(`!!document.querySelector('input[type=password]')`)
  await mark('登录页')
  await p.type('input[type=text]', ME)
  await p.type('input[type=password]', opt.password)
  let started = Date.now()
  await run(`[...document.querySelectorAll('button')].find((b)=>b.innerText.trim()==='登录').click()`)
  await until(`document.querySelectorAll('.ci').length>3`)
  await mark('登录后的主界面', started)
  await sleep(800)
  await run(`[...document.querySelectorAll('[role=alertdialog] button')].at(-1)?.click()`) // 重要公告

  await mark(`打开 ${opt.members} 人的群`, await open(convs.crowd))
  await mark(`打开 ${opt.messages} 条消息的会话`, await open(convs.history))

  // 一直往上翻到第一条
  await run(`window.__list=[...document.querySelectorAll('.win *')].filter((e)=>e.scrollHeight>e.clientHeight+100&&getComputedStyle(e).overflowY==='auto').sort((a,b)=>b.clientHeight-a.clientHeight)[0]`)
  started = Date.now()
  await run(`(async()=>{const first=()=>[...document.querySelectorAll('.bub')].some((b)=>/^历史消息 1$/m.test(b.innerText));const end=Date.now()+300000;while(!first()&&Date.now()<end){__list.scrollTop=0;await new Promise((r)=>requestAnimationFrame(()=>setTimeout(r,0)))}if(!first())throw new Error('翻不到第一条')})()`)
  await mark(`把 ${opt.messages} 条全部翻出来`, started)
  const frames = await run(`new Promise((done)=>{const e=__list,f=[];let y=0,p=performance.now();(function go(){const n=performance.now();f.push(n-p);p=n;e.scrollTop=y+=600;f.length<900&&y<e.scrollHeight?requestAnimationFrame(go):done({n:f.length,avg:f.reduce((a,b)=>a+b)/f.length,p95:f.sort((a,b)=>a-b)[Math.floor(f.length*.95)],max:f.at(-1)})})()})`)
  await mark('在里面连续滚动')
  const notes = [`连续滚动 ${frames.n} 帧：平均 ${frames.avg.toFixed(1)} 毫秒，95% 不超过 ${frames.p95.toFixed(1)} 毫秒，最长 ${frames.max.toFixed(1)} 毫秒`]

  await run(`__list.scrollTop=__list.scrollHeight`)
  started = Date.now()
  for (let i = 1; i <= 20; i++) await post(other, convs.history, `连着来的消息 ${i}`)
  await until(bubble('连着来的消息 20'))
  await mark('全部翻出来以后连收 20 条', started)

  // 来回切换：不应该越切占得越多
  for (const id of [convs.crowd, convs.history, convs.crowd]) await open(id)
  let before = await mark('来回切换之前')
  for (let i = 0; i < num('switches') / 2; i++) for (const id of [convs.history, convs.crowd]) await open(id)
  let after = await mark(`两个会话来回切换 ${opt.switches} 次以后`)
  notes.push(growth('来回切换会话', before, after))

  const views = ['#/contacts', '#/workbench', '#/files', '#/ai', '#/settings', `#/messages/${convs.crowd}`]
  const tour = async () => {
    for (const hash of views) {
      await run(`location.hash=${js(hash)}`)
      await sleep(250)
      if (!(await run('location.hash')).startsWith(hash)) throw new Error(`没有打开 ${hash}`)
    }
  }
  for (let i = 0; i < 3; i++) await tour()
  before = await mark('各个页面看过一遍')
  for (let i = 0; i < num('rounds'); i++) await tour()
  after = await mark(`${views.length} 个页面轮流打开 ${opt.rounds} 遍以后`)
  notes.push(growth('轮流打开页面', before, after))

  await open(convs.crowd)
  const idle = async (minutes, where) => {
    if (!minutes) return
    const from = await mark(`${where}：开始`)
    const [begin, cpu0] = [Date.now(), await p.cpu()]
    const share = async () => (((await p.cpu()) - cpu0) / ((Date.now() - begin) / 1000)) * 100
    let n = 0
    let next = begin + 600_000
    while (Date.now() - begin < minutes * 60_000) {
      await sleep(num('every') * 1000)
      await post(other, convs.crowd, `挂机时的消息 ${++n}`)
      if (Date.now() < next) continue
      next += 600_000
      await mark(`${where}：${Math.round((Date.now() - begin) / 60_000)} 分钟，收了 ${n} 条，平均 CPU ${(await share()).toFixed(2)}%`)
    }
    const used = await share()
    notes.push(`${where} ${minutes} 分钟，收了 ${n} 条，平均 CPU ${used.toFixed(2)}%（一个核算 100%）；${growth('', from, await mark(`${where}：结束`))}`)
  }
  await idle(num('idle'), '开着页面挂机')
  if (num('hidden')) {
    await other2hide()
    if ((await run('document.visibilityState')) !== 'hidden') throw new Error('没能把页面切到后台')
    await idle(num('hidden'), '页面在后台挂机')
  }
  return notes
}

const growth = (what, a, b) => `${what && `${what}：`}JS 堆 ${mb(a.heap)} → ${mb(b.heap)} MB，页面节点 ${a.nodes} → ${b.nodes}，事件监听 ${a.listeners} → ${b.listeners}`

// ---- 开始 ----

// 会用系统管理员的账号建几百个人、发上万条消息，所以只许连本机
const host = URL.canParse(opt.server) ? new URL(opt.server).hostname : ''
if (!['localhost', '127.0.0.1'].includes(host)) {
  console.error(`只能连本机的接口桩（localhost 或 127.0.0.1），不能连 ${opt.server}`)
  process.exit(2)
}
if (!opt.password) {
  console.error('没有给示例账号的密码：用 --password 或环境变量 IM_STUB_PASSWORD，见 docs/api/stub.md')
  process.exit(2)
}
if (!(await fetch(opt.server).catch(() => undefined))) {
  console.error(`连不上接口桩：${opt.server}，先按 README.md 启动`)
  process.exit(2)
}
const profile = mkdtempSync(join(tmpdir(), 'webperf-'))
let session
let failed = false
try {
  const [me, other] = [await login(ME), await login(OTHER)]
  const convs = await seed(me, other)
  session = await openBrowser(profile)
  const p = await openPage(session)
  console.log(`${session.name}，${process.platform} ${process.arch}，${cpus().length} 核 ${cpus()[0].model}，内存 ${(totalmem() / 2 ** 30).toFixed(0)} GB；${new Date().toLocaleString('zh-CN')}\n`)
  console.log('| 场景 | 用时 | JS 堆（MB） | 页面进程（MB） | 页面节点 | 事件监听 | 超过 50 毫秒的卡顿 |\n| --- | --- | --- | --- | --- | --- | --- |')
  // 在同一个窗口再开一个标签页，被测的页面就到了后台
  const hide = async () => {
    const { targetId } = await session.browser('Target.createTarget', { url: 'about:blank' })
    await session.browser('Target.activateTarget', { targetId })
    await sleep(1000)
  }
  const notes = await scenario(p, convs, me, other, hide)
  console.log(`\n${notes.map((n) => `- ${n}`).join('\n')}`)
} catch (e) {
  failed = true
  console.error(e)
} finally {
  await session?.browser('Browser.close').catch(() => undefined)
  await sleep(1500)
  session?.proc.kill()
  try {
    rmSync(profile, { recursive: true, force: true, maxRetries: 20, retryDelay: 250 })
  } catch {
    console.error(`临时目录没删掉：${profile}`)
  }
}
process.exit(failed ? 1 : 0)
