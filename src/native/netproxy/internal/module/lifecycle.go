package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	moduleconfig "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/config"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/inbound"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/logfile"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/worker"
)

// ServiceResult 描述一次服务操作结束后的统一状态快照。
type ServiceResult struct {
	Action string         `json:"action"`
	Status service.Status `json:"status"`
}

func toggleServiceAction(state string) (string, error) {
	switch state {
	case "ready":
		return "stop", nil
	case "", "stopped", "failed":
		return "start", nil
	case "preparing", "starting", "stopping":
		return "", fmt.Errorf("服务正在切换 (%s)", state)
	default:
		return "start", nil
	}
}

// ManageService 执行 sing-box 生命周期操作。生命周期锁、状态落盘和进程管理全部在 Go 内完成。
func ManageService(ctx context.Context, options Options, action string) (ServiceResult, error) {
	action = strings.TrimSpace(action)
	if action == "status" {
		return serviceResult(ctx, options, action)
	}
	if action == "check" {
		if err := CheckService(ctx, options); err != nil {
			return ServiceResult{}, err
		}
		return serviceResult(ctx, options, action)
	}
	if action != "start" && action != "stop" && action != "restart" && action != "reload" && action != "toggle" {
		return ServiceResult{}, fmt.Errorf("未知服务操作: %s", action)
	}

	lock, err := acquireLifecycleLock(options.StateFile)
	if err != nil {
		return ServiceResult{}, err
	}
	defer lock.release()

	if action == "toggle" {
		state, stateErr := ReadServiceState(options.StateFile)
		if stateErr != nil {
			return ServiceResult{}, fmt.Errorf("读取服务状态失败: %w", stateErr)
		}
		action, err = toggleServiceAction(state.State)
		if err != nil {
			return ServiceResult{}, err
		}
	}

	switch action {
	case "start":
		err = StartService(ctx, options)
	case "stop":
		transaction, markErr := markConfigApplyStopped(options)
		err = StopService(ctx, options)
		if transaction != nil && errors.Is(err, ErrForcedTermination) {
			err = errors.Join(err, transaction.markCleanupFailed())
		}
		if markErr != nil || err != nil {
			err = errors.Join(markErr, err)
		} else {
			recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			err = recoverConfigApply(recovery, options)
			cancel()
		}
	case "restart":
		if err = StopService(ctx, options); err == nil {
			err = StartService(ctx, options)
		}
	case "reload":
		err = ReloadService(ctx, options)
	}
	if err != nil {
		return ServiceResult{}, err
	}
	if action == "start" || action == "restart" {
		if err := EnsureWorker(ctx, options); err != nil {
			// Worker 独立于 sing-box，不能因为订阅调度启动失败而把已经就绪的核心判为失败。
			logService(options, "WARN", "worker.start", "failed", "后台 Worker 启动失败: %v", err)
		}
	}
	return serviceResult(ctx, options, action)
}

// StartService 生成运行时配置，启动 sing-box，并在控制面及入站就绪后记录实例身份。
func StartService(ctx context.Context, options Options) (err error) {
	if err := validateLifecycleOptions(options); err != nil {
		return err
	}
	if err := recoverConfigApply(ctx, options); err != nil {
		return err
	}
	options, release, err := lockConfigFiles(ctx, options, options.ModuleConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return err
	}
	defer release()
	state, stateErr := ReadServiceState(options.StateFile)
	if stateErr != nil {
		return fmt.Errorf("读取服务状态失败: %w", stateErr)
	}
	if pid := service.FindProcess(options.SingBoxPath, int(state.PID)); pid > 0 {
		if err := ensureSingBoxRootCgroup(pid); err != nil {
			message := "sing-box 无法加入 root cgroup"
			stateErr := writeServiceState(options.StateFile, "failed", int64(pid), state.StartedAt, 0, message)
			logService(options, "ERROR", "service.cgroup", "failed", "%s: %v", message, err)
			return errors.Join(fmt.Errorf("%s: %w", message, err), stateErr)
		}
		startedAt, err := serviceStartedAtMillis(ctx, options)
		if err != nil {
			failure := readyFailure(err)
			message := "已有 sing-box 进程，但" + failure.message
			stateErr := writeServiceState(options.StateFile, "failed", int64(pid), state.StartedAt, 0, message)
			logEventWithCode(options, "ERROR", "service", "service.start", "failed", failure.code, "%s (PID %d)", message, pid)
			return errors.Join(&lifecycleFailure{failure.code, message, err}, stateErr)
		}
		readyAt := state.ReadyAt
		if readyAt <= 0 {
			readyAt = time.Now().Unix()
		}
		var identity []ServiceIdentity
		if state.PID == int64(pid) && state.CoreStartedAtMillis == startedAt && state.ActiveBackend != "" {
			identity = append(identity, ServiceIdentity{state.ActiveBackend, startedAt})
		}
		if _, err := applyConfiguredNetwork(ctx, options, reloadNetworkConfig); err != nil {
			return err
		}
		// 网络策略可能已经重载实例，不能再写回重载前的启动身份。
		if refreshed, _ := ReadServiceState(options.StateFile); refreshed.CoreStartedAtMillis != state.CoreStartedAtMillis && refreshed.State == "ready" {
			return nil
		}
		if err := writeServiceState(options.StateFile, "ready", int64(pid), startedAt/1000, readyAt, "", identity...); err != nil {
			return err
		}
		logService(options, "WARN", "service.start", "already-running", "sing-box 已在运行 (PID: %d)", pid)
		return nil
	}

	logService(options, "INFO", "service.start", "started", "启动 sing-box 服务")
	if err := writeServiceState(options.StateFile, "preparing", 0, 0, 0, ""); err != nil {
		return err
	}
	prepared, err := Prepare(ctx, options)
	if err != nil {
		return failServiceStart(options, 0, 0, "service.prepare_failed", "运行时配置生成失败", err)
	}
	if err := checkPreparedConfiguration(ctx, options, prepared); err != nil {
		return failServiceStart(options, 0, 0, "service.config_invalid", "", err)
	}
	return startPreparedService(ctx, options, prepared)
}

// StopService 终止 sing-box 并清理所有可重建运行时配置。
func StopService(_ context.Context, options Options) error {
	if err := ensureLifecycleStateDir(options); err != nil {
		return err
	}
	state, stateErr := ReadServiceState(options.StateFile)
	if stateErr != nil {
		state = ServiceState{Schema: 1, State: "stopped"}
	}
	pid := service.FindProcess(options.SingBoxPath, int(state.PID))
	logService(options, "INFO", "service.stop", "started", "停止 sing-box 服务")
	stateWriteErr := writeServiceState(options.StateFile, "stopping", int64(pid), state.StartedAt, 0, "")
	if pid > 0 {
		if err := terminateService(options, pid); err != nil {
			message := logfile.RedactMessage("sing-box 进程停止失败: " + err.Error())
			failedWriteErr := writeServiceState(options.StateFile, "failed", int64(pid), state.StartedAt, 0, message)
			logEventWithCode(options, "ERROR", "service", "service.stop", "failed", "service.stop_failed", "%s (PID %d)", message, pid)
			return errors.Join(&lifecycleFailure{"service.stop_failed", message, err}, stateErr, stateWriteErr, failedWriteErr)
		}
	}
	cleanupErr := cleanupRuntimeFiles(options)
	stoppedWriteErr := writeServiceState(options.StateFile, "stopped", 0, 0, 0, "")
	if err := errors.Join(stateErr, stateWriteErr, stoppedWriteErr); err != nil {
		logEventWithCode(options, "ERROR", "service", "service.stop", "failed", "service.state_write", "核心已退出，但无法确认服务状态已保存: %v", err)
		return fmt.Errorf("停止 sing-box 已完成，但服务状态写入失败: %w", err)
	}
	if cleanupErr != nil {
		logEventWithCode(options, "WARN", "service", "service.stop", "partial", "service.cleanup_failed", "核心已退出，但运行时配置清理失败: %v", cleanupErr)
	} else {
		logService(options, "INFO", "service.stop", "success", "sing-box 服务已停止")
	}
	return nil
}

// ReloadService 原位重载已运行实例，并等待 Service API 报告新的启动时间。
func ReloadService(ctx context.Context, options Options) (err error) {
	if err := validateLifecycleOptions(options); err != nil {
		return err
	}
	if err := recoverConfigApply(ctx, options); err != nil {
		return err
	}
	options, release, err := lockConfigFiles(ctx, options, options.ModuleConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return err
	}
	defer release()
	defer func() {
		if err != nil {
			logOperation(options, "service", "service.reload", "重新加载 sing-box", false, err)
		}
	}()
	state, stateErr := ReadServiceState(options.StateFile)
	if stateErr != nil {
		return fmt.Errorf("读取服务状态失败: %w", stateErr)
	}
	pid := service.FindProcess(options.SingBoxPath, int(state.PID))
	if pid <= 0 {
		return errors.New("sing-box 未运行，无法重新加载")
	}
	if _, err := serviceStartedAtMillis(ctx, options); err != nil {
		return readyFailure(err)
	}
	configured, err := inbound.Load(options.InboundConfig)
	if err != nil {
		return err
	}
	if state.ActiveBackend != "" && state.ActiveBackend != configured.Backend {
		return &inbound.ValidationError{Diagnostics: []inbound.Diagnostic{{Level: "error", Code: "inbound.restart_required", Message: "运行后端与配置不同，请重启服务"}}}
	}
	logService(options, "INFO", "service.reload", "started", "重新加载 sing-box 配置")
	return reloadAppliedConfig(ctx, options)
}

func reloadAppliedConfig(ctx context.Context, options Options) error {
	prepared, err := Prepare(ctx, options)
	if err != nil {
		return fmt.Errorf("重新加载配置生成失败: %w", err)
	}
	if err := checkPreparedConfiguration(ctx, options, prepared); err != nil {
		return err
	}
	return reloadPreparedService(ctx, options, prepared)
}

func reloadConfigSnapshot(ctx context.Context, options Options, journal configApplyJournal) error {
	prepared := prepareFromConfigJournal(options, journal)
	if _, err := os.Stat(prepared.Config); err != nil {
		return fmt.Errorf("旧运行时配置快照不可用: %w", err)
	}
	if !service.ProcessRunning(options.SingBoxPath) {
		return startPreparedService(ctx, options, prepared)
	}
	return reloadPreparedService(ctx, options, prepared)
}

// CheckService 在隔离运行时目录中检查完整 sing-box 配置，不影响正在运行的实例。
func CheckService(ctx context.Context, options Options) error {
	if err := validateLifecycleOptions(options); err != nil {
		return err
	}
	lock, err := acquireLifecycleLock(options.StateFile)
	if err != nil {
		return err
	}
	defer lock.release()
	if err := recoverConfigApply(ctx, options); err != nil {
		return err
	}
	options, release, err := lockConfigFiles(ctx, options, options.ModuleConfig, options.InboundConfig, paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return err
	}
	defer release()
	temporary, err := os.MkdirTemp(filepath.Dir(options.StateFile), "config-check-")
	if err != nil {
		return fmt.Errorf("创建配置检查目录失败: %w", err)
	}
	defer os.RemoveAll(temporary)
	checkOptions := options
	checkOptions.RuntimeDir = temporary
	return checkPreparedOptions(ctx, checkOptions)
}

// Boot 承载 service 阶段的最小开机流程：先拉起唯一 Worker，再等待系统启动完成并按配置启动服务。
// Worker 只承载管理接口与配置监听，不依赖开机完成；提前启动可让管理器在开机后立即可用。
func Boot(ctx context.Context, options Options) error {
	if err := os.MkdirAll(options.LogDir, 0o700); err != nil {
		return err
	}
	logService(options, "INFO", "module.boot", "started", "NetProxy 开机服务启动")
	if err := EnsureWorker(ctx, options); err != nil {
		logService(options, "WARN", "worker.start", "failed", "后台 Worker 启动失败，可稍后手动重试: %v", err)
	}
	logService(options, "INFO", "module.boot", "waiting", "等待 Android 启动完成")
	if err := newBootCompletedWaitCommand(ctx).Run(); err != nil {
		return fmt.Errorf("等待系统启动完成失败: %w", err)
	}
	logService(options, "INFO", "module.boot", "ready", "Android 启动完成")
	var compatibility sync.WaitGroup
	compatibility.Go(func() { RepairGoogleConnectivity(ctx, options, time.Minute) })
	defer compatibility.Wait()
	config, err := moduleconfig.LoadModule(options.ModuleConfig)
	if err != nil {
		return fmt.Errorf("加载模块配置失败: %w", err)
	}
	if config.AutoStart {
		if _, err := ManageService(ctx, options, "start"); err != nil {
			logService(options, "WARN", "service.start", "failed", "代理服务开机启动失败，可在导入节点或修正配置后手动启动: %v", err)
		}
	} else {
		logService(options, "INFO", "service.start", "skipped", "开机自启动已禁用，跳过启动")
	}
	logService(options, "INFO", "module.boot", "success", "开机服务流程结束")
	return nil
}

func newBootCompletedWaitCommand(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "resetprop", "-w", "sys.boot_completed", "0")
}

func EnsureWorker(ctx context.Context, options Options) error {
	executable := paths.New(options.ModuleDir).Executable()
	if _, err := worker.Start(ctx, workerOptions(options), executable); err != nil {
		return err
	}
	return nil
}

func serviceResult(ctx context.Context, options Options, action string) (ServiceResult, error) {
	status, err := service.ReadStatus(ctx, networkControlOptions(options))
	if err != nil {
		return ServiceResult{}, err
	}
	return ServiceResult{Action: action, Status: status}, nil
}

func logService(options Options, level, event, result, format string, args ...any) {
	logEvent(options, level, "service", event, result, format, args...)
}
