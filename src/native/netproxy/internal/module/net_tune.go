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

	// 8 MiB 上限可避免 Hysteria2 / TUIC / QUIC 在高带宽下因 UDP Socket 缓冲溢出丢包。
	minSocketBufferMax     int64 = 8 << 20
	minSocketBufferDefault int64 = 1 << 20
)

var (
	preferredQdiscs             = []string{"cake", "fq", "fq_codel"}
	preferredCongestionControls = []string{"bbr3", "bbr"}
)

// ensureKernelNetworkTuning 在 Android root 环境下尽力启用设备内核自带的
// CAKE/fq 队列调度、BBR(v3) 拥塞控制与更大的 Socket 缓冲区，不失败、不降级已有更优配置。
func ensureKernelNetworkTuning() []string {
	if runtime.GOOS != "android" || os.Geteuid() != 0 {
		return nil
	}
	return tuneKernelNetwork(kernelSysctlRoot)
}

func tuneKernelNetwork(sysRoot string) []string {
	var applied []string

	if qdisc := selectPreferredQdisc(sysRoot); qdisc != "" {
		applied = append(applied, "qdisc="+qdisc)
	}
	if cc := selectPreferredCongestionControl(sysRoot); cc != "" {
		applied = append(applied, "cc="+cc)
	}
	for _, spec := range []struct {
		label string
		rel   string
		floor int64
	}{
		{label: "rmem_max", rel: "net/core/rmem_max", floor: minSocketBufferMax},
		{label: "wmem_max", rel: "net/core/wmem_max", floor: minSocketBufferMax},
		{label: "rmem_default", rel: "net/core/rmem_default", floor: minSocketBufferDefault},
		{label: "wmem_default", rel: "net/core/wmem_default", floor: minSocketBufferDefault},
	} {
		if raiseSysctlFloor(sysRoot, spec.rel, spec.floor) {
			applied = append(applied, fmt.Sprintf("%s=%d", spec.label, spec.floor))
		}
	}
	if current, ok := readSysctl(sysRoot, "net/ipv4/tcp_mtu_probing"); ok && current == "0" {
		if writeSysctl(sysRoot, "net/ipv4/tcp_mtu_probing", "1") {
			applied = append(applied, "mtu_probing=1")
		}
	}
	return applied
}

func selectPreferredQdisc(sysRoot string) string {
	current, ok := readSysctl(sysRoot, "net/core/default_qdisc")
	if !ok {
		return ""
	}
	currentRank := slices.Index(preferredQdiscs, current)
	for rank, candidate := range preferredQdiscs {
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

func selectPreferredCongestionControl(sysRoot string) string {
	rawAvailable, ok := readSysctl(sysRoot, "net/ipv4/tcp_available_congestion_control")
	if !ok {
		return ""
	}
	available := strings.Fields(rawAvailable)
	current, _ := readSysctl(sysRoot, "net/ipv4/tcp_congestion_control")
	for _, candidate := range preferredCongestionControls {
		if !slices.Contains(available, candidate) {
			continue
		}
		if current == candidate {
			return ""
		}
		if writeSysctl(sysRoot, "net/ipv4/tcp_congestion_control", candidate) {
			if actual, ok := readSysctl(sysRoot, "net/ipv4/tcp_congestion_control"); ok && actual == candidate {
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
