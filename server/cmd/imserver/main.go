// Command imserver 是业务服务入口。
//
// 子命令：
//
//	imserver serve    启动 HTTP 与 WebSocket 服务（im-server 容器，默认）
//	imserver worker   启动异步任务消费者（im-worker 容器）
//	imserver migrate  把数据库迁移到最新版本（升级时在主机上执行一次，见技术设计「升级与回滚」）
//	imserver version  打印版本号
//	imserver extract-pdf  从标准输入读 PDF、输出前 1 MB 正文（im-worker 内部在子进程里调用，见 file.ExtractPDF）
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
	"runtime/debug"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // 镜像里没有时区数据时，TZ=Asia/Shanghai 照样生效

	"github.com/gin-gonic/gin"

	"im/server/internal/admin"
	"im/server/internal/ai"
	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/ca"
	"im/server/internal/client"
	"im/server/internal/config"
	"im/server/internal/es"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/gotenberg"
	"im/server/internal/health"
	"im/server/internal/httpapi"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/monitor"
	"im/server/internal/mq"
	"im/server/internal/mysql"
	"im/server/internal/notice"
	"im/server/internal/open"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
	"im/server/internal/retention"
	"im/server/internal/search"
	"im/server/internal/settings"
	"im/server/internal/space"
	"im/server/internal/sso"
	"im/server/internal/stub"
	"im/server/internal/task"
	"im/server/internal/version"
	"im/server/internal/web"
	"im/server/internal/workbench"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "extract-pdf" { // 不记日志：错误里可能带着文件内容
		os.Exit(file.ExtractPDF(os.Stdin, os.Stdout))
	}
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
		logSettings(cfg, time.Now(), true)
		return serve(ctx, cfg)
	case "worker":
		logSettings(cfg, time.Now(), false)
		return worker(ctx, cfg)
	case "migrate":
		return migrateDB(ctx, cfg)
	default:
		return fmt.Errorf("未知子命令 %q，可用：serve、worker、migrate、version", cmd)
	}
}

// logSettings 在启动时把两样写进日志：漏设了服务照常能用，不提醒很难发现。
func logSettings(cfg config.Config, now time.Time, server bool) {
	zone, offset := now.Zone()
	if slog.Info("服务器时区", "zone", zone, "utc_offset", now.Format("-07:00"), "now", now.Format(time.DateTime)); offset == 0 {
		slog.Warn("时区是 UTC：定时清理、保留期和“今日”都按它算，在中国会落在上班时间。请给 im-server 和 im-worker 设上 TZ=Asia/Shanghai，和宿主机一致")
	}
	if server && cfg.HTTPSAddr == "" && !cfg.Stubs {
		slog.Warn("没有设置 IM_HTTPS_ADDR：登录、消息和文件全部走明文 HTTP，网络上的人能看到。只能用于本机开发，服务器上要设为 :443", "addr", cfg.HTTPAddr)
	}
}

func serve(ctx context.Context, cfg config.Config) error {
	var modules []func(*gin.Engine)
	var gw *gateway.Server
	var authority *ca.Authority
	if cfg.Stubs {
		if cfg.HTTPSAddr != "" {
			return errors.New("接口桩（IM_STUBS=on）只用 HTTP，不要设置 IM_HTTPS_ADDR")
		}
		// 接口桩自带全部模块的内存数据（含登录），不连数据库，所以不和真实模块混用。
		slog.Warn("接口桩已开启（IM_STUBS=on）：返回内存里的示例数据，只用于联调，生产环境不得开启")
		modules = append(modules, stub.New().Register)
	} else {
		var err error
		if authority, err = ca.Open(cfg.DataDir, nil, slog.Default()); err != nil {
			if cfg.HTTPSAddr != "" || !errors.Is(err, ca.ErrNotInitialized) {
				return err
			}
			slog.Warn("还没有内网证书（imctl ca init），证书接口和降级模式不可用")
		} else {
			go authority.Run(ctx)
		}
		db, err := openDB(ctx, cfg)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		if err := mysql.CheckMigrated(ctx, db); err != nil {
			return err
		}
		probe, err := mysql.OpenProbe(ctx, cfg.MySQLDSN)
		if err != nil {
			return err
		}
		defer func() { _ = probe.Close() }()
		warnIfAuditWritable(ctx, db)
		warnIfNoAdmin(ctx, db)
		kvc, mqc, err := openQueues(cfg, "im-server")
		if err != nil {
			return err
		}
		defer func() { _ = kvc.Close(); _ = mqc.Close() }()
		ready := health.New(
			health.Check{Name: health.MySQL, Required: true, Probe: func(ctx context.Context) error {
				var one int
				return probe.QueryRowContext(ctx, "SELECT 1").Scan(&one)
			}},
			health.Check{Name: health.Redis, Required: true, Probe: kvc.Ping},
			health.Check{Name: health.RabbitMQ, Required: true, Probe: mqc.Ping},
		)
		// 业务事务里写的 outbox 由本进程的投递协程发布（im-worker 也有一个，用 SKIP LOCKED 分开取）。
		pub := task.NewPublisher(db, mqc, topology, slog.Default())
		pubCtx, stopPub := context.WithCancel(context.WithoutCancel(ctx))
		pubDone := make(chan struct{})
		go func() { pub.Run(pubCtx); close(pubDone) }()
		defer func() { stopPub(); <-pubDone }() // HTTP 服务停下后再停，关机前提交的事务也投递出去
		rel, err := client.Load(cfg.ClientDir, slog.Default())
		if err != nil {
			return err
		}
		defer func() { _ = rel.Close() }()
		// 网关和账号互相依赖：账号踢人、断开要经网关，网关认证要经账号，所以 login 的 Sessions 后填。
		presences := kvc.Presences(0)
		login := &gateway.Login{Versions: rel, Presences: presences}
		params := settings.New(db) // 后台的系统参数
		gw = gateway.New(gateway.Config{Auth: login, Presence: login, RecallWindow: func(ctx context.Context) (int, error) {
			v, err := params.MessageSettings(ctx)
			return v.RecallWindow, err
		}})
		imStore := im.NewStore(db)
		var index *search.Index
		if cfg.ESURL != "" {
			imStore.OnChange = search.MessageChanged
			index = search.NewIndex(es.New(cfg.ESURL, cfg.ESUser, cfg.ESPassword), "")
		} else {
			slog.Warn("没有设置 IM_ES_URL（Elasticsearch 地址），搜索功能关闭")
		}
		disk, err := file.OpenDisk(cfg.DataDir)
		if err != nil {
			return err
		}
		if cfg.GotenbergURL == "" {
			slog.Warn("没有设置 IM_GOTENBERG_URL（Gotenberg 地址），Office 文件不能预览")
		}
		auditLog := audit.New(db, slog.Default())
		fileSvc := file.New(file.Config{DB: db, Disk: disk, Auditor: auditLog, Limiter: kvc.Limiter(), KV: kvc, Pusher: gw, Office: office(cfg), Settings: params})
		// 证书模块按组织算地址表的范围，组织有变化又要通知它，所以 orgSvc 后填。
		var orgSvc *org.Service
		caSvc := ca.New(ca.Config{Authority: authority, DB: db, Platforms: cfg.P2PPlatforms, Gateway: gw,
			Org: func(ctx context.Context) (*org.Snapshot, error) { return orgSvc.Snapshot(ctx) }})
		orgSvc = org.New(org.Config{Store: org.NewMySQLStore(db), Settings: params, Notifier: orgNotifiers{gw, caSvc}, Presences: presences, Online: gw.Online,
			Convs: imStore, Avatars: fileSvc})
		go caSvc.Run(ctx)
		expiry := retention.NewNotifier(db, params, gw, slog.Default())
		go expiry.Run(ctx)
		login.OnConnected = func(ctx context.Context, id gateway.Identity, req protocol.WSAuthRequest) {
			caSvc.Connected(ctx, id, req)
			expiry.Connected(ctx, id.DeviceID)
		}
		authStore := auth.NewMySQLStore(db)
		authStore.SetCerts(caSvc)
		sessions := sso.NewSessions(params, auditLog)
		authStore.SetSSO(sessions)
		authSvc := auth.New(auth.Config{Store: authStore, Settings: params, Notifier: gw, Departments: orgSvc.Departments(),
			Attempts: kvc.Attempts(), Auditor: auditLog})
		login.Sessions = authSvc
		go authSvc.WatchRevoked(ctx)
		spaceCfg := space.Config{DB: db, Org: orgSvc, Files: fileSvc, Pusher: gw, Auditor: auditLog, Settings: params, Limiter: kvc.Limiter()}
		if index != nil {
			spaceCfg.OnChange, spaceCfg.OnMoveDir = search.EntriesChanged, search.DirMoved
		}
		spaceSvc := space.New(spaceCfg)
		fileSvc.SetSpaces(spaceSvc)
		noticeCfg := notice.Config{DB: db, Org: orgSvc, Files: fileSvc, Spaces: spaceSvc, KV: kvc, Limiter: kvc.Limiter(), Pusher: gw, Auditor: auditLog}
		if index != nil {
			noticeCfg.OnChange = search.NoticeChanged
		}
		noticeSvc := notice.New(noticeCfg)
		fileSvc.SetNotices(noticeSvc)
		openSvc := open.New(open.Config{DB: db, Org: orgSvc, Sealer: disk.KEK(), Auditor: auditLog, KV: kvc, Limiter: kvc.Limiter(),
			Sender: im.NewAppSender(imStore, nil), Pusher: gw, Files: fileSvc, Settings: params})
		root, _, err := ca.Public(cfg.DataDir, cfg.HTTPSAddr)
		if err != nil && authority != nil {
			slog.Warn("读不到内网根证书：内网的模型平台只信任系统里的证书", "err", err)
		}
		aiSvc := ai.New(ai.Config{DB: db, Org: orgSvc, Sealer: disk.KEK(), Root: root, Settings: params, Auditor: auditLog, Spaces: spaceSvc, KV: kvc,
			Limiter: kvc.Limiter(), Sender: im.NewAppSender(imStore, nil), Chats: im.Reader{Store: imStore, Directory: im.OrgDirectory{Org: orgSvc}, Apps: openSvc}, Pusher: gw, Notices: noticeSvc})
		imSvc := im.New(im.Config{Store: imStore, Directory: im.OrgDirectory{Org: orgSvc}, Pusher: gw,
			Limiter: kvc.Limiter(), Files: fileSvc, Apps: openSvc, Spaces: spaceSvc, AI: aiSvc, OnGroupMembers: func(id int64) { caSvc.GroupChanged(id); aiSvc.GroupChanged(id) }, Certs: caSvc, Settings: params,
			Org: orgSvc.Snapshot, OnDeptGroups: gw.OrgChanged})
		imSvc.Register(gw)
		go imSvc.RunPushes(ctx)
		go imSvc.RunDeptGroups(ctx)
		rl := ratelimit.New(kvc.Limiter(), kvc, slog.Default())
		authH := auth.NewHandler(authSvc)
		authH.SetLimiter(rl)
		orgH := org.NewHandler(orgSvc, authH.RequireLogin(false), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID },
			func(c *gin.Context) string { return auth.CurrentPrincipal(c).DeviceID })
		orgH.SetLimiter(rl)
		chain := audit.NewChain(db, auditLog, cfg.DataDir, slog.Default())
		auditH := audit.NewHandler(audit.NewService(db, auditLog, chain, pub.Kick, kvc, slog.Default()),
			authH.RequireLogin(false), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		auditH.SetLimiter(rl)
		imH := im.NewHandler(imSvc, authH.RequireLogin(false), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		imH.SetLimiter(rl)
		fileH := file.NewHandler(fileSvc, authH.RequireLogin(false), func(c *gin.Context) (int64, string, []byte) {
			p := auth.CurrentPrincipal(c)
			return p.UserID, p.DeviceID, p.SessionID
		})
		fileH.SetLimiter(rl)
		if cfg.DictAddr != "" {
			dict := httpapi.NewServer(search.Dict{Org: orgSvc})
			dict.Addr = cfg.DictAddr
			go func() { // 出错不影响服务：Elasticsearch 继续用上一次的词典
				if err := dict.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
					slog.Error("扩展词典没有启动", "addr", cfg.DictAddr, "err", err)
				}
			}()
			defer func() { _ = dict.Close() }()
		}
		searchSvc := search.NewService(db, index, imStore, slog.Default())
		searchSvc.SetSpaces(spaceSvc)
		aiSvc.SetKB(searchSvc, imSvc)
		searchH := search.NewHandler(searchSvc, authH.RequireLogin(false),
			func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		searchH.SetLimiter(rl)
		spaceH := space.NewHandler(spaceSvc, authH.RequireLogin(false), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		spaceH.SetLimiter(rl)
		noticeH := notice.NewHandler(noticeSvc, authH.RequireLogin(false),
			func(c *gin.Context) (int64, string) {
				p := auth.CurrentPrincipal(c)
				return p.UserID, p.DeviceID
			}, authority.Address)
		noticeH.SetLimiter(rl)
		caH := ca.NewHandler(caSvc, authH.RequireLogin(false), func(c *gin.Context) ca.Device {
			p := auth.CurrentPrincipal(c)
			return ca.Device{UserID: p.UserID, DeviceID: p.DeviceID, Platform: p.Platform, SessionID: p.SessionID}
		})
		caH.SetLimiter(rl)
		clientH := client.NewHandler(rel, authority)
		clientH.SetLimiter(rl)
		adminCfg := admin.Config{DB: db, Org: orgSvc, Notifier: orgNotifiers{gw, caSvc}, Gateway: gw, Versions: rel, Accounts: authSvc, Groups: imSvc, Spaces: spaceSvc,
			Settings: params, Sealer: disk.KEK(), KV: kvc, Auditor: auditLog}
		if index != nil {
			adminCfg.People = index
		}
		adminSvc := admin.New(adminCfg)
		go adminSvc.RunImports(ctx)
		adminH := admin.NewHandler(adminSvc, authH.RequireLogin(false),
			func(c *gin.Context) (int64, string) {
				p := auth.CurrentPrincipal(c)
				return p.UserID, p.DeviceID
			})
		adminH.SetLimiter(rl)
		openH := open.NewHandler(openSvc, authH.RequireLogin(false), adminH.SysadminOnly(), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		openH.SetLimiter(rl)
		aiH := ai.NewHandler(aiSvc, authH.RequireLogin(false), adminH.SysadminOnly(), auth.CurrentPrincipal)
		issuer := cfg.SSOIssuer
		if issuer == "" && authority != nil && cfg.HTTPSAddr != "" {
			issuer = authority.PublicAddress(cfg.HTTPSAddr)
		}
		ssoSvc := sso.New(sso.Config{DB: db, Sealer: disk.KEK(), Issuer: issuer, Sessions: sessions, Apps: openSvc, Org: orgSvc, Accounts: authSvc, KV: kvc, Auditor: auditLog})
		go ssoSvc.Warm(ctx)
		workbenchH := workbench.NewHandler(workbench.Config{Notices: noticeSvc, Systems: openSvc, Settings: params, Codes: ssoSvc, AI: aiSvc, Auditor: auditLog,
			Login: authH.RequireLogin(false), User: auth.CurrentPrincipal})
		workbenchH.SetLimiter(rl)
		ssoH := sso.NewHandler(ssoSvc)
		ssoH.SetLimiter(rl)
		ssoH.SetAdmin(adminH.SysadminOnly(), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		// 任务都在 im-worker 里执行；这里登记同样的一份，只用来列出队列和定时任务。
		var indexer *search.Indexer
		if index != nil {
			indexer = search.NewIndexer(db, index, fileSvc, orgSvc, slog.Default())
		}
		reg := tasks(fileSvc, spaceSvc, adminSvc, chain, notice.NewCards(db, orgSvc, nil), retention.New(retention.Config{DB: db, Settings: params}), ssoSvc, indexer)
		topo := topology
		openSvc.SetRequeue(func(ctx context.Context, id, by int64) (bool, error) {
			done, _, err := task.Requeue(ctx, db, topo, reg, task.DeadAction{IDs: []int64{id}}, by, time.Now())
			pub.Kick()
			return done > 0, err
		})
		// RabbitMQ 的内存或磁盘不足时不再读发布过消息的连接；看队列另用一条只查看的，这时仍看得到积压
		statsMQ := mq.New(cfg.RabbitMQURL, "im-server-monitor")
		defer func() { _ = statsMQ.Close() }()
		monitorCfg := monitor.Config{DB: db, Registry: reg, Topology: topo, Meter: &task.Meter{DB: db, Conn: statsMQ, KV: kvc, Topo: topo}, Kick: pub.Kick, Auditor: auditLog, AI: aiSvc,
			Health: ready, Gateway: gw, Versions: rel, Redis: kvc, Sender: im.NewAppSender(imStore, nil), DataDir: cfg.DataDir, HostName: cfg.HostName}
		if authority != nil {
			monitorCfg.Certs = authority.Certs
			if cfg.HTTPSAddr != "" {
				monitorCfg.Address = authority.PublicAddress(cfg.HTTPSAddr)
			}
		}
		if index != nil {
			monitorCfg.Index = index
		}
		monitorSvc := monitor.New(monitorCfg)
		go monitorSvc.Run(ctx)
		if cfg.OpsSocket == "" {
			slog.Warn("没有设置 IM_OPS_SOCKET（运维套接字），收不到 imctl 上报的集群状态和备份结果")
		} else if closeOps, err := serveOps(cfg, monitorSvc); err != nil { // 不影响聊天，照常启动
			slog.Error("运维接口没有启动", "socket", cfg.OpsSocket, "err", err)
		} else {
			defer closeOps()
		}
		monitorH := monitor.NewHandler(monitorSvc,
			adminH.SysadminOnly(), func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID })
		kbH := &search.KBAdmin{DB: db, Registry: reg, Names: spaceSvc.Names, Auditor: auditLog, Sysadmin: adminH.SysadminOnly(), User: auth.CurrentPrincipal}
		modules = append(modules, kbH.Register, ready.Register, adminH.Register, monitorH.Register, auditH.Register, authH.Register, orgH.Register, clientH.Register, gw.Register, imH.Register,
			fileH.Register, searchH.Register, spaceH.Register, noticeH.Register, caH.Register, workbenchH.Register, openH.Register, ssoH.Register, aiH.Register)
	}
	if cfg.WebDir == "" {
		slog.Warn("没有设置 IM_WEB_DIR（网页目录），不提供聊天页和管理后台")
	} else {
		site, err := web.Load(cfg.WebDir)
		if err != nil {
			return err
		}
		modules = append(modules, site.Register)
	}
	srv := httpapi.NewServer(httpapi.NewRouter(modules...))
	srv.Addr = cfg.HTTPAddr

	errc := make(chan error, 2)
	if cfg.HTTPSAddr == "" {
		go func() {
			slog.Info("im-server listening", "addr", cfg.HTTPAddr, "version", version.Version)
			errc <- srv.ListenAndServe()
		}()
	} else {
		srv.Addr, srv.TLSConfig = cfg.HTTPSAddr, authority.TLSConfig()
		plain := httpapi.NewServer(httpapi.Secure(authority.PlainHandler(cfg.HTTPSAddr)))
		plain.Addr = cfg.HTTPAddr
		defer func() { _ = plain.Close() }()
		go func() {
			slog.Info("im-server listening", "addr", cfg.HTTPSAddr, "http_addr", cfg.HTTPAddr, "version", version.Version)
			errc <- srv.ListenAndServeTLS("", "")
		}()
		go func() { errc <- plain.ListenAndServe() }()
	}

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
	err := srv.Shutdown(shutdownCtx)
	if gw != nil { // http.Server 不管已升级的 WebSocket 连接，由网关自己以 1001 关闭并等它们结束
		err = errors.Join(err, gw.Shutdown(shutdownCtx))
	}
	return err
}

// serveOps 在 Unix 套接字上提供运维接口，返回关闭它的函数。
func serveOps(cfg config.Config, svc *monitor.Service) (func(), error) {
	token, err := monitor.LoadOpsToken(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	l, err := monitor.ListenOps(cfg.OpsSocket)
	if err != nil {
		return nil, err
	}
	srv := httpapi.NewServer(httpapi.NewRouter(monitor.NewOpsHandler(svc, token).Register))
	go func() {
		if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("运维接口停止了", "socket", cfg.OpsSocket, "err", err)
		}
	}()
	return func() { _ = srv.Close() }, nil
}

// orgNotifiers 把组织变化通知给几个模块。
type orgNotifiers []org.Notifier

func (l orgNotifiers) OrgChanged(ctx context.Context) {
	for _, n := range l {
		n.OrgChanged(ctx)
	}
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

// warnIfAuditWritable 在应用账号能改或删操作日志时写一条警告（技术设计「操作日志防篡改」），不拦启动：本机和 CI 用 root 账号。
func warnIfAuditWritable(ctx context.Context, db *sql.DB) {
	if can, err := mysql.CanChange(ctx, db, "audit_log"); err != nil {
		slog.Warn("检查操作日志的数据库权限失败", "err", err)
	} else if can {
		slog.Warn("数据库账号能修改或删除操作日志，请设置 IM_MYSQL_ADMIN_DSN 后重新运行 imserver migrate", "event", "audit_log_writable")
	}
}

// warnIfNoAdmin 在还没有系统内置管理员时写一条警告：新装的系统要先建它，才有账号能登录后台。
func warnIfNoAdmin(ctx context.Context, conn *sql.DB) {
	if ok, err := (admin.Builtin{DB: conn}).Exists(ctx); err != nil {
		slog.Warn("检查有没有系统内置管理员失败", "err", err)
	} else if !ok {
		slog.Warn("还没有系统内置管理员，请在服务器上执行 imctl admin create", "event", "no_builtin_admin")
	}
}

// migrateDB 把数据库迁移到最新版本；设了 IM_MYSQL_ADMIN_DSN 时用它迁移，再限制应用账号的权限。
func migrateDB(ctx context.Context, cfg config.Config) error {
	app := cfg.MySQLDSN
	if cfg.MySQLAdminDSN != "" {
		if app == "" {
			return errors.New("设置了 IM_MYSQL_ADMIN_DSN，但没有设置 IM_MYSQL_DSN（应用用的账号）")
		}
		cfg.MySQLDSN = cfg.MySQLAdminDSN
	}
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
	if cfg.MySQLAdminDSN == "" {
		return nil
	}
	accounts := []mysql.Account{{Env: "IM_MYSQL_DSN", DSN: app, Grants: mysql.AppGrants}}
	if cfg.MySQLAuditDSN != "" {
		accounts = append(accounts, mysql.Account{Env: "IM_MYSQL_AUDIT_DSN", DSN: cfg.MySQLAuditDSN, Grants: mysql.AuditGrants})
	}
	if err := mysql.Restrict(ctx, db, accounts...); err != nil {
		return err
	}
	conn, err := mysql.Open(ctx, app)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if can, err := mysql.CanChange(ctx, conn, "audit_log"); err != nil {
		return err
	} else if can {
		return errors.New("应用账号仍能修改操作日志：它在整个 MySQL 上有权限，请换一个只给本库用的账号")
	}
	slog.Info("database privileges restricted")
	return nil
}

// topology 是 RabbitMQ 上的队列布置；测试里换一个前缀，不和别的服务抢任务。
var topology = task.DefaultTopology()

// tasks 返回异步任务和定时任务的登记表。im-server（列出队列和定时任务）和 im-worker（消费）用同一份；
// 各业务交付项在这里登记自己的任务。
func tasks(files *file.Service, spaces *space.Service, admins *admin.Service, chain *audit.Chain, cards *notice.Cards, cleaner *retention.Cleaner, signOn *sso.Service, indexer *search.Indexer) *task.Registry {
	reg := task.NewRegistry()
	chain.RegisterTasks(reg)
	admins.RegisterTasks(reg)
	files.RegisterTasks(reg)
	spaces.RegisterTasks(reg)
	cards.RegisterTasks(reg)
	cleaner.RegisterTasks(reg)
	signOn.RegisterTasks(reg)
	if indexer != nil {
		indexer.RegisterTasks(reg)
	}
	return reg
}

// office 是 Office 转换的客户端；没有设置 Gotenberg 地址时不转换。
func office(cfg config.Config) file.Converter {
	if cfg.GotenbergURL == "" {
		return nil
	}
	return gotenberg.New(cfg.GotenbergURL)
}

// worker 运行 im-worker：消费各任务队列和死信队列、投递 outbox、按时投递定时任务。
// 收到退出信号后不再取新任务，正在处理的做完再退出。
func worker(ctx context.Context, cfg config.Config) error {
	if cfg.WorkerMemory > 0 {
		debug.SetMemoryLimit(cfg.WorkerMemory)
	}
	db, err := openDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := mysql.CheckMigrated(ctx, db); err != nil {
		return err
	}
	warnIfAuditWritable(ctx, db)
	kvc, mqc, err := openQueues(cfg, "im-worker")
	if err != nil {
		return err
	}
	defer func() { _ = kvc.Close(); _ = mqc.Close() }()

	disk, err := file.OpenDisk(cfg.DataDir) // 缩略图任务要解密原图、写派生 blob
	if err != nil {
		return err
	}
	log := slog.Default()
	params := settings.New(db)
	auditLog := audit.New(db, log)
	fileCfg := file.Config{DB: db, Disk: disk, Auditor: auditLog, KV: kvc, Office: office(cfg), Settings: params}
	if cfg.ESURL != "" {
		fileCfg.OnText = search.TextReady
	}
	fileSvc := file.New(fileCfg)
	orgCache := org.NewCache(org.NewMySQLStore(db))
	spaceCfg := space.Config{DB: db, Org: orgCache, Files: fileSvc, Settings: params, Auditor: auditLog}
	if cfg.ESURL != "" {
		spaceCfg.OnChange, spaceCfg.OnMoveDir = search.EntriesChanged, search.DirMoved
	}
	spaceSvc := space.New(spaceCfg)
	var indexer *search.Indexer
	cleanCfg := retention.Config{DB: db, Settings: params, Auditor: auditLog, Log: log}
	if cfg.ESURL != "" {
		index := search.NewIndex(es.New(cfg.ESURL, cfg.ESUser, cfg.ESPassword), "")
		indexer = search.NewIndexer(db, index, fileSvc, orgCache, log)
		indexer.Auditor, indexer.Cut = auditLog, ai.WholeCut
		cleanCfg.Index, cleanCfg.FilesGone = index, search.FilesGone
	}
	cleaner := retention.New(cleanCfg)
	imStore := im.NewStore(db) // 以应用身份发消息；推送由 im-server 做
	if cfg.ESURL != "" {
		imStore.OnChange = search.MessageChanged
	}
	// 导入人员：只用到写库和生成初始密码的部分，通知和日志由 im-server 做。
	adminSvc := admin.New(admin.Config{DB: db, Org: orgCache, Settings: params, Sealer: disk.KEK(),
		Accounts: auth.New(auth.Config{Store: auth.NewMySQLStore(db), Settings: params})})
	root, issuer, err := ca.Public(cfg.DataDir, cfg.HTTPSAddr)
	if err != nil {
		log.Warn("读不到内网证书：退出通知只信任系统里的证书，没有设 IM_SSO_ISSUER 时发不了 OIDC 的退出通知", "err", err)
	}
	if cfg.SSOIssuer != "" {
		issuer = cfg.SSOIssuer
	}
	// 只用到发退出通知和清理会话的部分。
	signOn := sso.New(sso.Config{DB: db, Sealer: disk.KEK(), Issuer: issuer, Auditor: auditLog, Notices: sso.NoticeClient(root), Log: log})
	reg := tasks(fileSvc, spaceSvc, adminSvc, audit.NewChain(db, auditLog, cfg.DataDir, log),
		notice.NewCards(db, orgCache, im.NewAppSender(imStore, nil)), cleaner, signOn, indexer)
	topo := topology
	pub := task.NewPublisher(db, mqc, topo, log)
	sched := task.NewScheduler(db, kvc, reg, pub.Kick, log)
	sched.AddCleanup("forward_requests", cleaner.Cleanup)
	sched.AddCleanup("alerts", monitor.CleanupAlerts(db))
	sched.AddCleanup("monitor_events", monitor.CleanupEvents(db))
	w := task.NewWorker(db, mqc, topo, reg, log)
	if indexer != nil {
		indexer.Backlog = func(ctx context.Context) (int64, error) {
			return w.Backlog(ctx, search.QueueIndex, search.QueueText, search.QueueKB)
		}
	}

	slog.Info("im-worker started", "version", version.Version, "queues", len(reg.Queues()), "jobs", len(reg.Jobs()))
	var wg sync.WaitGroup
	wg.Go(func() { pub.Run(ctx) })
	wg.Go(func() { sched.Run(ctx) })
	wg.Go(func() { w.Run(ctx) })
	wg.Go(func() { w.Report(ctx, kvc) })
	if indexer != nil {
		wg.Go(func() { indexer.RunPeople(ctx) })
	}
	<-ctx.Done()
	slog.Info("im-worker stopping: finishing tasks in progress")
	wg.Wait()
	slog.Info("im-worker stopped")
	return nil
}
