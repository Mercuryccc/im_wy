# 局域网 IM 工作台

单位内网专用的聊天与协同系统：单聊、群聊、文件、公告、文件库、管理后台、审计、开放平台与统一认证、AI 助手；服务器都连不上时，桌面端和手机端自动切到局域网直连。

## 资料

| 文件 | 内容 |
| --- | --- |
| [docs/产品需求文档.md](docs/产品需求文档.md) | 做什么、业务规则、上线门槛 |
| docs/V1技术设计.md | 怎么做：模块、表、协议、安全、部署（暂未放进仓库） |
| [docs/V1开发计划.md](docs/V1开发计划.md) | 按功能模块分工：每个交付项谁做、依赖什么、怎样算完成 |
| [docs/prototype/局域网 IM 工作台原型.html](docs/prototype/) | 全部界面原型，用浏览器打开 |
| [docs/api/](docs/api/README.md) | 接口文档：通用约定、WebSocket 帧、各模块 HTTP 接口 |

## 目录

```text
server/      Go 服务端（im-server、im-worker、imctl）
  cmd/         imserver（worker 子命令即 im-worker）、imctl
  internal/    各业务模块；protocol 是前后端协议的唯一定义
  migrations/  数据库迁移（golang-migrate，只向前）
  queries/     SQL 语句（sqlc 生成 Go 代码）
web/         pnpm 工作区：packages/protocol（生成的协议类型）、core、ui，apps/client、admin（C 建立）
desktop/     Tauri 2 Windows 客户端（C 建立）
android/     安卓 App，Kotlin（B 建立，目前还没有）
harmony/     鸿蒙 App，ArkTS（B 建立，目前还没有）
deploy/      Compose 文件、自建镜像、离线打包脚本
docs/        需求、计划、原型、接口文档
```

## 开发

需要 GNU make、Go（版本见 `server/go.mod`）、Docker 与 Compose v2；前端另需 Node.js 和 pnpm；Windows 客户端另需在 Windows 上装 Rust 和 Tauri 2 的构建依赖；安卓和鸿蒙 App 另需各自的开发环境（由 B 在「工程与技术验证」里确定）。

首次准备：

- 装 Go：版本不低于 `server/go.mod` 的 `go` 行，从 go.dev 下载；ARM64 处理器的 Windows 电脑装 `windows-arm64` 版。
- Go 依赖和生成 TypeScript 用的 tygo 已登记在 `server/go.mod`、`server/go.sum`，在 `server/` 下运行 `go mod download` 即可。
- 代码检查用 golangci-lint，版本和 `.github/workflows/ci.yml` 里的一致（必须是用不低于 go.mod 里 Go 版本编译的发行版）。
- sqlc 和 golang-migrate 在第一个建表的交付项里登记，版本号按技术验证锁定的填写，提交 go.mod 和 go.sum：

```bash
go get -tool github.com/sqlc-dev/sqlc/cmd/sqlc@<版本>
go get -tool github.com/golang-migrate/migrate/v4/cmd/migrate@<版本>
go mod tidy
```

常用命令：

| 命令 | 作用 |
| --- | --- |
| `make dev` | 起本地依赖服务（MySQL、Redis、RabbitMQ、Elasticsearch、Gotenberg）并运行 im-server，访问 http://127.0.0.1:8080/healthz |
| `make stub` | 只运行接口桩（数据在内存里），不需要 Docker，供客户端联调；示例账号和行为见 [docs/api/stub.md](docs/api/stub.md) |
| `make gen` | 由 Go 协议结构体生成 TypeScript 类型，有 SQL 时生成 sqlc 代码 |
| `make lint test` | 代码检查和单元测试，提合并请求前必须通过 |
| `make deps-down` | 停掉本地依赖服务 |
| `make web-dev` | 起浏览器端 dev server（127.0.0.1:5173；管理后台 `make web-admin-dev` 5174） |
| `make web-lint test` | 前端 ESLint 与 Vitest 单测 |
| `make desktop-dev` | 运行桌面壳（Tauri 窗口加载 5173；需 Rust，见 desktop/README.md） |

Elasticsearch 的版本要和 IK 分词插件一致，在「工程与技术验证 · 验证：搜索、异步任务与并发」锁定后填进 `deploy/dev.env`，在此之前 `make dev` 会提示先填版本。

## 协作

- 一个交付项一个分支，命名 `<模块前缀>-<交付项短名>`；提交信息用中文，第一行写模块名和做了什么。
- 改了接口就在同一个合并请求里更新 `docs/api/` 和协议结构体，并运行 `make gen`。
- 详细规则见开发计划「协作约定」「给 agent 的工作规则」。
