package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// CPUUsage 采集进程与系统 CPU 计数，供普通快照和共享事件流使用。
func CPUUsage(pid int) (uint64, uint64, int) {
	system, count := systemCPUTicks()
	var process uint64
	if pid > 0 {
		process = processCPUTicks(pid)
	}
	return process, system, count
}

// ReadNodes 读取 Catalog 节点组，不依赖 sing-box 是否运行。
func ReadNodes(ctx context.Context, options Options, groupID string) ([]catalog.GroupSnapshot, error) {
	options = normalizeOptions(options)
	if strings.TrimSpace(options.CatalogRoot) == "" {
		return nil, errors.New("Catalog 根目录不能为空")
	}
	if strings.TrimSpace(groupID) != "" {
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
	client, requestContext, cancel, err := newClient(ctx, options)
	if err != nil {
		return err
	}
	defer cancel()
	defer client.Close()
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
}

// CloseAllConnections 关闭核心当前维护的全部连接。
func CloseAllConnections(ctx context.Context, options Options) error {
	client, requestContext, cancel, err := newClient(ctx, options)
	if err != nil {
		return err
	}
	defer cancel()
	defer client.Close()
	return client.CloseAllConnections(requestContext)
}

// Delay 通过 Service API 发起异步测速，并返回当前可用的延迟快照。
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

func newClient(ctx context.Context, options Options) (*serviceapi.Client, context.Context, context.CancelFunc, error) {
	options = normalizeOptions(options)
	client, err := serviceapi.New(options.ServiceAddress, options.ServiceSecret)
	if err != nil {
		return nil, nil, nil, err
	}
	requestContext, cancel := context.WithTimeout(ctx, options.RequestTimeout)
	return client, requestContext, cancel, nil
}

func readRuntimeMode(ctx context.Context, options Options) (string, error) {
	options.RequestTimeout = 500 * time.Millisecond
	client, requestContext, cancel, err := newClient(ctx, options)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer client.Close()
	mode, err := client.Mode(requestContext)
	if err != nil {
		return "", err
	}
	if mode.Current == "" {
		return "", errors.New("核心未返回当前模式")
	}
	return mode.Current, nil
}

func mergeRuntimeStatus(ctx context.Context, options Options, status *Status, state RecordedState) {
	status.OutboundMode = unknownOutboundMode
	client, requestContext, cancel, err := newClient(ctx, options)
	if err != nil {
		return
	}
	defer cancel()
	defer client.Close()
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
		return
	}
	status.MemoryBytes = apiStatus.Memory
	status.ConnectionsIn = apiStatus.ConnectionsIn
	status.ConnectionsOut = apiStatus.ConnectionsOut
	status.UploadTotal = apiStatus.UplinkTotal
	status.DownloadTotal = apiStatus.DownlinkTotal

}

func readWorkerStatus(ctx context.Context, options Options) (worker.Status, error) {
	workerOptions := worker.NewOptions(options.CatalogRoot)
	workerOptions.ProgressDir = options.ProgressDir
	workerOptions.PIDFile = options.WorkerPIDFile
	workerOptions.ModuleConfig = options.ModuleConfig
	return worker.ReadStatus(ctx, workerOptions)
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
	if candidate == target {
		return true
	}
	return false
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
