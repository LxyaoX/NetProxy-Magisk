package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/atomicfile"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/processlock"
)

var (
	workerProcessRunning = isProcessRunning
	workerProcessPID     = isWorkerProcessPID
)

// Status 描述 Worker 的进程和下一次任务。
type Status struct {
	State   string `json:"state"`
	PID     int    `json:"pid,omitzero"`
	Nearest int64  `json:"nearest"`
}

func acquirePID(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	guardCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guard, err := processlock.Acquire(guardCtx, path+".acquire.lock")
	if err != nil {
		return fmt.Errorf("获取 Worker 启动锁失败: %w", err)
	}
	defer func() { _ = guard.Release() }()
	// 先在临时目录写入 pid，再原子重命名为 lock 目录，消除 Mkdir 与 WriteFile 之间的 TOCTOU 窗口。
	staging, err := os.MkdirTemp(dir, ".worker-lock-")
	if err != nil {
		return err
	}
	staged := true
	defer func() {
		if staged {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := os.WriteFile(filepath.Join(staging, "pid"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return err
	}
	lock := path + ".lock"
	if err := os.Rename(staging, lock); err != nil {
		owner := readPID(filepath.Join(lock, "pid"))
		if owner > 0 && workerProcessPID(owner) {
			return errors.New("后台 Worker 已在运行")
		}
		_ = os.RemoveAll(lock)
		if err = os.Rename(staging, lock); err != nil {
			return err
		}
	}
	staged = false
	if pid := readPID(path); pid > 0 && pid != os.Getpid() && workerProcessPID(pid) {
		_ = os.RemoveAll(lock)
		return fmt.Errorf("后台 Worker 已在运行: %d", pid)
	}
	if err := atomicfile.Write(path, []byte(fmt.Sprintf("%d\n", os.Getpid())), ".worker.pid.*", 0o600); err != nil {
		_ = os.RemoveAll(lock)
		return err
	}
	return nil
}

func releasePID(path string) {
	guardCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if guard, err := processlock.Acquire(guardCtx, path+".acquire.lock"); err == nil {
		defer func() { _ = guard.Release() }()
	}
	if readPID(path) == os.Getpid() && readPID(filepath.Join(path+".lock", "pid")) == os.Getpid() {
		_ = os.Remove(path)
		_ = os.RemoveAll(path + ".lock")
	}
}

func readPID(path string) int {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var pid int
	_, _ = fmt.Sscanf(string(content), "%d", &pid)
	return pid
}

// ReadStatus 返回 Worker 当前状态，不会启动 Worker。
func ReadStatus(ctx context.Context, options Options) (Status, error) {
	if err := validateOptions(options); err != nil {
		return Status{}, err
	}
	pid := readPID(options.PIDFile)
	if pid <= 0 || !workerProcessPID(pid) {
		return Status{State: "stopped"}, nil
	}
	nearest, err := NextUpdate(ctx, options.Root, options.Now())
	if err != nil {
		return Status{}, err
	}
	return Status{State: "running", PID: pid, Nearest: nearest}, nil
}
