/** 起、停一个 imserver 进程。环境准备（setup.ts）和要另起一个服务端的用例共用。 */
import { spawn, type ChildProcess } from 'node:child_process'
import { openSync } from 'node:fs'
import { createServer, type AddressInfo } from 'node:net'
import path from 'node:path'

export async function freePort(): Promise<number> {
  const s = createServer()
  await new Promise<void>((resolve, reject) => {
    s.once('error', reject)
    s.listen(0, '127.0.0.1', resolve)
  })
  const { port } = s.address() as AddressInfo
  await new Promise((resolve) => s.close(resolve))
  return port
}

/** name 是日志文件名；env 加在当前进程的环境变量上。 */
export function start(cmd: string, name: string, env: Record<string, string>): ChildProcess {
  const log = openSync(path.join(env.IM_ITEST_LOG_DIR!, `${name}.log`), 'w')
  const child = spawn(process.env.IM_ITEST_SERVER!, [cmd], { env: { ...process.env, ...env }, stdio: ['ignore', log, log] })
  child.once('error', () => undefined) // 起不来时 exitCode 仍为 null，由 waitReady 报错
  return child
}

export async function stop(c: ChildProcess): Promise<void> {
  if (c.exitCode !== null || c.signalCode !== null || c.pid === undefined) return
  await new Promise<void>((resolve) => {
    c.once('exit', () => resolve())
    c.kill('SIGTERM')
    setTimeout(() => c.kill('SIGKILL'), 20_000).unref()
  })
}

/** 等 port 上的服务端就绪；几个进程里有一个退出，或 25 秒还没好，都报错。 */
export async function waitReady(port: number, children: Record<string, ChildProcess>): Promise<void> {
  const deadline = Date.now() + 25_000
  for (;;) {
    for (const [name, c] of Object.entries(children)) if (c.exitCode !== null) throw new Error(`imserver ${name} 退出了（${c.exitCode}），看它的日志`)
    if (await fetch(`http://127.0.0.1:${port}/readyz`).then((r) => r.ok, () => false)) return
    if (Date.now() > deadline) throw new Error('imserver 25 秒内没有就绪，看它的日志')
    await new Promise((r) => setTimeout(r, 200))
  }
}
