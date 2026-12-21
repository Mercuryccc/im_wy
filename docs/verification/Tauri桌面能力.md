# 验证：Tauri 桌面能力

**状态**：原型完成；自动化用例全部通过，两项验收需人工/硬件确认（见下）。

## 环境

| 项 | 值 |
| --- | --- |
| 本机 | Windows 10（19045），rustc 1.100.1 `x86_64-pc-windows-gnu`（WinLibs gcc，无 MSVC） |
| 本机用途 | 开发期编译、运行、单测（默认特性） |
| CI | GitHub `windows-latest`（自带 MSVC、Strawberry Perl、NASM）：`cargo clippy --all-targets -- -D warnings` + `cargo test --all-features` |
| Tauri | tauri 2.13.1 / tao 0.38 / webview2-com 0.39 |

本机限制：GNU 工具链下 `openssl-sys`（SQLCipher 的 vendored OpenSSL）编译失败——Git Bash 自带的 Perl 缺 `Locale/Maketext/Simple.pm`。SQLCipher 用例用 `sqlcipher` 特性门控，本机默认跳过；本机补装 Strawberry Perl 后可用 `cargo test --all-features` 跑全部用例，CI 上正常编译。打包（MSI/WiX）必须 MSVC，按「Windows 客户端工程骨架」在 CI 的 windows 任务上做。

代码位置：`desktop/src-tauri/src/plugins/`（tray、capture、store、updater；p2p 为空壳，属「验证：降级直连」/「直连插件、降级状态机与恢复合并」），测试在 `desktop/src-tauri/tests/plugins_test.rs`。

## 结论汇总

| 验证项 | 自动化 | 结论 |
| --- | --- | --- |
| capture：多显示器截图，坐标为物理像素 | `capture_returns_png_per_monitor` 通过（本机单屏：返回整块显示器 PNG，尺寸与矩形一致；「截图、标注与桌面端文件集成」起改为返回 RGBA，用例改名 `capture_returns_rgba_per_monitor`） | 开发机通过；**双缩放屏待人工** |
| store：密钥用 DPAPI 加密保存，不落明文 | `dpapi_roundtrip_and_tamper_detection` 通过（往返一致、密文≠明文、篡改 MAC 区被拒绝） | 通过 |
| store：本地库不能用普通 SQLite 打开 | `sqlcipher_db_is_encrypted_and_locked`（`--all-features`）：文件头非 SQLite 明文头、无密钥/错密钥读库报错 | CI 验证（本机受 Perl 限制） |
| updater：签名不对的更新包被拒绝 | `updater_accepts_valid_signature_and_rejects_tampered`、`updater_rejects_wrong_digest_format` 通过（合法签名通过；改包、改签名、格式错、用内置占位公钥全部拒绝） | 通过 |
| updater：大文件哈希内存恒定 | `updater_hashes_big_file_streaming` 通过（8 MB 分块读取，结果与整体一致；正式 4 GB 流程同路径） | 通过 |
| tray：关闭窗口最小化到托盘、常驻过夜不断线 | 无自动化（UI 行为） | **待人工**（步骤见下） |
| tray：WebView 隐藏后心跳不暂停 | 无自动化（依赖「同步引擎、发送队列与消息状态」im-core-sync 才有真实心跳） | **待人工**；已内置 Rust 侧 25 秒 keepalive 兜底（`tray::start_keepalive`，向页面派发 `im-keepalive` 事件） |
| 壳可编译可运行 | `cargo check`、`cargo clippy -D warnings` 通过；`cargo run` 在本机（GNU）启动成功，窗口加载占位页 | 通过 |

## 人工验证步骤

1. **托盘常驻过夜**：`make desktop-dev`（先起 apps/client 或占位页）→ 点窗口关闭按钮 → 确认窗口隐藏、托盘图标在 → 挂机过夜 → 次日托盘左键点击能唤回窗口，界面层连接仍活（联调后看会话能收到消息）。
2. **双缩放显示器截图**：两块缩放不同（如 100% + 150%）的显示器 → `cargo test capture_returns_rgba_per_monitor -- --nocapture` 打印每块显示器的矩形，核对与 Windows 显示设置的物理分辨率一致 → 按截图快捷键，每块显示器上的遮罩画面与实际内容无错位、无黑边，框选后发出的图片清晰、尺寸与框选的物理像素一致（「截图、标注与桌面端文件集成」起原来的 `capture_all_monitors` 命令已去掉）。
3. **SQLCipher 本地库**（有 Strawberry Perl 的机器或 CI）：`cargo test --all-features` → 三个用例全绿即验收「本地库文件不能用普通 SQLite 打开」。

## 备选方案（验收不通过时）

- 截图坐标错位：改用 Windows 图形捕获接口（Graphics Capture API），按显示器逐个捕获（开发计划已列该备选）。
- vendored OpenSSL 在 MSVC CI 失败：SQLCipher 改用 `bundled-sqlcipher` 链接内部预编译的 libcrypto，或按技术设计备选换本机加密方案；以 CI 实际结果为准。

## 待确认

1. **更新签名方案**：原型用 Ed25519 over「更新包 SHA-256 摘要」（流式算摘要，4 GB 内存占用恒定）。正式方案需与「imctl、离线包、备份恢复与升级」（ops-imctl，运维）的离线包签名格式对齐（技术设计未入库），内置公钥的分发与轮换方式由「安装包、自动更新与下载页」（ops-installer）定。
2. **keepalive 兜底是否保留**：WebView 隐藏后 Chromium 会节流页面定时器（长时间隐藏最小约 1 分钟一次），ws.md 要求 25 秒心跳，超时阈值 60 秒。「同步引擎、发送队列与消息状态」（im-core-sync）接上真实同步引擎后过夜实测再定去留。
3. **托盘「免打扰 1 小时」的生效范围**：菜单文案照原型；实际哪些会话静音由 @im/core 的会话设置决定，「托盘常驻、通知与开机自启」（bg-desktop-tray）与 im-core-sync 对齐。
4. **本机 MSVC**：如需本机打包或本机跑 `--all-features`，装 Visual Studio Build Tools（MSVC）与 Strawberry Perl；本卡不装，依赖 CI。
