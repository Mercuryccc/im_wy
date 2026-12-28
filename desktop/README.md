# 桌面端（Tauri 2）

Windows 桌面客户端：加载 `web/apps/client` 的 Vue 界面，Rust 只做浏览器做不到的系统能力（托盘、截图、SQLCipher 本地库、局域网直连、自动更新）。

## 环境

- 本交付项的「前端统一入口」（web/packages/core 里判断浏览器/Tauri 的 transport、store、notifier 适配）依赖 eng-web-skeleton 的 pnpm 工作区；其未合并前，本目录先用壳内占位页开发壳本身。

- Rust stable（打包与正式开发用 `x86_64-pc-windows-msvc`，需要 Visual Studio Build Tools；本机只有 gnu 工具链时可做开发期编译，打包在 CI 的 windows 任务上完成）。
- WebView2 Runtime（Win10/11 一般自带）。
- 前端界面属于 `web/apps/client`（eng-web-skeleton，本人负责，评审见计划协作约定）；本目录不写界面。

## 开发

`tauri.conf.json` 的 `build.devUrl` 指向 `http://127.0.0.1:5173`，即 apps/client 的 Vite dev server：

```bash
# 1. 先起前端（apps/client 就绪后）
cd web && pnpm --filter client dev

# 2. 再跑桌面壳（也可以用 tauri-cli：cargo tauri dev）
cd desktop/src-tauri && cargo run --no-default-features
```

- `frontendDist` 暂指向壳内占位页 `app-dist/`（Tauri 要求该目录存在才能编译）；apps/client 构建产物就绪后把它切成 `../web/apps/client/dist`。
- 一定要带 `--no-default-features`：默认特性是正式构建用的，页面取内嵌的 `app-dist`，还会读注册表里的服务器地址，并和已安装的客户端抢“只运行一个程序”的名字（开着正式客户端时，它只会叫出那个窗口就退出）。
- 前端没起时窗口报加载错误，壳本身照常运行；本地想单独看壳，可 `python -m http.server 5173 -d app-dist` 起占位页。
- `make dev` 起服务端后即可联调登录。

| 命令 | 作用 |
| --- | --- |
| `make desktop-dev` | 运行桌面壳 |
| `make desktop-lint` | 桌面端 clippy 检查（CI 同款） |
| `make desktop-check` | 桌面端单元测试（默认特性；SQLCipher 加密验证在 CI 用 `--all-features`，「验证：Tauri 桌面能力」起） |

## 打包（「安装包、自动更新与下载页」（ops-installer）实现）

`tauri.conf.json` 的 `bundle.targets` 目前是 `["msi"]`；MSI 需 MSVC 工具链和 WiX，正式打包命令、根证书装入、代码签名和自动更新在 C-08 做。

## 待确认

1. `identifier`（现为 `cn.imwy.desktop`）和 `productName`（现为 IMWorkbench）：以技术设计「桌面端要点」为准，该文档暂未入库。
2. 窗口标题「IM 工作台」为占位；文案照原型（Desktop 界面）。图标用网页端同一个标志（`web/apps/client/src/assets/logo.svg`），`icons/` 里各尺寸都由它直接按大小画出来，不是大图缩小；`icon.ico` 带 16、20、24、32、40、48、64、256。换标志时重新导出：运行 `python desktop/src-tauri/scripts/gen_icons.py`（只用标准库），用浏览器打开它给出的本机地址，页面写“完成”就好了，`icons/` 里的四个 PNG 和 `icon.ico` 一起换掉；再在 `desktop/src-tauri` 里跑 `cargo test --test tray_test`，它核对 `icon.ico` 里八种尺寸都在。重新编译后，资源管理器可能还显示旧图标，那是 Windows 的图标缓存。

## 连接哪台服务器

- 开发时页面来自 Vite（`devUrl`），接口由 Vite 代理到本机服务端，不用配置。
- 正式构建从注册表 `HKLM\Software\IMWorkbench` 的 `ServerUrl` 读服务器地址（由安装包写入），没有时用编译时的环境变量 `IM_SERVER_URL`。格式是 `https://主机[:端口]`，主机写主机名或 IPv4 地址，不支持 IPv6；只有本机可以用 `http`。
- 页面的安全策略（`tauri.conf.json` 的 `csp`）只允许连自己和这台服务器（`src/plugins/server.rs`）。
- 版本号写在 `Cargo.toml`、`tauri.conf.json` 和 `web/apps/client/package.json`，三处要一起改，`tests/server_test.rs` 会检查。
