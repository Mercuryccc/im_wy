// Command imserver 是业务服务入口。
//
// 子命令：
//
//	imserver serve    启动 HTTP 与 WebSocket 服务（im-server 容器，默认）
//	imserver worker   启动异步任务消费者（im-worker 容器）
//	imserver migrate  把数据库迁移到最新版本（升级时在主机上执行一次，见技术设计「升级与回滚」）
//	imserver version  打印版本号
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/client"
	"im/server/internal/config"
	"im/server/internal/health"
	"im/server/internal/httpapi"
	"im/server/internal/kv"
	"im/server/internal/mq"
	"im/server/internal/mysql"
	"im/server/internal/org"
	"im/server/internal/stub"
	"im/server/internal/version"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("imserver exited", "err", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd == "version" {
		fmt.Println(version.Version)
		return nil
	}

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "serve":
		return serve(ctx, cfg)
	case "worker":
		return worker(ctx, cfg)
	case "migrate":
		return migrateDB(ctx, cfg)
	default:
		return fmt.Errorf("未知子命令 %q，可用：serve、worker、migrate、version", cmd)
	}
}

func serve(ctx context.Context, cfg config.Config) error {
	var modules []func(*gin.Engine)
	if cfg.Stubs {
		// 接口桩自带全部模块的内存数据（含登录），不连数据库，所以不和真实模块混用。
		slog.Warn("接口桩已开启（IM_STUBS=on）：返回内存里的示例数据，只用于联调，生产环境不得开启")
		modules = append(modules, stub.New().Register)
	} else {
		db, err := openDB(ctx, cfg)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		if err := mysql.CheckMigrated(ctx, db); err != nil {
			return err
		}
		kvc, mqc, err := openQueues(cfg, "im-server")
		if err != nil {
			return err
		}
		defer func() { _ = kvc.Close(); _ = mqc.Close() }()
		ready := health.New(
			health.Check{Name: "mysql", Required: true, Probe: func(ctx context.Context) error {
				var one int
				return db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			}},
			health.Check{Name: "redis", Required: true, Probe: kvc.Ping},
			health.Check{Name: "rabbitmq", Required: true, Probe: mqc.Ping},
		)
		orgSvc := org.New(org.Config{Store: org.NewMySQLStore(db)})
		authSvc := auth.New(auth.Config{Store: auth.NewMySQLStore(db), Departments: orgSvc.Departments()})
		rel, err := client.Load(cfg.ClientDir, slog.Default())
		if err != nil {
			return err
		}
		defer func() { _ = rel.Close() }()
		authH := auth.NewHandler(authSvc)
		orgH := org.NewHandler(orgSvc, authH.RequireLogin(false), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		modules = append(modules, ready.Register, authH.Register, orgH.Register, client.NewHandler(rel, nil).Register)
	}
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewRouter(modules...),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		slog.Info("im-server listening", "addr", cfg.HTTPAddr, "version", version.Version)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	slog.Info("im-server shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func openDB(ctx context.Context, cfg config.Config) (*sql.DB, error) {
	if cfg.MySQLDSN == "" {
		return nil, errors.New("没有设置 IM_MYSQL_DSN（MySQL 地址）；只联调接口桩时设置 IM_STUBS=on")
	}
	return mysql.Open(ctx, cfg.MySQLDSN)
}

// openQueues 返回 Redis 和 RabbitMQ 的客户端。两者都不在这里连通：暂时不可用时照常启动，
// 由就绪检查报告，恢复后自动重连。name 是在 RabbitMQ 里显示的连接名。
func openQueues(cfg config.Config, name string) (*kv.Client, *mq.Conn, error) {
	if cfg.RedisAddr == "" {
		return nil, nil, errors.New("没有设置 IM_REDIS_ADDR（Redis 地址）；只联调接口桩时设置 IM_STUBS=on")
	}
	if cfg.RabbitMQURL == "" {
		return nil, nil, errors.New("没有设置 IM_RABBITMQ_URL（RabbitMQ 地址）；只联调接口桩时设置 IM_STUBS=on")
	}
	return kv.Open(cfg.RedisAddr, cfg.RedisPassword), mq.New(cfg.RabbitMQURL, name), nil
}

// migrateDB 把数据库迁移到最新版本。
func migrateDB(ctx context.Context, cfg config.Config) error {
	db, err := openDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := mysql.Migrate(ctx, db); err != nil {
		return err
	}
	v, err := mysql.LatestVersion()
	if err != nil {
		return err
	}
	slog.Info("database migrated", "version", v)
	return nil
}

// worker 在「即时通讯 · Redis 与异步任务框架」接入 RabbitMQ 消费者框架；骨架阶段只等待退出信号。
func worker(ctx context.Context, _ config.Config) error {
	slog.Info("im-worker started, no consumers registered yet", "version", version.Version)
	<-ctx.Done()
	slog.Info("im-worker stopping")
	return nil
}
