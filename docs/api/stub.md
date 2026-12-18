# 接口桩（联调用）

**状态**：接口桩。代码在 `server/internal/stub`，提供方 A。使用方是这两类交付项：

- C 的「账号、组织与登录 · 连接层、登录与注册页」；
- B 的「工程与技术验证 · 手机端工程骨架与协议客户端」「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」。

接口桩按 [http/auth.md](http/auth.md) 的协议响应，目前覆盖登录。数据只放在内存里，不连数据库，重启后恢复成下面的示例数据。

- 「账号、登录与终端」的真实实现合并时，删掉这里对应的路由。
- 全部真实实现合并后，删除 `server/internal/stub` 和本文件。
- 改了接口桩的行为，要同步本文件。

## 启动

```bash
make stub    # 即 cd server && IM_STUBS=on go run ./cmd/imserver serve
```

- 不需要 Docker 和任何依赖服务。
- 默认监听 `:8080`，局域网里的手机和其他电脑也能连：REST 为 `http://<运行接口桩的电脑>:8080/api/v1/...`。可用 `IM_HTTP_ADDR` 改端口。
- 环境变量 `IM_STUBS` 取 `on`、`true` 或 `1` 时开启，默认关闭；开启时启动日志有一条警告。**生产环境不得开启。**
- 浏览器端：
  - 用前端开发服务器把 `/api` 代理到接口桩，让页面和接口同源。
  - Cookie `im_rt` 带 `Secure` 属性，浏览器只在 `https` 或 `http://localhost` 下保存它，所以开发时用 localhost 打开页面。

## 示例账号

全部示例账号的密码都是 `Test1234`。

| 工号 | 姓名 | 用户 ID | 用途 |
| --- | --- | --- | --- |
| IT0021 | 王强 | 9 | 系统管理员（`/me` 的 `roles` 为 `sysadmin`） |
| IT0002 | 李娜 | 21 | 信息技术部（部门 ID 3）的部门管理员 |
| IT0012 | 张伟 | 17 | 普通用户 |
| IT0031 | 刘洋 | 31 | 首次登录必须改密：登录返回 `must_change_password: true`；改密后正常 |
| IT0040 | 吴涛 | — | 注册申请被退回：登录返回 `registration_rejected`，`details.reason` 为退回原因 |
| IT0041 | — | — | 注册申请审核中：登录返回 `registration_pending` |

## 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `POST /api/v1/auth/login` | 校验工号和密码。<br>连续输错 5 次锁定 15 分钟：前 4 次返回 `wrong_password` 和剩余次数，第 5 次起返回 `account_locked`。工号不存在时同样计数，结果相同。<br>每类终端（`windows`、`web`、`mobile`）上限 1 个：同类新登录让旧终端的令牌失效。<br>`device.id` 属于同一账号、同一终端类型时沿用。<br>浏览器端的刷新令牌放在 Cookie `im_rt` 里，不在响应体里 |
| `POST /api/v1/auth/refresh` | 刷新令牌一次性使用，换发新的，有效期从本次刷新起算 30 天。<br>刷新后旧的访问令牌也立即失效。<br>已换发过的旧刷新令牌再次出现时，吊销该终端的整个会话 |
| `POST /api/v1/auth/logout` | 吊销本终端的令牌，清除 `im_rt`；总是返回 204 |
| `GET /api/v1/auth/me` | 返回当前用户和角色；必须先改密的账号也能调 |
| `POST /api/v1/auth/password` | 按默认规则校验新密码：8 位以上、含大小写字母、含数字、不能与工号相同（不区分大小写）。<br>当前密码输错计入登录的失败次数。<br>成功后清除 `must_change_password`，本账号其他终端的令牌失效 |
| `GET /api/v1/auth/password-policy` | 固定返回默认规则：`{"min_length": 8, "rules": ["upper_lower", "digit", "not_username"]}` |

WebSocket 的接口桩合并前，被挤下线、改密时其他终端不会收到 `kicked`，只是令牌失效。

## 不模拟的部分

下面这些在接口桩里不会出现，客户端先按文档写，等真实实现合并后再联调：

- 频率限制 `rate_limited`；
- 不允许的网段 `ip_not_allowed`；
- 停用账号 `account_disabled`；
- 管理员设为“拒绝新登录”时的 `device_limit_reached`；
- 远程擦除 `device_wiped`；
- 浏览器端登录同时建立的单点登录会话（不下发 `im_sso`）；
- 本人终端列表、自助注册等 `/api/v1/auth` 的其余接口；
- 操作日志。

## 待确认

接口桩先按最保守的方式做，以下由 A 在「账号、组织与登录 · 账号、登录与终端」实现时确认，定了同步写进 http/auth.md：

1. 刷新令牌后，旧的访问令牌是立即失效，还是到期前仍可用。接口桩：立即失效。
2. 连续输错达到次数的那一次，返回 `account_locked`，还是先返回 `wrong_password`（剩余 0 次）。接口桩：直接返回 `account_locked`。
3. 时间格式：协议结构用 Go 的 `time.Time`，输出时会省略末尾的 0（例如 `.340Z` 输出为 `.34Z`，整秒时没有小数部分），与 [README.md](README.md)「数据类型」的“服务端输出带毫秒”不完全一致。
   - 客户端本来就要能解析任意位数的小数秒，联调不受影响。
   - 要不要改成固定 3 位毫秒的时间类型，涉及全部协议结构，属于协议变更。
