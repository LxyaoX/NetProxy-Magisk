//go:build !windows

package worker

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func detachCommand(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func isProcessRunningPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	content, err := os.ReadFile("/proc/" + itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	_, fields, found := strings.CutLast(string(content), ")")
	if !found {
		return false
	}
	state := strings.Fields(fields)
	return len(state) > 0 && state[0] != "Z" && state[0] != "X"
}

func isWorkerProcessPID(pid int) bool {
	if !isProcessRunningPID(pid) {
		return false
	}
	content, err := os.ReadFile("/proc/" + itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	arguments := strings.Split(string(content), "\x00")
	for index, argument := range arguments {
		if argument == "worker" && index+1 < len(arguments) && arguments[index+1] == "run" {
			return true
		}
	}
	return false
}

func isProcessRunning(binary string) bool {
	if binary == "" {
		return false
	}
	dir, err := os.Open("/proc")
	if err != nil {
		return false
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return false
	}
	for _, name := range names {
		if !allDigits(name) {
			continue
		}
		content, err := os.ReadFile("/proc/" + name + "/cmdline")
		if err != nil {
			continue
		}
		argv0, _, _ := bytes.Cut(content, []byte{0})
		if len(argv0) > 0 && string(argv0) == binary {
			pid, err := strconv.Atoi(name)
			if err == nil && isProcessRunningPID(pid) {
				return true
			}
		}
	}
	return false
}

func terminateProcess(pid int) error {
	err := syscall.Kill(pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func waitProcessStop(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !isProcessRunningPID(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !isProcessRunningPID(pid)
}

func allDigits(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool { return r < '0' || r > '9' }) == -1
}

func itoa(value int) string {
	return strconv.Itoa(value)
}
