# tools/webperf

「浏览器端端到端测试与兼容性」的内存和 CPU 检查：对着接口桩，用真的浏览器（无界面模式）打开构建好的聊天页，走一遍大群、大量历史、来回切换和挂机，打印一张表。只用 Node 自带的能力，不装依赖。数据全部虚构。

只能连本机（localhost、127.0.0.1）的接口桩，别的地址直接拒绝：脚本会用系统管理员的账号新建几百个人、发上万条消息。本机上跑着的真实服务端也不要连。

## 用法

先构建网页，再让接口桩同时提供网页：

```bash
make web-build
mkdir -p /tmp/web && cp -r web/apps/client/dist /tmp/web/client && cp -r web/apps/admin/dist /tmp/web/admin
cd server && IM_STUBS=on IM_HTTP_ADDR=127.0.0.1:8080 IM_WEB_DIR=/tmp/web go run ./cmd/imserver serve
```

另开一个终端（密码是接口桩示例账号的，见 docs/api/stub.md）：

```bash
IM_STUB_PASSWORD=… node tools/webperf/run.mjs                    # Edge，500 人的群、1 万条消息、前台后台各挂机 10 分钟
IM_STUB_PASSWORD=… node tools/webperf/run.mjs --browser chrome --idle 30 --hidden 30 --every 2
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--server` | `http://localhost:8080` | 接口桩的地址；要用 localhost，登录用的 Cookie 才保存得下来 |
| `--browser` | `edge` | `edge`、`chrome`，或浏览器程序的完整路径（要是 Chromium 内核） |
| `--members` | 500 | 人多的群有几个人；接口桩的群上限固定是 500，再多建不成 |
| `--messages` | 10000 | 消息多的群有几条 |
| `--switches` | 200 | 两个会话来回切换几次 |
| `--rounds` | 30 | 各个页面轮流打开几遍 |
| `--idle`、`--hidden` | 10 | 开着页面、页面在后台各挂机几分钟，0 是不挂 |
| `--every` | 10 | 挂机时每隔几秒来一条消息 |

每跑一次都在接口桩里新建人和群，跑几次以后重启一下接口桩（虚构的手机号够建 7000 多人，用完了会提示）。有一条消息没发成，脚本就报错停下，不会打印少了消息的数。挂机期间不要让电脑睡眠。

## 怎么看

- **JS 堆**：强制回收以后还占着的。来回切换、轮流打开页面前后应该差不多；一直涨说明有东西没放掉。收到的消息会留在内存里，每 1000 条约涨 1 MB 是正常的。
- **页面进程**：渲染进程的专用内存（Linux 上是常驻内存），不含浏览器自己的进程和显卡进程。
- **页面节点、事件监听**：消息列表只画看得见的那些，条数再多也不应该跟着涨。
- **平均 CPU**：渲染进程的全部线程，一个核算 100%。
- **超过 50 毫秒的卡顿**：这一步里主线程连续占用超过 50 毫秒的次数。

量到的数和电脑有关，只在同一台电脑上比较前后。
