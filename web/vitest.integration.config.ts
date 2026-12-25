// 联调测试：@im/core 对着真实的 imserver（serve + worker）跑，不用接口桩。和单元测试分开，pnpm test 不会跑它。
//
//   pnpm test:integration
//
// 需要 Node 24.7 以上，以及下面的环境变量（CI 里见 .github/workflows/ci.yml 的 integration 任务）；缺了或连不上就失败，不跳过：
//   IM_ITEST_SERVER            编译好的 imserver 路径
//   IM_ITEST_IMCTL             编译好的 imctl 路径，生成测试用的内网证书
//   IM_ITEST_MYSQL_DSN         MySQL 地址，到斜杠为止，例如 root:口令@tcp(127.0.0.1:3306)/；测试自己建临时库、用完删掉
//   IM_ITEST_MYSQL_CONTAINER   MySQL 容器的名字或 ID，建库和写测试账号用
//   IM_ITEST_REDIS_ADDR        Redis 地址
//   IM_ITEST_RABBITMQ_URL      RabbitMQ 地址
//   IM_ITEST_ES_URL            Elasticsearch 地址，镜像用 deploy/elasticsearch（带中文分词）；索引名是固定的，要用一个空的
//   IM_ITEST_LOG_DIR           可选，服务端日志放在哪
import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    environment: 'node',
    include: ['packages/core/integration/**/*.test.ts'],
    globalSetup: ['packages/core/integration/setup.ts'],
    fileParallelism: false, // 几个文件用同一批账号，同时登录会互相挤下线
    retry: 0,
    testTimeout: 30_000,
    hookTimeout: 30_000,
    teardownTimeout: 30_000,
  },
})
