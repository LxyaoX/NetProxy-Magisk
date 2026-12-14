// Package module 提供模块业务操作的 Go 应用服务。
package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/inbound"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/subscription"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/telemetry"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/worker"
)

// Options 描述模块目录、运行时目录和平台适配器路径。
type Options struct {
	ModuleDir          string
	ManagerVersion     string
	ManagerVersionCode string
	CatalogRoot        string
	ModuleConfig       string
	InboundConfig      string
	SingBoxPath        string
	SingBoxDir         string
	RuntimeDir         string
	StateFile          string
	ProgressDir        string
	LogDir             string
	ServiceAddress     string
	ServiceSecret      string
	WorkerPIDFile      string
	WorkerLogFile      string
	WiFiStateFile      string
	RequestTimeout     time.Duration
	// TransferContext 仅在服务生命周期结束时取消订阅下载，不取消持久事务。
	TransferContext    context.Context
	NetworkStateReader worker.NetworkStateReader
	Telemetry          *telemetry.Reporter
	configEditors      map[string]*moduleconfig.Editor
	networkEvaluation  *NetworkEvaluation
}

// NewOptions 根据模块根目录返回完整的默认路径。
func NewOptions(moduleDir string) Options {
	layout := paths.New(moduleDir)
	return Options{
		ModuleDir:      layout.Root(),
		CatalogRoot:    layout.Catalog(),
		ModuleConfig:   layout.ModuleConfig(),
		InboundConfig:  layout.InboundConfig(),
		SingBoxPath:    layout.SingBox(),
		SingBoxDir:     layout.SingBoxDir(),
		RuntimeDir:     layout.Runtime(),
		StateFile:      layout.ServiceState(),
		ProgressDir:    layout.ProgressDir(),
		LogDir:         layout.Logs(),
		ServiceAddress: serviceapi.DefaultAddress,
		ServiceSecret:  serviceapi.DefaultSecret,
		WorkerPIDFile:  layout.WorkerPID(),
		WorkerLogFile:  layout.ServiceLog(),
		WiFiStateFile:  layout.WiFiState(),
		RequestTimeout: 8 * time.Second,
		Telemetry:      telemetry.New(layout),
	}
}

// PrepareResult 描述一次运行时准备结果。
type PrepareResult struct {
	catalog.RuntimeResult
	Config  string             `json:"config"`
	Backend string             `json:"backend"`
	Network *NetworkEvaluation `json:"-"`
}

// Prepare 生成 Catalog、出站和当前受管入站运行时配置。
func Prepare(ctx context.Context, options Options) (PrepareResult, error) {
	if err := options.validate(); err != nil {
		return PrepareResult{}, err
	}
	for _, path := range []string{options.RuntimeDir, filepath.Dir(options.StateFile)} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return PrepareResult{}, err
		}
	}
	config, err := inbound.Load(options.InboundConfig)
	if err != nil {
		return PrepareResult{}, err
	}
	if err := validateManagedConfig(options, config); err != nil {
		return PrepareResult{}, err
	}
	runtime, err := catalog.BuildRuntimeChecked(ctx, options.CatalogRoot, nil)
	if err != nil {
		return PrepareResult{}, err
	}
	network, err := configuredNetwork(ctx, options)
	if err != nil {
		return PrepareResult{}, err
	}
	if network.DesiredMode == "Direct" {
		if err := validateDirectRouting(options); err != nil {
			return PrepareResult{}, err
		}
	}
	config, err = config.WithDNSBypass(network.DesiredMode == "Direct")
	if err != nil {
		return PrepareResult{}, err
	}
	built, err := config.Build(ctx)
	if err != nil {
		return PrepareResult{}, err
	}
	configPath := paths.RuntimeConfig(options.RuntimeDir)
	if err := writeEffectiveConfig(ctx, options.SingBoxDir, configPath, built.Runtime.Inbounds, runtime.Providers); err != nil {
		return PrepareResult{}, err
	}
	for _, ref := range built.MissingPackages {
		logService(options, "WARN", "inbound.package", "skipped", "分应用代理跳过未安装应用: %s", ref.String())
	}
	return PrepareResult{RuntimeResult: runtime, Config: configPath, Backend: config.Backend, Network: &network}, nil
}

func Check(ctx context.Context, options Options) (PrepareResult, error) {
	prepared, err := Prepare(ctx, options)
	if err != nil {
		return PrepareResult{}, err
	}
	if options.SingBoxPath == "" {
		return prepared, errors.New("sing-box 路径为空")
	}
	return prepared, checkPreparedConfiguration(ctx, options, prepared)
}

func lockCatalogChange(ctx context.Context, options Options) (Options, func(), error) {
	if err := options.validate(); err != nil {
		return options, nil, err
	}
	return lockManagedConfig(ctx, options)
}

func lockManagedConfig(ctx context.Context, options Options) (Options, func(), error) {
	lock, err := waitLifecycleLock(ctx, options.StateFile)
	if err != nil {
		return options, nil, err
	}
	if err := recoverConfigApply(ctx, options); err != nil {
		lock.release()
		return options, nil, err
	}
	options, release, err := lockConfigFiles(ctx, options, options.ModuleConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		lock.release()
		return options, nil, err
	}
	return options, func() { release(); lock.release() }, nil
}

// SyncCatalog serializes committed Provider changes with the service lifecycle.
func SyncCatalog(ctx context.Context, options Options, groupID string, structureChanged bool) (string, bool, error) {
	local, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	options, release, err := lockCatalogChange(local, options)
	if err != nil {
		return "", false, err
	}
	defer release()
	if !service.ProcessRunning(options.SingBoxPath) {
		return subscription.RuntimeSyncNotRunning, false, nil
	}
	if !structureChanged && runtimeHasProvider(local, options, groupID) {
		return subscription.RuntimeSyncApplied, true, nil
	}
	transaction, err := beginConfigApply(options, "")
	if err != nil {
		return "", true, err
	}
	if err := applyCatalogReload(ctx, options, transaction); err != nil {
		return "", true, err
	}
	return subscription.RuntimeSyncApplied, true, nil
}

func (options Options) validate() error {
	for name, value := range map[string]string{"模块配置": options.ModuleConfig, "Catalog": options.CatalogRoot, "入站配置": options.InboundConfig} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s路径不能为空", name)
		}
	}
	return nil
}

func workerOptions(options Options) worker.Options {
	workerOptions := worker.Options{
		Root:                options.CatalogRoot,
		ProgressDir:         options.ProgressDir,
		TransferContext:     options.TransferContext,
		PIDFile:             options.WorkerPIDFile,
		LogFile:             options.WorkerLogFile,
		ModuleConfig:        options.ModuleConfig,
		APIConfig:           paths.New(options.ModuleDir).APIConfig(),
		SingBoxPath:         options.SingBoxPath,
		ServiceAddress:      options.ServiceAddress,
		ServiceSecret:       options.ServiceSecret,
		NetworkWatchEnabled: true,
		GuardProviderCommit: ProviderCommitGuard(options),
		SyncCatalog: func(ctx context.Context, groupID string, structureChanged bool) (string, bool, error) {
			return SyncCatalog(ctx, options, groupID, structureChanged)
		},
		Now: time.Now,
		NetworkEvaluate: func(ctx context.Context, networkType, ssid string) error {
			_, err := EvaluateNetwork(ctx, options, networkType, ssid)
			return err
		},
	}
	if options.Telemetry != nil {
		workerOptions.Telemetry = options.Telemetry
		workerOptions.CoreRunning = func() bool {
			state, err := ReadServiceState(options.StateFile)
			return err == nil && state.State == "ready" && state.PID > 0 && service.FindProcess(options.SingBoxPath, int(state.PID)) == int(state.PID)
		}
	}
	return workerOptions
}

// RecordActivity 仅记录公共客户端的活跃；停服入口不能为统计重新启动 Worker。
func RecordActivity(ctx context.Context, options Options, startWorker bool) {
	if options.Telemetry == nil || ctx.Err() != nil {
		return
	}
	if added, err := options.Telemetry.RecordActive(time.Now()); added && err == nil {
		options.Telemetry.Notify()
		if startWorker {
			_ = EnsureWorker(ctx, options)
		}
	}
}
