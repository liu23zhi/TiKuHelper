package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/api"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/diagnostics"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

//go:generate pwsh -NoProfile -File ../../scripts/prepare-web-dist.ps1

// 上一行是本地便捷入口：`go generate ./cmd/adapter-service` 会构建前端并把产物
// 同步进 dist/。CI 与 Docker 各自有自己的接线（见 .github/workflows/ci.yml 与
// Dockerfile），但都调用同一个脚本，避免三套复制逻辑漂移。
//
// //go:embed all:dist 而不是 //go:embed dist：
//
// `dist/` 是**构建产物目录**，已从 git 删除（2026-11-19），仓库里只留一个
// `dist/.gitkeep` 占位。`//go:embed dist` 会跳过以 . 开头的文件，于是在全新
// clone（只有 .gitkeep）上会报 "pattern dist: no matching files found" ——
// 编译直接失败。`all:` 前缀让点文件也被计入，目录因此非空，编译可通过。
//
//go:embed all:dist
var buildFS embed.FS

// indexPage 是 SPA 的兜底页面（NoRoute 时返回，见 SetWebRouter）。
//
// 这里**不再用 //go:embed dist/index.html**：那是一条硬依赖 —— 该文件不存在
// 就编译失败，而它本来就只是产物。改成运行时从 buildFS 读，缺失时返回 nil，
// 由 SetWebRouter 决定降级行为（404 而不是崩溃）。
func loadIndexPage(fs embed.FS) []byte {
	page, err := fs.ReadFile("dist/index.html")
	if err != nil {
		return nil
	}
	return page
}

var initAdminPassword = flag.Bool("init-admin-password", false, "complete local administrator setup, reading passwords from stdin; no server is started")
var repairSearchTriggers = flag.Bool("repair-search-triggers", false, "provision missing MySQL/MariaDB search triggers using a DBA connection read from stdin; no server is started")

func main() {
	flag.Parse()
	if *repairSearchTriggers {
		if *initAdminPassword || flag.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "请单独运行 --repair-search-triggers。")
			os.Exit(1)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := runSearchTriggerRepair(ctx, os.Getenv("SQL_DSN"), os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *initAdminPassword {
		if err := runLocalAdminSetup(os.Stdin, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := extensionlogs.InitContainerStorage(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// 时间一律固定上海（见 timezone.go）。
	useShanghaiTime()
	// Initialize once after timezone setup, before manager/server goroutines.
	diagnostics.Default = diagnostics.NewCollector(nil)
	defer func() {
		if value := recover(); value != nil {
			logger.PanicLog(value, string(debug.Stack()))
			_ = logger.Close()
			panic(value)
		}
		_ = logger.Close()
	}()
	httpRuntime, err := loadHTTPRuntime()
	if err != nil {
		logger.FatalLog(err)
	}
	mg, err := manager.CreateManager()
	if err != nil {
		logger.FatalLog(err)
	}
	defer func(mg *manager.Manager) {
		err := mg.CloseManager()
		if err != nil {
			logger.FatalLog(err)
		}
	}(mg)

	server := gin.New()
	installIngress(server)
	api.SetAPIRouter(server)
	healthDB, err := mg.GetDB().DB()
	if err != nil {
		logger.FatalLog(err)
	}
	api.SetHealthRouter(server, healthDB.PingContext)
	api.SetWebRouter(buildFS, loadIndexPage(buildFS), server)
	shutdownContext, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	extensionStore, err := service.DefaultExtensionStoreWithDB(mg.GetDB())
	if err != nil {
		logger.FatalLog(err)
	}
	extensionDone := startExtensionUpdates(shutdownContext, extensionStore.Run, func(source string, updateErr error) {
		if shutdownContext.Err() != nil {
			return
		}
		if updateErr != nil && !errors.Is(updateErr, service.ErrExtensionUnavailable) {
			logger.SysError("扩展更新检查失败 source=" + source + " error=" + updateErr.Error())
			return
		}
		if updateErr == nil {
			logger.SysLog("扩展更新检查完成 source=" + source)
		}
	})
	stopWechatRegisterCleanup := service.DefaultWechatRegisterFlowStore.StartCleanup(time.Minute)
	defer stopWechatRegisterCleanup()
	stopIndex := service.StartTikuIndex(shutdownContext, mg.GetDB())
	defer stopIndex()
	direct := &directPolicies{bundled: httpRuntime.InternalGateway}
	proxyDone := direct.start(shutdownContext, mg.GetDB())
	defer func() { stop(); <-proxyDone }()
	newServer := func(address string, handler http.Handler) *http.Server {
		return &http.Server{
			Addr:              address,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      210 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    1 << 20,
		}
	}
	directHandler := withIngress(server, direct.current.Load)
	var servers []*http.Server
	if httpRuntime.InternalGateway {
		local := []string{"127.0.0.1/32", "::1/128"}
		gatewayPolicy := newIngressPolicy(mg.GetDB(), true, os.Getenv("TIKU_INTERNAL_LOOPBACK_AGREEMENT_PROOF"), local, local)
		servers = []*http.Server{
			newServer(httpRuntime.Address, withIngress(server, func() *ingressPolicy { return gatewayPolicy })),
			newServer(":8060", hostLoopbackPublication(directHandler, localAgreementPublishedPeers())),
		}
	} else {
		servers = []*http.Server{newServer(httpRuntime.Address, directHandler)}
	}
	notificationWorkerDone := service.StartTicketNotificationWorker(shutdownContext, mg.GetDB())
	// 工单图片的敏感检测：上传只标 pending，检测在此异步完成（上游故障/无密钥 → fail-closed）。
	ticketAttachmentWorkerDone := service.StartTicketAttachmentScanWorker(shutdownContext, mg.GetDB())
	scriptEscrowWorkerDone := service.StartScriptEscrowCloseWorker(shutdownContext, mg.GetDB())

	// ── 第 8 轮新增的三个后台任务 ───────────────────────────────────────────
	//
	// 三者的共同点：service 层实现完整、有单测，但**没有任何生产调用方**时
	// 功能等于不存在，且不报错。这类「代码在、没人调」是本项目反复出现的形态，
	// 所以这里逐条注明「不接线的可见后果」。
	//
	// 日志文件清理（Q14：30 天 / 10 GiB / 单文件 100 MiB）。
	// interval 传 0 = **每轮从 system_settings 重新解析**，管理员改「清理间隔」
	// 后不用重启即可生效（用 Timer 而非 Ticker 的全部理由）。传固定值会把周期焊死。
	stopLogRetention := service.StartLogRetentionCleanup(mg.GetDB(), 0)
	defer stopLogRetention()
	extensionlogs.Default.RunCleanup(shutdownContext, func(err error) {
		logger.SysError("清理扩展诊断日志失败：" + err.Error())
	}, controller.CleanupClientRunLogs)

	// 工单图片清理（T-11：按时间 180 天 + 按总占用 20 GiB）。
	// 与日志清理的一处刻意差异：启动后**先立即跑一轮**再进入定时 —— 服务重启往往
	// 发生在长时间停机之后，正是积压最多的时刻，等一个周期会让积压继续存在一小时。
	stopTicketImageRetention := service.StartTicketAttachmentRetentionCleanup(mg.GetDB(), 0)
	defer stopTicketImageRetention()

	// 失败登录流水清理（R9 credential_stuffing，task_doc/125 设计稿 §5）。
	//
	// 双闸：先按时间删超 90 天的，再按行数删超 500 万的最老行。
	// ⚠️ **两个数字都是拍的**（无实测依据），但双闸这个形态是硬的：
	// 只按时间删时被撞库攻击会在 90 天内写入天文数字、先把磁盘打满；
	// 只按行数删时一次大规模攻击会把正常审计挤掉、历史静默消失。
	// interval 传 0 = 每轮重新解析（与上面两个清理任务同语义）。
	stopLoginFailureRetention := service.StartLoginFailureEventRetentionCleanup(mg.GetDB(), 0)
	defer stopLoginFailureRetention()

	// 工单图片 blob 的延迟删除（T-13）：ref_count 归零的行先留着，过了宽限期才真删。
	// 不跑这个 worker 的后果是 blob 只增不减（上传能成功、删除只递减计数），
	// 磁盘会缓慢占满而没有任何报错。
	ticketBlobPurgeDone := service.StartTicketAttachmentBlobPurgeWorker(shutdownContext, mg.GetDB())

	// 服务状态采样（T-18）：纯内存 1440 槽环形缓冲，每分钟一格。
	// 不启动的后果是「状态页永远空」—— points 是 [] 而不是 1440 个零点，
	// 界面上看是「暂无数据」而不是异常，容易长期不被发现。
	service.StartServiceStatusSampling(controller.ServiceStatusSampler(), shutdownContext.Done())

	// 风控判定定时任务（96 §2 / 118 §2.4 的全部行为与欠款规则）。
	//
	// ⚠️ 这一行是整条风控链路的**唯一驱动器**。在它出现之前，
	// service.EvaluateDebtAlerts 有完整实现、有 58 条单测，但**零生产调用方** ——
	// 全仓 `git grep EvaluateDebtAlerts` 排除 _test.go 后只剩定义行与注释。
	// 后果是静默且彻底的：
	//   · risk_warnings 表永远为空 ⇒ 管理页恒显示「暂无告警」
	//   · R1 multi_account_ip / R8 ticket_flood / R11 abnormal_register_pattern /
	//     debt_user / debt_batch / debt_system **一条规则都不会触发**
	//   · 单测全绿、编译通过、启动无报错、日志无异常
	//
	// 判据纪律：**判断某功能是否完成，查调用方，不查定义。** 这个仓已经在这上面
	// 栽过两次（router.go 一次积压 33 个未挂 handler；三个后台组件各只有 2 处命中
	// 且都在注释里）。
	//
	// interval 传 0 = 每轮从 system_settings 重新读间隔，运营改完不用重启
	// （与日志清理同一条取舍，用 Timer 而非 Ticker 的全部理由）。
	stopRiskEvaluation := service.StartRiskAlertEvaluationWorker(mg.GetDB(), 0)
	defer stopRiskEvaluation()

	// 设备闲置解绑（137 §7）：把 last_seen_at 超过 10 天且未撤销的绑定写成
	// revoked_reason='idle_10d'，释放槽位让用户下次请求能静默重绑。
	//
	// interval 传 0 = 用函数内默认的 1 小时。这里**不需要**从 system_settings
	// 重读间隔：10 天是业务常量（DeviceIdleRevokeAfter），不是运营可调参数，
	// 与上面两个 worker 的取舍不同。
	//
	// 幂等：第二次跑同一批数据返回 0（第一次已写 revoked_at），
	// 所以即使某次运行被打断也不会重复处理。
	stopDeviceIdleRevoke := service.StartDeviceIdleRevokeWorker(mg.GetDB(), 0)
	defer stopDeviceIdleRevoke()

	// 异步任务管理器（Q12 / N3，导入导出）：必须同时 Start() 与注入 controller，
	// 否则 /export/tasks 提交接口返回 503（刻意不假装成功）。
	// BaseDir 用系统临时目录下的固定子目录：结果文件是可下载的临时产物，
	// 不应与数据库或配置放在一起。
	asyncTaskBaseDir := filepath.Join(os.TempDir(), "tiku-adapter-async-tasks")
	asyncTaskManager := service.NewAsyncTaskManager(mg.GetDB(), asyncTaskBaseDir)
	asyncTaskManager.RegisterDefaultAsyncTaskExecutors()
	// 上次进程退出时停在 running 的任务不会自己恢复，必须显式收敛成 failed，
	// 否则它们会永远占着「运行中」的状态（前端一直转圈）。
	if err := asyncTaskManager.RecoverInterruptedTasks(); err != nil {
		logger.SysWarn("恢复中断的异步任务失败（不影响启动，相关任务会保持 interrupted 状态）：" + err.Error())
	}
	asyncTaskManager.Start()
	controller.SetAsyncTaskManager(asyncTaskManager)
	defer asyncTaskManager.Stop()

	// Retry settlement stays alive until admitted producers finish within the same shutdown budget.
	billingRetryContext, cancelBillingRetries := context.WithCancel(context.Background())
	defer cancelBillingRetries()
	billingRetryWorkerDone := controller.StartSearchBillingRetryWorker(billingRetryContext)
	udpLeaseEndDone := startScriptLeaseEndUDP(shutdownContext, mg.GetDB())
	shutdownDone := shutdownHTTPServerOnCancel(shutdownContext, servers...)
	logTimeBase()
	exits := make(chan error, len(servers))
	for _, srv := range servers {
		logger.SysLog("Tiku 服务启动 address=" + srv.Addr)
		go func() { exits <- srv.ListenAndServe() }()
	}
	var serveErr error
	for range servers {
		err := <-exits
		if err != nil && !errors.Is(err, http.ErrServerClosed) && serveErr == nil {
			serveErr = err
		}
		stop()
	}
	<-shutdownDone
	<-udpLeaseEndDone
	cancelBillingRetries()
	<-extensionDone
	<-notificationWorkerDone
	<-ticketAttachmentWorkerDone
	<-scriptEscrowWorkerDone
	<-ticketBlobPurgeDone
	<-billingRetryWorkerDone
	if serveErr != nil {
		logger.FatalLog(serveErr)
	}
	logger.SysLog("Tiku 服务已停止")
}

func startScriptLeaseEndUDP(ctx context.Context, db *gorm.DB) <-chan struct{} {
	done := make(chan struct{})
	addr := strings.TrimSpace(os.Getenv("SCRIPT_LEASE_END_UDP_ADDR"))
	lower := strings.ToLower(addr)
	if addr == "" || lower == "off" || lower == "0" || lower == "false" || lower == "disabled" {
		close(done)
		return done
	}
	advertised := -1
	if rawPort := strings.TrimSpace(os.Getenv("SCRIPT_LEASE_END_UDP_PORT")); rawPort != "" {
		if parsed, err := strconv.Atoi(rawPort); err == nil && parsed >= 0 && parsed <= 65535 {
			advertised = parsed
		} else {
			logger.SysWarn("忽略无效的 SCRIPT_LEASE_END_UDP_PORT=" + rawPort)
		}
	}
	listenerDone, port, err := service.StartScriptLeaseEndUDPListener(ctx, db, addr, advertised)
	if err != nil {
		logger.SysWarn("启动脚本租约 UDP 快速释放监听失败（将继续使用 HTTPS /end 兜底） addr=" + addr + " err=" + err.Error())
		close(done)
		return done
	}
	logger.SysLog(fmt.Sprintf("脚本租约 UDP 快速释放监听已启动 listen=%s advertisedPort=%d", addr, port))
	return listenerDone
}

func startExtensionUpdates(ctx context.Context, run func(context.Context, func(string, error)), report func(string, error)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx, report)
	}()
	return done
}

func shutdownHTTPServerOnCancel(shutdownContext context.Context, servers ...*http.Server) <-chan struct{} {
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-shutdownContext.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var shuttingDown sync.WaitGroup
		for _, httpServer := range servers {
			shuttingDown.Add(1)
			go func() {
				defer shuttingDown.Done()
				if err := httpServer.Shutdown(ctx); err != nil {
					logger.SysError("HTTP 服务关闭失败：" + err.Error())
					_ = httpServer.Close()
				}
			}()
		}
		shuttingDown.Wait()
		// Detached HTTP observers no longer hold their admitted producer open in
		// Shutdown. Drain those owners before DB/log close, within this same 10s.
		if err := controller.WaitForSearchExecutions(ctx); err != nil {
			logger.SysError("搜题已接纳执行尚未完成，服务关闭预算已结束")
		}
		// 敏感词打标是旁路任务：它从不参与答题，但必须在日志/DB 关闭前排空，
		// 否则最后几行标记会写到半个库上。同一份 10s 预算，失败只记日志。
		if err := controller.WaitForSensitiveWordChecks(ctx); err != nil {
			logger.SysError("敏感词打标任务尚未完成，服务关闭预算已结束")
		}
		if err := controller.WaitForSearchBillingRetries(ctx); err != nil {
			logger.SysError("搜题计费重试尚未排空，已持久化的脚本托管批次将在重启后继续，其他内存任务可能丢失")
		}
	}()
	return shutdownDone
}
