package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/inbound"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/worker"
)

const unknownOutboundMode = "unknown"

var serviceFindProcess = FindProcess

// Options 描述控制面访问所需的模块路径和 Service API 参数。
type Options struct {
	CatalogRoot    string
	ModuleConfig   string
	SingBoxConfig  string
	InboundConfig  string
	StateFile      string
	ProgressDir    string
	WorkerPIDFile  string
	SingBoxPath    string
	ServiceAddress string
	ServiceSecret  string
	RequestTimeout time.Duration
}

// Status 是仪表盘使用的服务状态快照，字段与 netproxyctl schema=1 保持一致。
type Status struct {
	State                  string   `json:"state"`
	ConfiguredBackend      string   `json:"configured_backend"`
	ActiveBackend          *string  `json:"active_backend"`
	PID                    *int     `json:"pid"`
	StartedAt              int64    `json:"started_at"`
	CoreStartedAtMillis    int64    `json:"core_started_at_millis"`
	ReadyAt                int64    `json:"ready_at"`
	UptimeSeconds          int64    `json:"uptime_seconds"`
	Error                  string   `json:"error"`
	OutboundMode           string   `json:"outbound_mode"`
	ConfiguredOutboundMode string   `json:"configured_outbound_mode"`
	AvailableOutboundModes []string `json:"available_outbound_modes"`
	MemoryBytes            uint64   `json:"memory_bytes"`
	ProcessCPUTicks        uint64   `json:"process_cpu_ticks"`
	SystemCPUTicks         uint64   `json:"system_cpu_ticks"`
	CPUCount               int      `json:"cpu_count"`
	ConnectionsIn          int32    `json:"connections_in"`
	ConnectionsOut         int32    `json:"connections_out"`
	UploadTotal            int64    `json:"upload_total"`
	DownloadTotal          int64    `json:"download_total"`
	WorkerState            string   `json:"worker_state"`
	WorkerPID              *int     `json:"worker_pid"`
}

// Error 是控制操作可以直接返回给 netproxyctl 的结构化错误。
type Error struct {
	Code    string
	Message string
	Data    any
}

func (e *Error) Error() string {
	return e.Message
}

// ModeState 描述持久化出站模式以及核心当前模式。
type ModeState struct {
	Mode        string   `json:"mode"`
	RuntimeMode string   `json:"runtime_mode,omitempty"`
	Available   []string `json:"available"`
}

// ReadStatus 读取模块状态并在服务就绪时合并 Service API 快照。
func ReadStatus(ctx context.Context, options Options) (Status, error) {
	options = normalizeOptions(options)
	state, err := ReadRecordedState(options.StateFile)
	if err != nil {
		return Status{}, err
	}
	modes, err := moduleconfig.LoadModes(options.SingBoxConfig)
	if err != nil {
		return Status{}, err
	}
	status := Status{
		State:                  state.State,
		StartedAt:              state.StartedAt,
		ReadyAt:                state.ReadyAt,
		Error:                  state.Error,
		OutboundMode:           unknownOutboundMode,
		ConfiguredOutboundMode: modes.Mode,
		AvailableOutboundModes: modes.Available,
		CPUCount:               1,
		WorkerState:            "stopped",
	}
	if options.InboundConfig != "" {
		config, err := inbound.Load(options.InboundConfig)
		if err != nil {
			return Status{}, err
		}
		status.ConfiguredBackend = config.Backend
	}

	pid := serviceFindProcess(options.SingBoxPath, int(state.PID))
	if pid <= 0 {
		status.PID = nil
		if (state.State == "preparing" && state.PID > 0) || state.State == "starting" || state.State == "ready" || state.State == "stopping" {
			status.State = "failed"
			if status.Error == "" {
				status.Error = "sing-box 进程已退出"
			}
		}
	} else {
		status.PID = &pid
		if status.State == "stopped" || state.PID != int64(pid) {
			status.State = "starting"
		}
	}
	status.ProcessCPUTicks, status.SystemCPUTicks, status.CPUCount = CPUUsage(pid)

	if status.State == "ready" && status.ReadyAt > 0 {
		if elapsed := time.Now().Unix() - status.ReadyAt; elapsed >= 0 {
			status.UptimeSeconds = elapsed
		}
	}

	if worker, err := readWorkerStatus(ctx, options); err == nil {
		status.WorkerState = worker.State
		if worker.State == "running" && worker.PID > 0 {
			pid := worker.PID
			status.WorkerPID = &pid
		}
	}

	if status.State == "ready" {
		mergeRuntimeStatus(ctx, options, &status, state)
	} else if status.State == "stopped" {
		// 服务未运行时没有核心实时模式，展示持久化配置作为下一次启动模式。
		status.OutboundMode = status.ConfiguredOutboundMode
	}
	return status, ctx.Err()
}

// ReadNodes 读取 Catalog 节点组，不依赖 sing-box 是否运行。
func ReadNodes(ctx context.Context, options Options, groupID string) ([]catalog.GroupSnapshot, error) {
	options = normalizeOptions(options)
	if options.CatalogRoot == "" {
		return nil, errors.New("Catalog 根目录不能为空")
	}
	if groupID != "" {
		resolved, err := catalog.ResolveGroup(ctx, options.CatalogRoot, groupID)
		if err != nil {
			return nil, err
		}
		groupID = resolved
	}
	return catalog.Scan(ctx, catalog.ScanOptions{
		Root: options.CatalogRoot, GroupID: groupID,
		ProgressDir: options.ProgressDir, WithNodes: true,
	})
}

// ReadMode 读取主配置模式，并在核心运行时补充当前 Service API 模式。
func ReadMode(ctx context.Context, options Options) (ModeState, error) {
	options = normalizeOptions(options)
	modes, err := moduleconfig.LoadModes(options.SingBoxConfig)
	if err != nil {
		return ModeState{}, err
	}
	state := ModeState{Mode: modes.Mode, Available: modes.Available}
	if ProcessRunning(options.SingBoxPath) {
		state.RuntimeMode, _ = readRuntimeMode(ctx, options)
	}
	return state, ctx.Err()
}

// ReadRuntimeMode 读取 Service API 当前出站模式。
func ReadRuntimeMode(ctx context.Context, options Options) (string, error) {
	return readRuntimeMode(ctx, normalizeOptions(options))
}

// SetMode 提交内核原生模式，并确认内核没有静默拒绝该模式。
func SetMode(ctx context.Context, options Options, mode string) error {
	return withClient(ctx, options, func(requestContext context.Context, client *serviceapi.Client) error {
		if err := client.SetMode(requestContext, mode); err != nil {
			return err
		}
		actual, err := client.Mode(requestContext)
		if err != nil {
			return err
		}
		if actual.Current != mode {
			return fmt.Errorf("核心模式未生效: 期望 %s，实际 %s", mode, actual.Current)
		}
		return nil
	})
}

// CloseAllConnections 关闭核心当前维护的全部连接。
func CloseAllConnections(ctx context.Context, options Options) error {
	return withClient(ctx, options, func(requestContext context.Context, client *serviceapi.Client) error {
		return client.CloseAllConnections(requestContext)
	})
}

func normalizeOptions(options Options) Options {
	layout := paths.Default()
	if options.SingBoxConfig == "" {
		options.SingBoxConfig = paths.SingBoxConfig(layout.SingBoxDir())
	}
	if options.ServiceAddress == "" {
		options.ServiceAddress = serviceapi.DefaultAddress
	}
	if options.ServiceSecret == "" {
		options.ServiceSecret = serviceapi.DefaultSecret
	}
	if options.RequestTimeout <= 0 {
		options.RequestTimeout = 8 * time.Second
	}
	if options.ProgressDir == "" {
		options.ProgressDir = layout.ProgressDir()
	}
	if options.WorkerPIDFile == "" {
		options.WorkerPIDFile = layout.WorkerPID()
	}
	return options
}

func withClient(ctx context.Context, options Options, fn func(context.Context, *serviceapi.Client) error) error {
	_, err := withClientValue(ctx, options, func(requestContext context.Context, client *serviceapi.Client) (struct{}, error) {
		return struct{}{}, fn(requestContext, client)
	})
	return err
}

func newClient(ctx context.Context, options Options) (*serviceapi.Client, context.Context, context.CancelFunc, error) {
	options = normalizeOptions(options)
	client, err := serviceapi.New(options.ServiceAddress, options.ServiceSecret)
	if err != nil {
		return nil, nil, nil, err
	}
	requestContext, cancel := context.WithTimeout(ctx, options.RequestTimeout)
	return client, requestContext, cancel, nil
}

func withClientValue[T any](ctx context.Context, options Options, fn func(context.Context, *serviceapi.Client) (T, error)) (T, error) {
	var zero T
	client, requestContext, cancel, err := newClient(ctx, options)
	if err != nil {
		return zero, err
	}
	defer cancel()
	defer client.Close()
	return fn(requestContext, client)
}

func readRuntimeMode(ctx context.Context, options Options) (string, error) {
	options.RequestTimeout = 500 * time.Millisecond
	return withClientValue(ctx, options, func(requestContext context.Context, client *serviceapi.Client) (string, error) {
		mode, err := client.Mode(requestContext)
		if err != nil {
			return "", err
		}
		if mode.Current == "" {
			return "", errors.New("核心未返回当前模式")
		}
		return mode.Current, nil
	})
}

func mergeRuntimeStatus(ctx context.Context, options Options, status *Status, state RecordedState) {
	status.OutboundMode = unknownOutboundMode
	_ = withClient(ctx, options, func(requestContext context.Context, client *serviceapi.Client) error {
		var (
			mode        serviceapi.Mode
			modeErr     error
			apiStatus   serviceapi.Status
			statusErr   error
			waitGroup   sync.WaitGroup
			started     serviceapi.StartedAt
			identityErr error
		)
		confirmedIdentity := status.PID != nil && state.PID == int64(*status.PID) && state.CoreStartedAtMillis > 0 && state.ActiveBackend == "ebpf"
		if confirmedIdentity {
			waitGroup.Go(func() { started, identityErr = client.StartedAt(requestContext) })
		}
		waitGroup.Go(func() {
			modeContext, modeCancel := context.WithTimeout(requestContext, 500*time.Millisecond)
			defer modeCancel()
			mode, modeErr = client.Mode(modeContext)
		})
		waitGroup.Go(func() {
			apiStatus, statusErr = client.Status(requestContext)
		})
		waitGroup.Wait()
		if confirmedIdentity && identityErr == nil && started.UnixMilli == state.CoreStartedAtMillis {
			status.CoreStartedAtMillis = started.UnixMilli
			backend := state.ActiveBackend
			status.ActiveBackend = &backend
		}

		if modeErr == nil && mode.Current != "" {
			status.OutboundMode = mode.Current
		}
		if statusErr != nil {
			return nil
		}
		status.MemoryBytes = apiStatus.Memory
		status.ConnectionsIn = apiStatus.ConnectionsIn
		status.ConnectionsOut = apiStatus.ConnectionsOut
		status.UploadTotal = apiStatus.UplinkTotal
		status.DownloadTotal = apiStatus.DownlinkTotal
		return nil
	})
}

func readWorkerStatus(ctx context.Context, options Options) (worker.Status, error) {
	workerOptions := worker.NewOptions(options.CatalogRoot)
	workerOptions.ProgressDir = options.ProgressDir
	workerOptions.PIDFile = options.WorkerPIDFile
	workerOptions.ModuleConfig = options.ModuleConfig
	return worker.ReadStatus(ctx, workerOptions)
}
