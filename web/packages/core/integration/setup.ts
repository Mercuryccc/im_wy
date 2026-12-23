/**
 * 联调测试的环境（vitest globalSetup）：建临时数据库 → imctl ca init → imserver migrate → 写测试账号 → 起 serve 和 worker。
 * 少一项配置、连不上服务或服务起不来都直接报错，不跳过。跑法见 vitest.integration.config.ts。
 */
import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, mkdtempSync, openSync, rmSync, writeFileSync } from 'node:fs'
import { createServer, type AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import path from 'node:path'
import type { TestProject } from 'vitest/node'
import { randomPassword, seedSQL } from './accounts'

declare module 'vitest' {
  interface ProvidedContext {
    /** imserver 的监听端口（127.0.0.1）。 */
    serverPort: number
    /** 全部测试账号的口令。 */
    password: string
  }
}

function env(name: string): string {
  const v = process.env[name]
  if (!v) throw new Error(`联调测试缺少环境变量 ${name}，要求见 web/vitest.integration.config.ts`)
  return v
}

/** 在 MySQL 容器里执行 SQL。口令取自容器自己的环境变量，不出现在命令行和日志里。 */
function mysql(sql: string, db = ''): void {
  const cmd = `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot --default-character-set=utf8mb4 ${db}`
  const r = spawnSync('docker', ['exec', '-i', env('IM_ITEST_MYSQL_CONTAINER'), 'sh', '-c', cmd], { input: sql, encoding: 'utf8' })
  if (r.error) throw r.error
  if (r.status !== 0) throw new Error(`执行 SQL 失败：${r.stderr}`)
}

async function freePort(): Promise<number> {
  const s = createServer()
  await new Promise<void>((resolve, reject) => {
    s.once('error', reject)
    s.listen(0, '127.0.0.1', resolve)
  })
  const { port } = s.address() as AddressInfo
  await new Promise((resolve) => s.close(resolve))
  return port
}

export default async function setup(project: TestProject): Promise<() => Promise<void>> {
  const bin = env('IM_ITEST_SERVER')
  const db = `im_itest_${randomBytes(4).toString('hex')}`
  const dataDir = mkdtempSync(path.join(tmpdir(), 'im-itest-'))
  const logDir = process.env.IM_ITEST_LOG_DIR ?? dataDir
  mkdirSync(logDir, { recursive: true })
  mkdirSync(path.join(dataDir, 'keys'))
  writeFileSync(path.join(dataDir, 'keys', 'kek'), randomBytes(32).toString('base64'), { mode: 0o600 })

  const port = await freePort()
  const serverEnv = {
    ...process.env,
    IM_STUBS: '',
    IM_HTTP_ADDR: `127.0.0.1:${port}`,
    IM_DATA_DIR: dataDir,
    IM_MYSQL_DSN: `${env('IM_ITEST_MYSQL_DSN')}${db}`,
    IM_REDIS_ADDR: env('IM_ITEST_REDIS_ADDR'),
    IM_RABBITMQ_URL: env('IM_ITEST_RABBITMQ_URL'),
  }
  const children: ChildProcess[] = []
  const start = (cmd: string): ChildProcess => {
    const log = openSync(path.join(logDir, `${cmd}.log`), 'w')
    const child = spawn(bin, [cmd], { env: serverEnv, stdio: ['ignore', log, log] })
    child.once('error', () => undefined) // 起不来时 exitCode 仍为 null，由下面的就绪检查报错
    children.push(child)
    return child
  }
  const stop = async (): Promise<void> => {
    await Promise.all(
      children.map((c) =>
        c.exitCode !== null || c.pid === undefined
          ? undefined
          : new Promise<void>((resolve) => {
              c.once('exit', () => resolve())
              c.kill('SIGTERM')
              setTimeout(() => c.kill('SIGKILL'), 20_000).unref()
            }),
      ),
    )
    mysql(`DROP DATABASE IF EXISTS ${db};`)
    rmSync(dataDir, { recursive: true, force: true })
  }

  mysql(`CREATE DATABASE ${db};`)
  try {
    // 内网证书每次新生成，只在临时目录里，跑完删掉
    const ca = spawnSync(env('IM_ITEST_IMCTL'), ['ca', 'init', '--host', '127.0.0.1', '--data-dir', dataDir], { encoding: 'utf8' })
    if (ca.error) throw ca.error
    if (ca.status !== 0) throw new Error(`imctl ca init 失败：${ca.stdout}${ca.stderr}`)

    const migrate = spawnSync(bin, ['migrate'], { env: serverEnv, encoding: 'utf8' })
    if (migrate.error) throw migrate.error
    if (migrate.status !== 0) throw new Error(`imserver migrate 失败：${migrate.stdout}${migrate.stderr}`)
    const password = randomPassword()
    mysql(seedSQL(password), db)

    const serve = start('serve')
    const worker = start('worker')
    const deadline = Date.now() + 30_000
    for (;;) {
      if (serve.exitCode !== null) throw new Error(`imserver serve 退出了（${serve.exitCode}），日志在 ${logDir}`)
      if (worker.exitCode !== null) throw new Error(`imserver worker 退出了（${worker.exitCode}），日志在 ${logDir}`)
      const ready = await fetch(`http://127.0.0.1:${port}/readyz`).then((r) => r.ok, () => false)
      if (ready) break
      if (Date.now() > deadline) throw new Error(`imserver 30 秒内没有就绪，日志在 ${logDir}`)
      await new Promise((r) => setTimeout(r, 200))
    }
    project.provide('serverPort', port)
    project.provide('password', password)
  } catch (e) {
    await stop()
    throw e
  }
  return stop
}
