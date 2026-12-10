package module

import (
	"errors"
	"fmt"
	"os"
)

const (
	singBoxRootCgroupProcs = "/sys/fs/cgroup/cgroup.procs"
	// 与系统关键常驻服务同级，防止 Android lmkd 在内存紧张时查杀代理核心导致全机断网。
	singBoxOOMScoreAdj = -900
)

// ensureSingBoxRootCgroup 将 sing-box 放入 cgroup v2 根组，避免被应用组的冻结策略挂起。
func ensureSingBoxRootCgroup(pid int) error {
	return moveProcessToRootCgroup(pid, singBoxRootCgroupProcs)
}

func moveProcessToRootCgroup(pid int, procsPath string) error {
	if pid <= 0 {
		return fmt.Errorf("无效的 sing-box PID: %d", pid)
	}
	file, err := os.OpenFile(procsPath, os.O_WRONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("打开 root cgroup 控制文件失败: %w", err)
	}
	defer file.Close()
	if _, err := fmt.Fprintf(file, "%d\n", pid); err != nil {
		return fmt.Errorf("写入 root cgroup 失败: %w", err)
	}
	return nil
}

// ensureSingBoxOOMScoreAdj 尽量下调 sing-box 的 oom_score_adj，降低被 lmkd 误杀风险。
func ensureSingBoxOOMScoreAdj(pid int) error {
	return writeProcessOOMScoreAdj(pid, fmt.Sprintf("/proc/%d/oom_score_adj", pid), singBoxOOMScoreAdj)
}

func writeProcessOOMScoreAdj(pid int, path string, score int) error {
	if pid <= 0 {
		return fmt.Errorf("无效的 sing-box PID: %d", pid)
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("打开 oom_score_adj 失败: %w", err)
	}
	defer file.Close()
	// 非特权环境下打开自身或子进程节点可能成功，但在写入负值时才返回 EACCES/EPERM。
	if _, err := fmt.Fprintf(file, "%d\n", score); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil
		}
		return fmt.Errorf("写入 oom_score_adj 失败: %w", err)
	}
	return nil
}
