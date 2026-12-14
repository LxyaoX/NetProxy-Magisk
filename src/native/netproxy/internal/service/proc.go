package service

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// CPUUsage 采集进程与系统 CPU 计数，供普通快照和共享事件流使用。
func CPUUsage(pid int) (uint64, uint64, int) {
	system, count := systemCPUTicks()
	var process uint64
	if pid > 0 {
		process = processCPUTicks(pid)
	}
	return process, system, count
}

// FindProcess 返回与指定可执行文件匹配的存活进程；statePID 可避免 /proc 扫描。
func FindProcess(executable string, statePID int) int {
	selfPID := os.Getpid()
	if statePID > 0 && statePID != selfPID && ProcessAlive(statePID) && (executable == "" || processMatches(statePID, executable)) {
		return statePID
	}
	if executable == "" {
		return 0
	}
	names, err := readProcNames()
	if err != nil {
		return 0
	}
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 || pid == selfPID {
			continue
		}
		if processMatches(pid, executable) && ProcessAlive(pid) {
			return pid
		}
	}
	return 0
}

// ProcessRunning 判断指定可执行文件是否正在运行。
func ProcessRunning(executable string) bool {
	return FindProcess(executable, 0) > 0
}

// ProcessMatches 判断指定 PID 是否存活且对应目标可执行文件（不扫描 /proc）。
func ProcessMatches(pid int, executable string) bool {
	return pid > 0 && pid != os.Getpid() && executable != "" && ProcessAlive(pid) && processMatches(pid, executable)
}

// ProcessAlive 判断指定 PID 对应进程是否仍存活，过滤已退出但尚未回收的僵尸/死亡态。
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	content, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	return parseProcessStatAlive(string(content))
}

func parseProcessStatAlive(content string) bool {
	_, fields, found := strings.CutLast(content, ")")
	if !found {
		return false
	}
	fields = strings.TrimLeft(fields, " \t")
	return len(fields) > 0 && fields[0] != 'Z' && fields[0] != 'X'
}

func readProcNames() ([]string, error) {
	dir, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.Readdirnames(-1)
}

func processMatches(pid int, executable string) bool {
	if pid <= 0 || pid == os.Getpid() || executable == "" {
		return false
	}
	procPath := filepath.Join("/proc", strconv.Itoa(pid))
	if target, err := os.Readlink(filepath.Join(procPath, "exe")); err == nil {
		return executableMatches(target, executable)
	}
	content, err := os.ReadFile(filepath.Join(procPath, "cmdline"))
	if err != nil {
		return false
	}
	command, _, _ := strings.Cut(string(content), "\x00")
	return executableMatches(command, executable)
}

func executableMatches(candidate, target string) bool {
	candidate = strings.TrimSuffix(candidate, " (deleted)")
	candidate = filepath.Clean(candidate)
	target = filepath.Clean(target)
	if candidate == "." || target == "." || candidate == "" || target == "" {
		return false
	}
	return candidate == target
}

func processCPUTicks(pid int) uint64 {
	content, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	return parseProcessCPUTicks(content)
}

func parseProcessCPUTicks(content []byte) uint64 {
	pos := bytes.LastIndexByte(content, ')')
	if pos < 0 {
		return 0
	}
	fields := content[pos+1:]
	var user, system uint64
	index := 0
	for i := 0; i < len(fields); {
		for i < len(fields) && (fields[i] == ' ' || fields[i] == '\t' || fields[i] == '\n' || fields[i] == '\r') {
			i++
		}
		start := i
		for i < len(fields) && fields[i] != ' ' && fields[i] != '\t' && fields[i] != '\n' && fields[i] != '\r' {
			i++
		}
		if start == i {
			break
		}
		if index == 11 {
			user, _ = parseUintBytes(fields[start:i])
		} else if index == 12 {
			system, _ = parseUintBytes(fields[start:i])
			return user + system
		}
		index++
	}
	return 0
}

func systemCPUTicks() (uint64, int) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 1
	}
	defer file.Close()
	return parseSystemCPUTicks(file)
}

func parseSystemCPUTicks(reader io.Reader) (uint64, int) {
	var total uint64
	cpuCount := 0
	var buf [4096]byte
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(buf[:0], bufio.MaxScanTokenSize)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) < 3 || line[0] != 'c' || line[1] != 'p' || line[2] != 'u' {
			// /proc/stat 的 cpu 与 cpuN 固定位于顶部，遇到 intr 等长行即可提前结束扫描。
			break
		}
		key, rest, _ := bytes.Cut(line, []byte{' '})
		if len(key) == 3 {
			for i := 0; i < len(rest); {
				for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
					i++
				}
				start := i
				for i < len(rest) && rest[i] != ' ' && rest[i] != '\t' {
					i++
				}
				if start < i {
					if part, ok := parseUintBytes(rest[start:i]); ok {
						total += part
					}
				}
			}
			continue
		}
		if _, ok := parseUintBytes(key[3:]); ok {
			cpuCount++
		}
	}
	if cpuCount == 0 {
		cpuCount = 1
	}
	return total, cpuCount
}

func parseUintBytes(raw []byte) (uint64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var value uint64
	for _, b := range raw {
		if b < '0' || b > '9' {
			return 0, false
		}
		digit := uint64(b - '0')
		if value > (^uint64(0)-digit)/10 {
			return 0, false
		}
		value = value*10 + digit
	}
	return value, true
}
