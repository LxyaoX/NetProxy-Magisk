package module

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const (
	kernelSysctlRoot = "/proc/sys"

	// 8 MiB 上限可避免 Hysteria2 / TUIC / QUIC 在高带宽下因 UDP Socket 缓冲溢出丢包，
	// 同时为高 BDP（高带宽高延迟）TCP 代理连接释放足够的自动调优窗口。
	// 不修改 rmem_default / wmem_default，避免放大 Android 整机非 TCP Socket 的默认内存占用。
	minSocketBufferMax int64 = 8 << 20
)

var (
	preferredQdiscsWithBBR      = []string{"cake", "fq", "fq_codel"}
	preferredQdiscsWithoutBBR   = []string{"cake", "fq_codel"}
	preferredCongestionControls = []string{"bbr3", "bbr"}
)

// ensureKernelNetworkTuning 在 Android root 环境下尽力启用设备内核自带的
// CAKE/fq 队列调度、BBR(v3) 拥塞控制、TCP/UDP 缓冲区上限与路径探测参数，不失败、不降级已有更优配置。
func ensureKernelNetworkTuning() []string {
	if runtime.GOOS != "android" || os.Geteuid() != 0 {
		return nil
	}
	return tuneKernelNetwork(kernelSysctlRoot)
}

func tuneKernelNetwork(sysRoot string) []string {
	var applied []string

	// 先读取可用拥塞控制，决定 qdisc 优先级（仅在 BBR 可用时才将 fq 排在 fq_codel 之前），
	// 并先配置 default_qdisc 再切换 tcp_congestion_control，保证 BBR Pacing 就绪。
	targetCC := preferredAvailableCC(sysRoot)
	qdiscOrder := preferredQdiscsWithoutBBR
	if targetCC != "" {
		qdiscOrder = preferredQdiscsWithBBR
	}
	if qdisc := selectPreferredQdisc(sysRoot, qdiscOrder); qdisc != "" {
		applied = append(applied, "qdisc="+qdisc)
	}

	bbrActive := false
	if targetCC != "" {
		currentCC, _ := readSysctl(sysRoot, "net/ipv4/tcp_congestion_control")
		if currentCC == targetCC {
			bbrActive = true
		} else if writeSysctl(sysRoot, "net/ipv4/tcp_congestion_control", targetCC) {
			if actual, ok := readSysctl(sysRoot, "net/ipv4/tcp_congestion_control"); ok && actual == targetCC {
				applied = append(applied, "cc="+targetCC)
				bbrActive = true
			}
		} else if slices.Contains(preferredCongestionControls, currentCC) {
			bbrActive = true
		}
	}

	for _, spec := range []struct {
		label string
		rel   string
		floor int64
	}{
		{label: "rmem_max", rel: "net/core/rmem_max", floor: minSocketBufferMax},
		{label: "wmem_max", rel: "net/core/wmem_max", floor: minSocketBufferMax},
	} {
		if raiseSysctlFloor(sysRoot, spec.rel, spec.floor) {
			applied = append(applied, fmt.Sprintf("%s=%d", spec.label, spec.floor))
		}
	}

	for _, spec := range []struct {
		label string
		rel   string
		floor int64
	}{
		{label: "tcp_rmem_max", rel: "net/ipv4/tcp_rmem", floor: minSocketBufferMax},
		{label: "tcp_wmem_max", rel: "net/ipv4/tcp_wmem", floor: minSocketBufferMax},
	} {
		if raiseSysctlTupleMax(sysRoot, spec.rel, spec.floor) {
			applied = append(applied, fmt.Sprintf("%s=%d", spec.label, spec.floor))
		}
	}

	if current, ok := readSysctl(sysRoot, "net/ipv4/tcp_mtu_probing"); ok && current == "0" {
		if writeSysctl(sysRoot, "net/ipv4/tcp_mtu_probing", "1") {
			applied = append(applied, "mtu_probing=1")
		}
	}
	// 仅在 BBR(v3) 生效时关闭空闲慢启动，避免无 Pacing 的 CUBIC 弱网连接在空闲后突发丢包。
	if bbrActive {
		if current, ok := readSysctl(sysRoot, "net/ipv4/tcp_slow_start_after_idle"); ok && current == "1" {
			if writeSysctl(sysRoot, "net/ipv4/tcp_slow_start_after_idle", "0") {
				applied = append(applied, "slow_start_after_idle=0")
			}
		}
	}
	return applied
}

func preferredAvailableCC(sysRoot string) string {
	rawAvailable, ok := readSysctl(sysRoot, "net/ipv4/tcp_available_congestion_control")
	if !ok {
		return ""
	}
	available := strings.Fields(rawAvailable)
	for _, candidate := range preferredCongestionControls {
		if slices.Contains(available, candidate) {
			return candidate
		}
	}
	return ""
}

func selectPreferredQdisc(sysRoot string, order []string) string {
	current, ok := readSysctl(sysRoot, "net/core/default_qdisc")
	if !ok {
		return ""
	}
	currentRank := slices.Index(order, current)
	for rank, candidate := range order {
		if currentRank >= 0 && rank >= currentRank {
			// 已处于同等或更优队列调度器（例如已启用 cake），不再降级或重复写入。
			return ""
		}
		if writeSysctl(sysRoot, "net/core/default_qdisc", candidate) {
			if actual, ok := readSysctl(sysRoot, "net/core/default_qdisc"); ok && actual == candidate {
				return candidate
			}
		}
	}
	return ""
}

func raiseSysctlFloor(sysRoot, rel string, floor int64) bool {
	raw, ok := readSysctl(sysRoot, rel)
	if !ok {
		return false
	}
	current, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || current >= floor {
		return false
	}
	return writeSysctl(sysRoot, rel, strconv.FormatInt(floor, 10))
}

func raiseSysctlTupleMax(sysRoot, rel string, floor int64) bool {
	raw, ok := readSysctl(sysRoot, rel)
	if !ok {
		return false
	}
	fields := strings.Fields(raw)
	if len(fields) != 3 {
		return false
	}
	minVal, err1 := strconv.ParseInt(fields[0], 10, 64)
	defVal, err2 := strconv.ParseInt(fields[1], 10, 64)
	maxVal, err3 := strconv.ParseInt(fields[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || minVal <= 0 || defVal < minVal || maxVal < defVal || maxVal >= floor {
		return false
	}
	updated := fmt.Sprintf("%d %d %d", minVal, defVal, floor)
	return writeSysctl(sysRoot, rel, updated)
}

func readSysctl(sysRoot, rel string) (string, bool) {
	content, err := os.ReadFile(filepath.Join(sysRoot, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(content)), true
}

func writeSysctl(sysRoot, rel, value string) bool {
	path := filepath.Join(sysRoot, filepath.FromSlash(rel))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return false
	}
	_, writeErr := file.WriteString(value + "\n")
	closeErr := file.Close()
	return writeErr == nil && closeErr == nil
}
