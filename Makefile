# 局域网 IM 工作台 · 开发命令
#
# 需要：GNU make、Go（版本见 server/go.mod）、Docker 与 Compose v2；
# 前端部分（「前端工程骨架与设计令牌」起）另需 Node.js 和 pnpm；Windows 客户端（「Windows 客户端工程骨架」起）另需
# 在 Windows 上装 Rust 和 Tauri 2 的构建依赖；安卓和鸿蒙 App 的构建环境由 B 在「工程与技术验证」里确定。首次准备见 README.md。

SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

COMPOSE := docker compose -f deploy/compose.dev.yml --env-file deploy/dev.env

.PHONY: help dev stub deps-up deps-down gen check-gen lint test desktop-dev desktop-lint desktop-check web-dev web-admin-dev web-lint web-typecheck web-test web-build release

help: ## 列出可用命令
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

dev: deps-up ## 起本地依赖服务，迁移数据库，并在前台运行 im-server
	cd server && export IM_MYSQL_DSN="$${IM_MYSQL_DSN:-im:$$(sed -n 's/^MYSQL_PASSWORD=//p' ../deploy/dev.env)@tcp(127.0.0.1:3306)/im}" \
	  && go run ./cmd/imserver migrate && go run ./cmd/imserver serve

stub: ## 只运行接口桩（不需要 Docker），供客户端联调，见 docs/api/stub.md
	cd server && IM_STUBS=on go run ./cmd/imserver serve

deps-up: deploy/dev.env ## 起 MySQL、Redis、RabbitMQ、Elasticsearch、Gotenberg
	$(COMPOSE) up -d --build --wait

deps-down: deploy/dev.env ## 停掉本地依赖服务（数据卷保留）
	$(COMPOSE) down

# deploy/dev.env 不提交（仓库是公开的）：第一次运行时由 deploy/dev.env.example 生成，留空的 *_PASSWORD 填随机串，其余照抄；已存在就不动。
deploy/dev.env:
	@while IFS= read -r line || [[ -n "$$line" ]]; do \
	  if [[ "$$line" =~ ^[A-Z_]+_PASSWORD=$$ ]]; then printf '%s%s\n' "$$line" "$$(od -An -N12 -tx1 /dev/urandom | tr -d ' \n')"; \
	  else printf '%s\n' "$$line"; fi; \
	done < deploy/dev.env.example > $@
	@echo "已由 deploy/dev.env.example 生成 deploy/dev.env（口令随机，只在本机）；Elasticsearch 版本要自己填 ES_VERSION"

gen: ## 由 Go 协议结构体生成 TypeScript 类型；有 SQL 时生成 sqlc 代码
	mkdir -p web/packages/protocol/src
	cd server && go tool tygo generate
	cd server && if compgen -G "queries/*.sql" > /dev/null; then go tool sqlc generate; fi

check-gen: gen ## CI 用：生成后不能有未提交的差异
	@git diff --exit-code -- web/packages/protocol server/internal/db \
	  || (echo "协议或 SQL 改了但没有提交生成结果，请运行 make gen 后提交" && exit 1)
	@test -z "$$(git ls-files --others --exclude-standard -- web/packages/protocol server/internal/db)" \
	  || (echo "有新生成的文件没有提交，请运行 make gen 后提交" && exit 1)

lint: ## 代码检查
	cd server && golangci-lint run ./...

test: ## 单元测试
	cd server && go test ./...

web-dev: ## 起浏览器端 dev server（apps/client，127.0.0.1:5173）
	cd web && pnpm run dev:client

web-admin-dev: ## 起管理后台 dev server（apps/admin，127.0.0.1:5174）
	cd web && pnpm run dev:admin

web-lint: ## 前端代码检查（ESLint）
	cd web && pnpm run lint

web-typecheck: ## 前端类型检查（有 typecheck 脚本的包；应用的类型检查随 pnpm run build）
	cd web && pnpm run typecheck

web-test: ## 前端单元测试（Vitest）
	cd web && pnpm run test

web-build: ## 前端构建（client + admin）
	cd web && pnpm run build

desktop-dev: ## 运行桌面壳（先起 apps/client 的 dev server，见 desktop/README.md）
	cd desktop/src-tauri && cargo run

desktop-lint: ## 桌面端 clippy 检查（CI 同款）
	cd desktop/src-tauri && cargo clippy --all-targets -- -D warnings

desktop-check: ## 桌面端单元测试（默认特性；SQLCipher 加密验证在 CI 用 --all-features）
	cd desktop/src-tauri && cargo test

release: ## 产出离线包（「部署、运维与高可用 · imctl、离线包、备份恢复与升级」实现）
	@echo "make release 在「部署、运维与高可用 · imctl、离线包、备份恢复与升级」实现：产出镜像、imctl、Windows 安装包、校验和与签名" && exit 1
