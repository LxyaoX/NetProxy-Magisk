package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/logfile"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/serviceapi"
)

const serviceReadyTimeout = 30 * time.Second

var (
	serviceStopTimeout       = 10 * time.Second
	writeServiceState        = WriteServiceState
	terminateServiceForStart = terminateService
	terminateSignalStop      = signalServiceStop
	terminateSignalKill      = signalServiceKill
	terminateProcessAlive    = serviceProcessAlive
	ErrForcedTermination     = errors.New("sing-box 已强制终止，无法确认入站及路由清理，请重启设备后重试")
)

// 事务内只启动已经准备好的快照，不恢复或重建正在应用的 journal。
func startPreparedService(ctx context.Context, options Options, prepared PrepareResult) (err error) {
	options.networkEvaluation = prepared.Network
	if err := ctx.Err(); err != nil {
		return err
	}
	// 升级后内置规则已更换，残留的规则集缓存记录会让内核在启动阶段重下规则集。
	if err := resetRuleSetCacheFromConfig(prepared.Config, options.SingBoxDir); err != nil {
		logService(options, "WARN", "service.cache", "failed", "规则集缓存未能清空: %v", err)
	}
	command, logFile, err := newSingBoxCommand(options, prepared)
	if err != nil {
		return failServiceStart(options, 0, 0, "service.launch_failed", "无法打开内核日志", err)
	}
	checkpoint := checkpointCoreLog(logFile.Name())
	attemptedAt := time.Now()
	stage := "launch"
	defer func() {
		if ctx.Err() == nil {
			_ = options.Telemetry.RecordStart(time.Now(), time.Since(attemptedAt), stage, err == nil)
		}
	}()
	ensureServiceNofileLimit()
	if applied := ensureKernelNetworkTuning(); len(applied) > 0 {
		logService(options, "INFO", "service.net_tune", "applied", "内核网络调优已应用: %s", strings.Join(applied, ", "))
	}
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		return failServiceStart(options, 0, 0, "service.launch_failed", "sing-box 进程启动失败", err)
	}
	pid := command.Process.Pid
	// 常驻 Worker 直接拉起内核时，后台回收退出状态，避免反复启停累积僵尸子进程。
	go func() { _ = command.Wait() }()
	stage = "cgroup"
	if err := ensureSingBoxRootCgroup(pid); err != nil {
		_ = logFile.Close()
		cause := &lifecycleFailure{"service.cgroup_failed", "sing-box 无法加入 root cgroup: " + err.Error(), err}
		return failServiceStart(options, pid, 0, cause.code, "", checkpoint.failure(logFile.Name(), cause))
	}
	if err := ensureSingBoxOOMScoreAdj(pid); err != nil {
		logService(options, "WARN", "service.oom", "failed", "无法调整 sing-box oom_score_adj: %v", err)
	}
	_ = logFile.Close()
	startedAt := time.Now().Unix()
	stage = "state"
	if err := writeServiceState(options.StateFile, "starting", int64(pid), startedAt, 0, ""); err != nil {
		return failServiceStateWrite(options, pid, startedAt, "starting", err)
	}

	stage = "ready"
	actualStartedAt, err := waitForServiceReady(ctx, options, pid, serviceReadyTimeout, 0)
	if err != nil {
		return failServiceStart(options, pid, startedAt, "service.ready_failed", "", checkpoint.failure(logFile.Name(), err))
	}
	startedAt = actualStartedAt / 1000
	stage = "mode"
	if _, err := syncConfiguredMode(ctx, options); err != nil {
		return failServiceStart(options, pid, startedAt, "service.mode_sync_failed", "运行时出站模式同步失败", err)
	}
	readyAt := time.Now().Unix()
	stage = "state"
	if err := writeServiceState(options.StateFile, "ready", int64(pid), startedAt, readyAt, "", ServiceIdentity{prepared.Backend, actualStartedAt}); err != nil {
		return failServiceStateWrite(options, pid, startedAt, "ready", err)
	}
	logService(options, "INFO", "service.start", "success", "sing-box 已就绪，后端 %s，PID %d，耗时 %d ms", prepared.Backend, pid, time.Since(attemptedAt).Milliseconds())
	return nil
}

func reloadPreparedService(ctx context.Context, options Options, prepared PrepareResult) error {
	options.networkEvaluation = prepared.Network
	state, _ := ReadServiceState(options.StateFile)
	pid := service.FindProcess(options.SingBoxPath, int(state.PID))
	if pid <= 0 {
		return errors.New("sing-box 未运行，无法重新加载")
	}
	oldStartedAtMillis, err := serviceStartedAtMillis(ctx, options)
	if err != nil {
		return readyFailure(err)
	}
	oldStartedAt := oldStartedAtMillis / 1000
	if err := writeServiceState(options.StateFile, "starting", int64(pid), oldStartedAt, 0, ""); err != nil {
		return err
	}
	coreLog, _ := LogFile(options, "core")
	checkpoint := checkpointCoreLog(coreLog)
	started := time.Now()
	if err := signalServiceReload(pid); err != nil {
		return restoreReloadState(options, pid, oldStartedAt, "service.reload_signal", err)
	}
	startedAt, err := waitForServiceReady(ctx, options, pid, serviceReadyTimeout, oldStartedAtMillis)
	if err != nil {
		return restoreReloadState(options, pid, oldStartedAt, "service.ready_failed", checkpoint.failure(coreLog, err))
	}
	if _, err := syncConfiguredMode(ctx, options); err != nil {
		return restoreReloadState(options, pid, startedAt/1000, "service.mode_sync_failed", err)
	}
	if err := writeServiceState(options.StateFile, "ready", int64(pid), startedAt/1000, time.Now().Unix(), "", ServiceIdentity{prepared.Backend, startedAt}); err != nil {
		return err
	}
	logService(options, "INFO", "service.reload", "success", "sing-box 已应用新配置，PID %d，耗时 %d ms", pid, time.Since(started).Milliseconds())
	return nil
}

func validateLifecycleOptions(options Options) error {
	if err := options.validate(); err != nil {
		return err
	}
	checks := []struct {
		name  string
		path  string
		isDir bool
	}{
		{name: "sing-box 二进制", path: options.SingBoxPath},
		{name: "sing-box 主配置", path: paths.SingBoxConfig(options.SingBoxDir)},
		{name: "Catalog", path: options.CatalogRoot, isDir: true},
	}
	for _, check := range checks {
		info, err := os.Stat(check.path)
		if err != nil {
			return fmt.Errorf("%s不可用: %w", check.name, err)
		}
		if check.isDir && !info.IsDir() {
			return fmt.Errorf("%s不是目录: %s", check.name, check.path)
		}
		if !check.isDir && !info.Mode().IsRegular() {
			return fmt.Errorf("%s不是普通文件: %s", check.name, check.path)
		}
	}
	if _, err := os.Stat(options.InboundConfig); err != nil {
		return fmt.Errorf("入站配置不可用: %w", err)
	}
	return ensureLifecycleStateDir(options)
}

func ensureLifecycleStateDir(options Options) error {
	if err := os.MkdirAll(filepath.Dir(options.StateFile), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(options.StateFile), 0o700); err != nil {
		return err
	}
	return os.MkdirAll(options.LogDir, 0o700)
}

func newSingBoxCommand(options Options, prepared PrepareResult) (*exec.Cmd, *os.File, error) {
	logPath, err := LogFile(options, "core")
	if err != nil {
		return nil, nil, err
	}
	logFile, err := logfile.OpenForProcess(logPath)
	if err != nil {
		return nil, nil, err
	}
	command := exec.Command(options.SingBoxPath, "run", "--disable-color", "-c", prepared.Config)
	command.Dir = options.SingBoxDir
	command.Stdout = logFile
	command.Stderr = logFile
	detachServiceCommand(command)
	return command, logFile, nil
}

func checkPreparedOptions(ctx context.Context, options Options) error {
	prepared, err := Prepare(ctx, options)
	if err != nil {
		return err
	}
	return checkPreparedConfiguration(ctx, options, prepared)
}

func checkPreparedConfiguration(ctx context.Context, options Options, prepared PrepareResult) error {
	command := exec.CommandContext(ctx, options.SingBoxPath, "check", "--disable-color", "-c", prepared.Config)
	command.Dir = options.SingBoxDir
	return runCoreCheck(ctx, command, "sing-box 配置检查失败")
}

func runCoreCheck(ctx context.Context, command *exec.Cmd, message string) error {
	var output configCheckOutput
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		message += ": "
		if cause := ctx.Err(); cause != nil {
			return &lifecycleFailure{"service.config_check_cancelled", message + cause.Error(), errors.Join(cause, err)}
		}
		reason := coreFailureLine(output.buffer.Bytes())
		if reason == "" {
			reason = logfile.RedactMessage(err.Error())
		}
		return &lifecycleFailure{"service.config_invalid", message + reason, err}
	}
	return nil
}

func serviceStartedAtMillis(ctx context.Context, options Options) (int64, error) {
	client, err := serviceapi.New(options.ServiceAddress, options.ServiceSecret)
	if err != nil {
		return 0, err
	}
	defer client.Close()
	return clientStartedAtMillis(ctx, client)
}

func clientStartedAtMillis(ctx context.Context, client *serviceapi.Client) (int64, error) {
	requestContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	startedAt, err := client.Ready(requestContext)
	if err != nil {
		return 0, err
	}
	if startedAt.UnixMilli <= 0 {
		return 0, errors.New("Service API 返回的启动时间无效")
	}
	return startedAt.UnixMilli, nil
}

func waitForServiceReady(ctx context.Context, options Options, pid int, timeout time.Duration, previousStartedAtMillis int64) (int64, error) {
	probe, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, clientErr := serviceapi.New(options.ServiceAddress, options.ServiceSecret)
	if client != nil {
		defer client.Close()
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var lastError error
	for {
		if !serviceProcessAlive(pid) {
			return 0, &lifecycleFailure{"service.core_exit", "sing-box 进程在就绪前退出", lastError}
		}
		startedAt, err := int64(0), clientErr
		if err == nil {
			startedAt, err = clientStartedAtMillis(probe, client)
		}
		if err == nil {
			if previousStartedAtMillis == 0 || startedAt != previousStartedAtMillis {
				return startedAt, nil
			}
			lastError = errUnchangedCore
		} else if lastError == nil || probe.Err() == nil {
			lastError = err
		}
		select {
		case <-probe.Done():
			if err := ctx.Err(); err != nil {
				return 0, readyFailure(err)
			}
			if !serviceProcessAlive(pid) {
				return 0, &lifecycleFailure{"service.core_exit", "sing-box 进程在就绪前退出", lastError}
			}
			failure := readyFailure(lastError)
			failure.message = "等待内核就绪超时，最后一次探测：" + failure.message
			return 0, failure
		case <-ticker.C:
		}
	}
}

func terminateService(options Options, pid int) error {
	if pid <= 0 || !terminateProcessAlive(pid) {
		return nil
	}
	if err := terminateSignalStop(pid); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	}
	deadline := time.NewTimer(serviceStopTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for terminateProcessAlive(pid) {
		select {
		case <-deadline.C:
			logService(options, "WARN", "service.stop", "forced", "sing-box 未在限定时间内退出，改用 SIGKILL")
			if err := terminateSignalKill(pid); err != nil {
				if errors.Is(err, os.ErrProcessDone) {
					return nil
				}
				return err
			}
			return errors.Join(ErrForcedTermination, waitServiceExit(pid, time.Second))
		case <-ticker.C:
		}
	}
	return nil
}

func waitServiceExit(pid int, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for terminateProcessAlive(pid) {
		select {
		case <-deadline.C:
			return fmt.Errorf("sing-box 未在限定时间内退出: %d", pid)
		case <-ticker.C:
		}
	}
	return nil
}

func failServiceStart(options Options, pid int, startedAt int64, code, message string, cause error) error {
	if failure, ok := errors.AsType[*lifecycleFailure](cause); ok {
		code = failure.code
	}
	if message != "" {
		message += ": "
	}
	message = logfile.RedactMessage(message + cause.Error())
	var stopErr error
	if pid > 0 {
		stopErr = terminateServiceForStart(options, pid)
	}
	runtimeCleanupErr := cleanupRuntimeFiles(options)
	stateErr := writeServiceState(options.StateFile, "failed", int64(pid), startedAt, 0, message)
	var convergeErr error
	if stateErr != nil {
		if err := os.Remove(options.StateFile); err != nil && !os.IsNotExist(err) {
			convergeErr = fmt.Errorf("清理未收敛的服务状态失败: %w", err)
		}
	}
	logEventWithCode(options, "ERROR", "service", "service.start", "failed", code, "%s", message)
	if cleanupErr := errors.Join(stopErr, runtimeCleanupErr, stateErr, convergeErr); cleanupErr != nil {
		logEventWithCode(options, "WARN", "service", "service.start", "failed", "service.cleanup_failed", "启动失败后清理未完成: %v", cleanupErr)
	}
	return errors.Join(&lifecycleFailure{code, message, cause}, stopErr, stateErr, convergeErr)
}

func failServiceStateWrite(options Options, pid int, startedAt int64, state string, cause error) error {
	return failServiceStart(options, pid, startedAt, "service.state_write", fmt.Sprintf("写入 sing-box %s 状态失败", state), cause)
}

func restoreReloadState(options Options, pid int, startedAt int64, code string, cause error) error {
	if failure, ok := errors.AsType[*lifecycleFailure](cause); ok {
		code = failure.code
	}
	message := logfile.RedactMessage(cause.Error())
	stateErr := writeServiceState(options.StateFile, "failed", int64(pid), startedAt, 0, message)
	return errors.Join(&lifecycleFailure{code, "原位重载未完成: " + message, cause}, stateErr)
}

func cleanupRuntimeFiles(options Options) error {
	err := os.Remove(paths.RuntimeConfig(options.RuntimeDir))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
