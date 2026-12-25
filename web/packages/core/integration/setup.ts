/**
 * 联调测试的环境（vitest globalSetup）：建临时数据库 → imctl ca init → imserver migrate → 写测试账号 → 起 serve 和 worker。
 * 平时只能有一个 serve：应用消息由 im-server 从 message_pushes 表里取出来推送，多开一个会被它抢走，这边的终端就收不到。
 * 少一项配置、连不上服务或服务起不来都直接报错，不跳过。跑法见 vitest.integration.config.ts。
 */
import { spawnSync, type ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import type { TestProject } from 'vitest/node'
import { randomPassword, seedSQL } from './accounts'
import { freePort, start, stop, waitReady } from './server'

declare module 'vitest' {
  interface ProvidedContext {
    /** imserver 的监听端口（127.0.0.1）。 */
    serverPort: number
    /** imserver 的环境变量里这次运行自己定的那些；用例要另起一个服务端时用。 */
    serverEnv: Record<string, string>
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

export default async function setup(project: TestProject): Promise<() => Promise<void>> {
  const bin = env('IM_ITEST_SERVER')
  const db = `im_itest_${randomBytes(4).toString('hex')}`
  const dataDir = mkdtempSync(path.join(tmpdir(), 'im-itest-'))
  const logDir = process.env.IM_ITEST_LOG_DIR ?? dataDir
  mkdirSync(logDir, { recursive: true })
  mkdirSync(path.join(dataDir, 'keys'))
  writeFileSync(path.join(dataDir, 'keys', 'kek'), randomBytes(32).toString('base64'), { mode: 0o600 })

  const port = await freePort()
  const overrides = {
    IM_ITEST_LOG_DIR: logDir,
    IM_STUBS: '',
    IM_HTTP_ADDR: `127.0.0.1:${port}`,
    IM_DATA_DIR: dataDir,
    IM_MYSQL_DSN: `${env('IM_ITEST_MYSQL_DSN')}${db}`,
    IM_REDIS_ADDR: env('IM_ITEST_REDIS_ADDR'),
    IM_RABBITMQ_URL: env('IM_ITEST_RABBITMQ_URL'),
    IM_ES_URL: env('IM_ITEST_ES_URL'),
  }
  const children: Record<string, ChildProcess> = {}
  const stopAll = async (): Promise<void> => {
    await Promise.all(Object.values(children).map(stop))
    mysql(`DROP DATABASE IF EXISTS ${db};`)
    rmSync(dataDir, { recursive: true, force: true })
  }

  mysql(`CREATE DATABASE ${db};`)
  try {
    // 内网证书每次新生成，只在临时目录里，跑完删掉
    const ca = spawnSync(env('IM_ITEST_IMCTL'), ['ca', 'init', '--host', '127.0.0.1', '--data-dir', dataDir], { encoding: 'utf8' })
    if (ca.error) throw ca.error
    if (ca.status !== 0) throw new Error(`imctl ca init 失败：${ca.stdout}${ca.stderr}`)

    const migrate = spawnSync(bin, ['migrate'], { env: { ...process.env, ...overrides }, encoding: 'utf8' })
    if (migrate.error) throw migrate.error
    if (migrate.status !== 0) throw new Error(`imserver migrate 失败：${migrate.stdout}${migrate.stderr}`)
    const password = randomPassword()
    mysql(seedSQL(password), db)

    children.serve = start('serve', 'serve', overrides)
    children.worker = start('worker', 'worker', overrides)
    await waitReady(port, children)
    project.provide('serverPort', port)
    project.provide('serverEnv', overrides)
    project.provide('password', password)
  } catch (e) {
    await stopAll()
    throw e
  }
  return stopAll
}
