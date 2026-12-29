package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/kkaimigrate"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	_ "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	_ "net/http/pprof"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(jsplugin.RunCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "--describe-console-contract" {
		payload, err := common.Marshal(common.ConsoleContract())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(payload))
		return
	}
	startTime := time.Now()

	err := InitResources()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize resources: %s", err.Error()))
		return
	}
	service.RefreshRuntimeReadSchemas(context.Background(), model.DB)

	common.SysLog(common.LogText("New API %s started", common.Version))
	if os.Getenv("GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}
	if common.DebugEnabled {
		common.SysLog(common.LogText("running in debug mode"))
	}

	defer func() {
		err := model.CloseDB()
		if err != nil {
			common.FatalLog(common.LogText("failed to close database: %s", err.Error()))
		}
	}()

	if common.RedisEnabled {
		// for compatibility with old versions
		common.MemoryCacheEnabled = true
	}
	if common.MemoryCacheEnabled {
		common.SysLog(common.LogText("memory cache enabled"))
		common.SysLog(common.LogText("sync frequency: %d seconds", common.SyncFrequency))
		if err := model.SyncChannelCacheOnce(); err != nil {
			common.FatalLog("failed to initialize channel cache: " + err.Error())
			return
		}
	}

	// Warm pricing after channel cache initialization so Advanced Custom
	// endpoint inference can read cached route settings on first request.
	model.GetPricing()

	// Apply database overrides before serving or starting task polling.
	if err := controller.SyncTaskPluginsOnce(); err != nil {
		common.FatalLog("failed to initialize task plugins: " + err.Error())
		return
	}

	// Wire task polling adaptor factory (breaks service -> relay import cycle).
	// Must run before the system task runner starts: the async_task_poll handler
	// calls service.RunTaskPollingOnce, which needs this factory set.
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		a := relay.GetTaskAdaptor(platform)
		if a == nil {
			return nil
		}
		return a
	}
	service.ReportTaskFunc = requestplugin.ReportTask

	service.RegisterSyncTopic(model.SyncTopicOptions, func(context.Context) error { return model.SyncOptionsOnce() })
	if common.MemoryCacheEnabled || common.CanRunWriteBackgroundJobs() {
		service.RegisterSyncTopic(model.SyncTopicChannels, func(ctx context.Context) error {
			if err := model.SyncChannelCacheOnce(); err != nil {
				return err
			}
			return service.SyncScheduledPlugins()
		})
	}
	service.RegisterSyncTopic(model.SyncTopicAuthz, func(context.Context) error { return authz.ReloadPolicy() })
	service.RegisterSyncTopic(model.SyncTopicPlugins, controller.SyncTaskPluginsOnceContext)
	service.RegisterSyncTopic(model.SyncTopicOAuthProviders, func(context.Context) error { return oauth.LoadCustomProviders() })
	service.RegisterSyncTopic(model.SyncTopicModels, func(context.Context) error {
		model.RefreshPricing()
		return nil
	})
	if !common.RedisEnabled {
		service.RegisterSyncTopic(model.SyncTopicSubscriptionPlans, func(context.Context) error { return model.PurgeSubscriptionPlanCache() })
	}
	service.ApplyStartupSyncRevisions()

	controller.RegisterScheduledSystemTasks()
	backgroundWorker := backgroundWorkerID()
	if common.CanRunWriteBackgroundJobs() {
		if err := service.InitializeImageWorkerDrain(backgroundWorker, service.ImageWorkerStatusPath); err != nil {
			common.FatalLog("failed to initialize image worker drain status: " + err.Error())
			return
		}
	}
	backgroundJobs, err := newApplicationBackgroundJobs(backgroundWorker)
	if err != nil {
		common.FatalLog("failed to configure background jobs: " + err.Error())
		return
	}
	backgroundCtx, stopBackgroundJobs := context.WithCancel(context.Background())
	if common.CurrentNodeRole() == common.NodeRoleServing {
		drain, err := wsmanager.Deployment.ServeDrain(wsmanager.DrainSocket)
		if err != nil {
			common.FatalLog("failed to start websocket drain control: " + err.Error())
			return
		}
		defer drain.Close()
	}
	wsmanager.StartSubscriber(backgroundCtx)
	backgroundDone := make(chan error, 1)
	go func() {
		backgroundDone <- backgroundJobs.Run(backgroundCtx, currentBackgroundJobRuntime(backgroundWorker))
	}()
	common.SysLog(fmt.Sprintf(
		"background jobs started: role=%s write_jobs=%t local_write_jobs=%t",
		common.CurrentNodeRole(),
		common.CanRunWriteBackgroundJobs(),
		common.CanRunProcessLocalBackgroundJobs(),
	))

	host := os.Getenv("HOST")
	if os.Getenv("ENABLE_PPROF") == "true" {
		gopool.Go(func() {
			log.Println(http.ListenAndServe(net.JoinHostPort(host, "8005"), nil))
		})
		go common.Monitor()
		common.SysLog(common.LogText("pprof enabled"))
	}

	err = common.StartPyroScope()
	if err != nil {
		common.SysError(common.LogText("start pyroscope error : %v", err))
	}

	// Initialize HTTP server
	server := gin.New()
	if err := middleware.ConfigureTrustedProxies(server); err != nil {
		common.FatalLog(common.LogText("failed to configure trusted proxies: %s", err.Error()))
		return
	}
	server.Use(middleware.PanicRecover())
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.Version())
	server.Use(middleware.I18n())
	middleware.SetUpLogger(server)

	InjectUmamiAnalytics()
	InjectGoogleAnalytics()

	// 设置路由
	router.SetRouter(server, router.ThemeAssets{
		DefaultBuildFS:   buildFS,
		DefaultIndexPage: indexPage,
	})
	var port = os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}

	srv := &http.Server{
		Addr:    net.JoinHostPort(host, port),
		Handler: server,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			common.FatalLog(common.LogText("failed to start HTTP server: %s", err.Error()))
		}
	}()

	time.Sleep(100 * time.Millisecond)

	common.LogStartupSuccess(startTime, host, port)

	quit := make(chan os.Signal, 4)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2)
	defer signal.Stop(quit)
shutdownSignals:
	for sig := range quit {
		switch sig {
		case syscall.SIGUSR1:
			if common.CanRunWriteBackgroundJobs() {
				if err := service.BeginImageWorkerDrain(); err != nil {
					common.SysError("image worker drain could not be confirmed: " + err.Error())
				}
			}
		case syscall.SIGUSR2:
			if common.CanRunWriteBackgroundJobs() {
				if err := service.ResumeImageWorker(); err != nil {
					common.SysError("image worker resume failed: " + err.Error())
				}
			}
		default:
			// Keep the background parent alive while draining: cancelling it here
			// would stop lease renewal and interrupt already dispatched generation.
			if common.CanRunWriteBackgroundJobs() {
				if err := service.BeginImageWorkerDrain(); err != nil {
					common.SysError("shutdown blocked by image worker drain status: " + err.Error())
					continue
				}
				drainCtx, drainCancel := context.WithTimeout(context.Background(), service.ImageExecutionTimeout+service.ImageArchiveTimeout+2*time.Minute)
				err := service.WaitForImageWorkerDrain(drainCtx)
				drainCancel()
				if err != nil {
					common.SysError("shutdown blocked by active image work: " + err.Error())
					continue
				}
			}
			common.SysLog(common.LogText("received signal: %v, shutting down...", sig))
			break shutdownSignals
		}
	}

	// SSE streams may run for minutes; give them time to finish before forced exit
	shutdownTimeout := time.Duration(common.GetEnvOrDefault("SHUTDOWN_TIMEOUT_SECONDS", 120)) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownRequestHandlers(ctx, srv, &wsmanager.Deployment)
	stopBackgroundJobs()
	select {
	case err := <-backgroundDone:
		if err != nil {
			common.SysError("background jobs stopped with error: " + err.Error())
		}
	case <-time.After(10 * time.Second):
		common.SysError("background jobs did not stop within 10 seconds")
	}
	common.SysLog(common.LogText("server exited"))
}

func shutdownRequestHandlers(ctx context.Context, srv *http.Server, gate *wsmanager.DrainGate) {
	// An SSE handler may use the entire grace period. Stop new WS turns
	// before waiting for HTTP, and join both under the same deadline.
	gate.BeginShutdown()
	if err := srv.Shutdown(ctx); err != nil {
		common.SysError(common.LogText("server forced to shutdown: %v", err))
	} else if err := controller.WaitForAccountEmails(ctx); err != nil {
		common.SysError(common.LogText("Timed out waiting for account emails during shutdown"))
	}
	if err := gate.Shutdown(ctx); err != nil {
		common.SysError("WebSocket shutdown timed out before settlement completed")
	}
}

func InjectUmamiAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("UMAMI_WEBSITE_ID") != "" {
		umamiSiteID := os.Getenv("UMAMI_WEBSITE_ID")
		umamiScriptURL := os.Getenv("UMAMI_SCRIPT_URL")
		if umamiScriptURL == "" {
			umamiScriptURL = "https://analytics.umami.is/script.js"
		}
		analyticsInjectBuilder.WriteString("<script defer src=\"")
		analyticsInjectBuilder.WriteString(umamiScriptURL)
		analyticsInjectBuilder.WriteString("\" data-website-id=\"")
		analyticsInjectBuilder.WriteString(umamiSiteID)
		analyticsInjectBuilder.WriteString("\"></script>")
	}
	analyticsInjectBuilder.WriteString("<!--Umami QuantumNous-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--umami-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

func InjectGoogleAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("GOOGLE_ANALYTICS_ID") != "" {
		gaID := os.Getenv("GOOGLE_ANALYTICS_ID")
		// Google Analytics 4 (gtag.js)
		analyticsInjectBuilder.WriteString("<script async src=\"https://www.googletagmanager.com/gtag/js?id=")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("\"></script>")
		analyticsInjectBuilder.WriteString("<script>")
		analyticsInjectBuilder.WriteString("window.dataLayer = window.dataLayer || [];")
		analyticsInjectBuilder.WriteString("function gtag(){dataLayer.push(arguments);}")
		analyticsInjectBuilder.WriteString("gtag('js', new Date());")
		analyticsInjectBuilder.WriteString("gtag('config', '")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("');")
		analyticsInjectBuilder.WriteString("</script>")
	}
	analyticsInjectBuilder.WriteString("<!--Google Analytics QuantumNous-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--Google Analytics-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

func InitResources() error {
	// Initialize resources here if needed
	// This is a placeholder function for future resource initialization
	err := godotenv.Load(".env")
	if err != nil {
		if common.DebugEnabled {
			common.SysLog(common.LogText("No .env file found, using default environment variables. If needed, please create a .env file and set the relevant variables."))
		}
	}

	// 加载环境变量
	common.InitEnv()
	if err = common.InitNodeRoleFromEnvironment(); err != nil {
		return err
	}
	if err = relaychannel.InitInternalAttribution(); err != nil {
		return fmt.Errorf("invalid KKAI internal attribution configuration: %w", err)
	}

	logger.SetupLogger()

	// Initialize model settings
	ratio_setting.InitRatioSettings()

	service.InitHttpClient()

	// Initialize SQL Database
	err = model.InitDB()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize database: %s", err.Error()))
		return err
	}
	if common.IsStandbyReadonly() {
		if err = model.EnableStandbyReadOnlyGuard(model.DB); err != nil {
			return err
		}
	}
	if err = kkaimigrate.CheckRequired(context.Background(), model.DB); err != nil {
		return fmt.Errorf("KKAI schema check failed; run cmd/kkai-migrate before starting NewAPI: %w", err)
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TENANT_ROUTING_ENABLED")), "true") {
		if err = kkaimigrate.CheckTenantOnlineSchema(context.Background(), model.DB); err != nil {
			return fmt.Errorf("tenant routing requires the completed online schema contract: %w", err)
		}
	}
	if err = model.InitQuality(model.DB); err != nil {
		return fmt.Errorf("quality schema is not ready: %w", err)
	}
	if model.MembershipEnabled() {
		if err = kkaimigrate.CheckMembershipSchema(context.Background(), model.DB); err != nil {
			return fmt.Errorf("membership enabled without its verified schema: %w", err)
		}
	}
	if os.Getenv("KKAI_SKYDIVE_RECOVERY") == "1" || os.Getenv("KKAI_SKYDIVE_GROUP") != "" {
		state, err := kkaimigrate.PlanSkydiveExpansion(model.DB)
		if err != nil {
			return fmt.Errorf("Skydive schema verification failed: %w", err)
		}
		if state != "ready" {
			return fmt.Errorf("Skydive requires the verified session and billing schema")
		}
	}
	if model.WalletRefundTrackingEnabled() || common.GetEnvOrDefaultBool("WALLET_REFUND_NEW_ENABLED", false) {
		if err = kkaimigrate.CheckWalletRefundSchema(context.Background(), model.DB); err != nil {
			return fmt.Errorf("wallet refund enabled without its verified schema: %w", err)
		}
	}
	if !common.CanRunRuntimeAutoMigrate() {
		if err = model.LoadLegacyAccessTokenRetireAt(); err != nil {
			return fmt.Errorf("load legacy access token deadline: %w", err)
		}
	}
	service.ReadStartupSyncRevisions()
	if common.PasswordLoginEncryptionEnabled {
		if common.CanRunRuntimeAutoMigrate() {
			err = model.InitPasswordEncryption()
		} else {
			err = model.LoadPasswordEncryption()
		}
		if err != nil {
			common.FatalLog(common.LogText("failed to initialize password encryption: %s", err.Error()))
			return err
		}
	}
	if err = authz.Init(model.DB); err != nil {
		common.FatalLog("failed to initialize authorization: " + err.Error())
		return err
	}

	if common.CanRunSchemaMigrations() && common.CanRunWriteBackgroundJobs() {
		model.BumpSyncTopic(model.SyncTopicAuthz)
	}

	model.CheckSetup()

	// Initialize options, should after model.InitDB()
	if err := model.InitOptionMap(); err != nil {
		service.SyncTopicLoadFailed(model.SyncTopicOptions, err)
	}

	// 清理旧的磁盘缓存文件
	common.CleanupOldCacheFiles()

	// Initialize SQL Database
	err = model.InitLogDB()
	if err != nil {
		return err
	}
	if common.IsStandbyReadonly() && model.LOG_DB != model.DB {
		if err = model.EnableStandbyReadOnlyGuard(model.LOG_DB); err != nil {
			return err
		}
	}
	if !common.CanRunRuntimeAutoMigrate() {
		if err = kkaimigrate.CheckRC49LogSchema(context.Background(), model.LOG_DB); err != nil {
			return fmt.Errorf("rc49 log schema check failed: %w", err)
		}
		if err = model.ValidateLogSchemaPrerequisites(model.LOG_DB); err != nil {
			return fmt.Errorf("log schema check failed; migrate the log database before starting NewAPI: %w", err)
		}
		if model.LOG_DB != model.DB {
			if err = kkaimigrate.CheckTenantLogSchema(context.Background(), model.LOG_DB); err != nil {
				return fmt.Errorf("tenant log schema check failed; run kkai-migrate --tenant-log-schema apply on LOG_DB: %w", err)
			}
		}
	}

	// Initialize Redis
	err = common.InitRedisClient()
	if err != nil {
		return err
	}

	// 启动系统监控
	common.StartSystemMonitor()

	// Initialize i18n
	err = i18n.Init()
	if err != nil {
		common.SysError(common.LogText("failed to initialize i18n: %s", err.Error()))
		// Don't return error, i18n is not critical
	} else {
		common.SysLog(common.LogText("i18n initialized with languages: %s", strings.Join(i18n.SupportedLanguages(), ", ")))
	}
	// Register user language loader for lazy loading
	i18n.SetUserLangLoader(model.GetUserLanguage)

	// Load custom OAuth providers from database
	err = oauth.LoadCustomProviders()
	if err != nil {
		common.SysError(common.LogText("failed to load custom OAuth providers: %s", err.Error()))
		// Don't return error, custom OAuth is not critical
		// The node sync loads them again on its first tick.
		service.SyncTopicLoadFailed(model.SyncTopicOAuthProviders, err)
	}

	return nil
}
