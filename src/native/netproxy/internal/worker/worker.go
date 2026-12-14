package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/logfile"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi"
)

const defaultServiceSecret = serviceapi.DefaultSecret

// logWorker 按 Native 统一事件格式写入 Worker 日志。
func logWorker(logger *log.Logger, level, event, result, format string, args ...any) {
	if logger != nil {
		logger.Print(logfile.FormatEntry(logfile.Entry{
			Level: level, Component: "worker", Event: event, Result: result,
			Message: fmt.Sprintf(format, args...),
		}))
	}
}

// Options 描述后台 Worker 的运行环境。
type Options struct {
	Root           string
	ProgressDir    string
	PIDFile        string
	LogFile        string
	ModuleConfig   string
	APIConfig      string
	SingBoxPath    string
	ServiceAddress string
	ServiceSecret  string
	ProxyURL       string
	FallbackDirect bool
	// TransferContext 只向订阅网络下载传递服务生命周期取消。
	TransferContext context.Context
	// PersistedBeforeUpdate 表示订阅编辑已保存设置，更新失败时不得误报为未保存。
	PersistedBeforeUpdate   bool
	NetworkWatchEnabled     bool
	SyncCatalog             func(context.Context, string, bool) (string, bool, error)
	GuardProviderCommit     func(string, provider.Document) (func(), error)
	NetworkEvaluate         func(context.Context, string, string) error
	NetworkEventSource      NetworkEventSource
	NetworkStateReader      NetworkStateReader
	NetworkDebounceInterval time.Duration
	Now                     func() time.Time
	NewTimer                TimerFactory
	CoreRunning             func() bool
	RunServer               func(context.Context, <-chan struct{}) error
	Telemetry               interface {
		Run(context.Context, func() bool, func())
		Notify()
	}
}

// NewOptions 返回模块默认的 Worker 配置。
func NewOptions(root string) Options {
	layout := paths.Default()
	return Options{
		Root:           root,
		ProgressDir:    layout.ProgressDir(),
		PIDFile:        layout.WorkerPID(),
		ServiceAddress: serviceapi.DefaultAddress,
		ServiceSecret:  defaultServiceSecret,
		Now:            time.Now,
	}
}

// Run 执行订阅调度循环。wake 通道收到信号后立即重新计算任务。
func Run(ctx context.Context, options Options, wake <-chan struct{}, logger *log.Logger) error {
	if err := validateOptions(options); err != nil {
		return err
	}
	if logger == nil {
		logger = log.New(os.Stderr, "", 0)
	}
	background, cancelBackground := context.WithCancel(ctx)
	var telemetryDone chan struct{}
	if options.Telemetry != nil {
		telemetryDone = make(chan struct{})
		go func() {
			defer close(telemetryDone)
			options.Telemetry.Run(background, options.CoreRunning, func() {
				logWorker(logger, "WARN", "telemetry.upload", "waiting", "设备统计暂未完成，将稍后重试")
			})
		}()
	}

	networkWatchEnabled := false
	var networkDone chan struct{}
	var cancelNetwork context.CancelFunc
	defer func() {
		if cancelNetwork != nil {
			cancelNetwork()
		}
		cancelBackground()
		if telemetryDone != nil {
			<-telemetryDone
		}
		if networkDone != nil {
			<-networkDone
		}
	}()

	logWorker(logger, "INFO", "worker.run", "started", "后台 Worker 已启动")
	consecutiveFailures := 0
	retries := make(map[string]subscriptionRetry)
	for {
		var configErr error
		watch := options.NetworkWatchEnabled && options.NetworkEvaluate != nil
		if watch && options.ModuleConfig != "" {
			module, err := moduleconfig.LoadModule(options.ModuleConfig)
			if err != nil {
				configErr = err
				watch = false
			} else {
				watch = module.WiFi.Enabled
			}
		}
		if networkWatchEnabled != watch {
			if cancelNetwork != nil {
				cancelNetwork()
				<-networkDone
				networkDone = nil
				cancelNetwork = nil
			}
			if watch {
				networkContext, cancel := context.WithCancel(background)
				cancelNetwork = cancel
				networkDone = make(chan struct{})
				done := networkDone
				go func() { defer cancel(); defer close(done); runNetworkWatcher(networkContext, options, logger) }()
			}
			networkWatchEnabled = watch
		}
		now := options.Now()
		err := configErr
		var summary Summary
		if err == nil {
			summary, err = runDue(ctx, options, now, logger, retries)
		}
		var nearest int64
		if err == nil {
			if len(summary.Updated) > 0 || len(summary.Failed) > 0 {
				now = options.Now()
				var schedule catalog.ScheduleResult
				schedule, err = subscriptionSchedule(ctx, options.Root, now.Unix(), retries)
				nearest = schedule.Nearest
			} else {
				// 没有到期订阅执行时，runDue 已完成全量调度计算，直接复用结果避免重复加锁读盘。
				nearest = summary.Nearest
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			logWorker(logger, "ERROR", "subscription.schedule", "failed", "读取订阅调度失败: %v", err)
			consecutiveFailures++
			nearest = now.Unix() + int64(workerRetryDelay(consecutiveFailures, classifyWorkerError(err))/time.Second)
		} else {
			consecutiveFailures = 0
		}
		if nearest == 0 && !networkWatchEnabled && options.Telemetry == nil && options.APIConfig == "" {
			logWorker(logger, "INFO", "worker.run", "stopped", "没有启用自动更新的订阅，Worker 退出")
			return nil
		}
		if nearest == 0 {
			nearest = now.Unix() + int64((24*time.Hour)/time.Second)
		}
		delay := time.Duration(nearest-now.Unix()) * time.Second
		if delay < time.Second {
			delay = time.Second
		}
		timer := newTimer(options, delay)
	wait:
		for {
			select {
			case <-ctx.Done():
				stopTimer(timer)
				logWorker(logger, "INFO", "worker.run", "stopped", "后台 Worker 已停止")
				return nil
			case <-wake:
				if options.Telemetry != nil {
					options.Telemetry.Notify()
				}
				stopTimer(timer)
				break wait
			case <-timer.C():
				break wait
			}
		}
	}
}

func validateOptions(options Options) error {
	for name, value := range map[string]string{"Catalog 根目录": options.Root, "PID 文件": options.PIDFile, "模块配置": options.ModuleConfig} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s不能为空", name)
		}
	}
	if options.Now == nil {
		return errors.New("Worker 时钟不能为空")
	}
	return nil
}
