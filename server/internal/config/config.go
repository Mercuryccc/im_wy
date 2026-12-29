// Package config 从环境变量读取服务配置。
package config

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"im/server/internal/protocol"
)

// Config 是 im-server 和 im-worker 共用的配置。
type Config struct {
	// HTTPAddr 是 HTTP 监听地址，环境变量 IM_HTTP_ADDR，默认 ":8080"。
	// 设了 HTTPSAddr 时，这个地址只提供根证书下载（/ca），其余请求跳转到 HTTPS，服务器上设为 ":80"。
	HTTPAddr string
	// HTTPSAddr 是 HTTPS 监听地址，环境变量 IM_HTTPS_ADDR，服务器上设为 ":443"；证书由 imctl ca init 生成在数据目录里，
	// 没有时拒绝启动。不设置时（本机开发、测试）全部接口用 HTTP 提供在 HTTPAddr 上，启动时在日志里警告。
	HTTPSAddr string
	// P2PPlatforms 是参与降级直连的终端类型（docs/api/offline.md），环境变量 IM_P2P_PLATFORMS，用逗号分隔，默认只有 windows；
	// 手机端的降级直连验证通过后加上 android、harmony。
	P2PPlatforms []string
	// ShutdownTimeout 是收到停止信号后等待请求处理完的最长时间，
	// 环境变量 IM_SHUTDOWN_TIMEOUT（Go 时长格式，如 "15s"），默认 15 秒。
	ShutdownTimeout time.Duration
	// Stubs 为 true 时挂上接口桩（server/internal/stub）：按内存里的示例数据响应，
	// 不连数据库，供客户端在真实实现合并前联调，见 docs/api/stub.md。
	// 环境变量 IM_STUBS，取 on、true 或 1 时开启，默认关闭；生产环境不得开启。
	Stubs bool
	// MySQLDSN 是 MySQL 地址，go-sql-driver/mysql 的 DSN 格式，例如 im:密码@tcp(127.0.0.1:3306)/im；
	// 环境变量 IM_MYSQL_DSN。imserver migrate 和不开接口桩的 imserver serve 必须设置；
	// 时区、字符集和隔离级别由程序统一设置（internal/mysql），DSN 里不用写。DSN 含口令，不要写进日志。
	MySQLDSN string
	// MySQLAdminDSN 是能建表、能授权、能读 mysql 库的账号，只有 imserver migrate 用，环境变量 IM_MYSQL_ADMIN_DSN。设置后用它迁移，
	// 迁移完把 MySQLDSN 的账号限制成只能读写数据，对操作日志 audit_log 只能查和写（internal/mysql 的 AppGrants）；
	// 不设时用 MySQLDSN 迁移，也不改权限（本机测试、CI）。服务器上必须设置。
	MySQLAdminDSN string
	// MySQLAuditDSN 是 imctl audit prune 用的账号，环境变量 IM_MYSQL_AUDIT_DSN；imserver migrate 时也设了的话，
	// 给它 audit_log 的查询、写入、删除和 settings 的查询权限。
	MySQLAuditDSN string
	// ClientDir 是客户端目录：离线包里的发布清单 release.json 和安装包、签名、接入文档（docs/api/http/client.md）。
	// 环境变量 IM_CLIENT_DIR；不设置时不提供客户端版本和安装包。服务器上的具体路径由「imctl、离线包、备份恢复与升级」定。
	ClientDir string
	// WebDir 是网页目录，环境变量 IM_WEB_DIR：下面的 client、admin 是聊天页和管理后台的前端构建产物
	// （docs/api/README.md「网页」）。不设置时不提供网页，只有接口；缺了哪一个都拒绝启动。
	WebDir string
	// RedisAddr 是 Redis 地址（host:port），环境变量 IM_REDIS_ADDR；RedisPassword 是访问密码，环境变量 IM_REDIS_PASSWORD。
	// 不开接口桩的 imserver serve 和 imserver worker 必须设置地址。密码不要写进日志。
	RedisAddr     string
	RedisPassword string
	// RabbitMQURL 是 RabbitMQ 地址，例如 amqp://im:密码@127.0.0.1:5672/；环境变量 IM_RABBITMQ_URL。
	// 不开接口桩的 imserver serve 和 imserver worker 必须设置。含口令，不要写进日志。
	RabbitMQURL string
	// ESURL 是 Elasticsearch 地址，例如 http://127.0.0.1:9200，环境变量 IM_ES_URL；ESUser、ESPassword 是账号和密码，
	// 环境变量 IM_ES_USER（默认 elastic）、IM_ES_PASSWORD，密码不要写进日志。不设置地址时搜索功能关闭（搜索接口返回
	// unavailable，也不建索引），其余功能照常；服务器上必须设置，由 imctl install 生成。
	ESURL      string
	ESUser     string
	ESPassword string
	// DictAddr 是给 Elasticsearch 的 IK 分词插件拉取扩展词典（部门名和人员姓名）的监听地址，环境变量 IM_DICT_ADDR，如 ":8081"；
	// 不设置时不提供。没有登录校验，只能监听在容器内网，不能映射到宿主机；镜像里的 IK_DICT_URL 指到这里。
	DictAddr string
	// GotenbergURL 是 Gotenberg 的地址，例如 http://127.0.0.1:3000，环境变量 IM_GOTENBERG_URL。im-server 和 im-worker 要设成一样；
	// 不设置时不转换 Office 文件，它们的预览状态是 unsupported，其余功能照常；服务器上必须设置，由 imctl install 生成。
	// Gotenberg 没有登录校验、收到的是文件明文，只能放在容器内网，不能映射到宿主机。
	GotenbergURL string
	// HostName 是这台服务器的主机名，后台概览和 CPU 告警里显示，环境变量 IM_HOST_NAME，由 imctl install 写入；
	// 容器里取不到宿主机的名字，不设置时为空。
	HostName string
	// OpsSocket 是给本机 imctl 回写集群状态、备份结果的 Unix 套接字，环境变量 IM_OPS_SOCKET，服务器上设为 /run/im/ops.sock，
	// 由 imctl install 写入；不设置时不监听（本机开发、测试）。令牌在数据目录的 keys/ops-token 里。
	OpsSocket string
	// SSOIssuer 是统一认证的签发方，也就是接入系统里配置的本系统地址，如 https://im.local（docs/api/sso.md），环境变量 IM_SSO_ISSUER；
	// 不设置时用服务器证书里的第一个主机名。接入系统配置好以后不能随意改。
	SSOIssuer string
	// DataDir 是数据目录（技术设计「加密存储」）：keys/kek 主密钥、tmp/ 上传中的块、blobs/ 加密后的文件；
	// 环境变量 IM_DATA_DIR，默认 /data。im-server 和 im-worker 用同一个目录；主密钥由 imctl install 生成，不存在时拒绝启动。
	DataDir string
	// WorkerMemory 是 im-worker 的内存软上限，字节，环境变量 IM_WORKER_MEMORY_MB（只写数字，单位 MB），默认 4096：接近它时多回收，
	// 不是硬限制。解大图、转文件用掉的内存回收得慢，不设会越占越多。容器的内存上限要比它多留出抽 PDF 正文的子进程用的（最多两个，每个约 1.5 GB）。
	WorkerMemory int64
}

// FromEnv 读取环境变量，未设置的项用默认值。
func FromEnv() (Config, error) {
	c := Config{
		HTTPAddr:        ":8080",
		ShutdownTimeout: 15 * time.Second,
		DataDir:         "/data",
		ESUser:          "elastic",
		WorkerMemory:    4096 << 20,
	}
	if v := os.Getenv("IM_WORKER_MEMORY_MB"); v != "" {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n < 512 {
			return Config{}, fmt.Errorf("IM_WORKER_MEMORY_MB 只写数字，单位 MB，不小于 512，当前为 %q", v)
		}
		c.WorkerMemory = n << 20
	}
	if v := os.Getenv("IM_HTTP_ADDR"); v != "" {
		c.HTTPAddr = v
	}
	c.HTTPSAddr = os.Getenv("IM_HTTPS_ADDR")
	c.P2PPlatforms = strings.Split(cmp.Or(os.Getenv("IM_P2P_PLATFORMS"), protocol.PlatformWindows), ",")
	for _, p := range c.P2PPlatforms {
		if p != protocol.PlatformWindows && p != protocol.PlatformAndroid && p != protocol.PlatformHarmony {
			return Config{}, fmt.Errorf("IM_P2P_PLATFORMS 只能取 windows、android、harmony，用逗号分隔，当前为 %q", os.Getenv("IM_P2P_PLATFORMS"))
		}
	}
	if v := os.Getenv("IM_SHUTDOWN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("IM_SHUTDOWN_TIMEOUT 格式不对（应如 15s）：%w", err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("IM_SHUTDOWN_TIMEOUT 必须大于 0，当前为 %s", v)
		}
		c.ShutdownTimeout = d
	}
	c.MySQLDSN = os.Getenv("IM_MYSQL_DSN")
	c.MySQLAdminDSN = os.Getenv("IM_MYSQL_ADMIN_DSN")
	c.MySQLAuditDSN = os.Getenv("IM_MYSQL_AUDIT_DSN")
	c.ClientDir = os.Getenv("IM_CLIENT_DIR")
	c.WebDir = os.Getenv("IM_WEB_DIR")
	c.RedisAddr = os.Getenv("IM_REDIS_ADDR")
	c.RedisPassword = os.Getenv("IM_REDIS_PASSWORD")
	c.RabbitMQURL = os.Getenv("IM_RABBITMQ_URL")
	c.ESURL = os.Getenv("IM_ES_URL")
	c.ESPassword = os.Getenv("IM_ES_PASSWORD")
	c.DictAddr = os.Getenv("IM_DICT_ADDR")
	c.GotenbergURL = os.Getenv("IM_GOTENBERG_URL")
	c.HostName = os.Getenv("IM_HOST_NAME")
	c.OpsSocket = os.Getenv("IM_OPS_SOCKET")
	if v := os.Getenv("IM_SSO_ISSUER"); v != "" {
		if u, err := url.Parse(v); err != nil || u.Hostname() == "" || v != "https://"+u.Host {
			return Config{}, fmt.Errorf("IM_SSO_ISSUER 只写 https://主机名[:端口]，结尾不带 /，当前为 %q", v)
		}
		c.SSOIssuer = v
	}
	if v := os.Getenv("IM_ES_USER"); v != "" {
		c.ESUser = v
	}
	if v := os.Getenv("IM_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	switch v := os.Getenv("IM_STUBS"); v {
	case "", "off", "false", "0":
	case "on", "true", "1":
		c.Stubs = true
	default:
		return Config{}, fmt.Errorf("IM_STUBS 只能取 on 或 off，当前为 %q", v)
	}
	return c, nil
}
