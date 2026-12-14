package module

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFakeSysctl(t *testing.T, root, rel, value string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(value+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestTuneKernelNetworkAppliesCAKEBBRAndBuffers(t *testing.T) {
	root := t.TempDir()
	writeFakeSysctl(t, root, "net/core/default_qdisc", "pfifo_fast")
	writeFakeSysctl(t, root, "net/ipv4/tcp_available_congestion_control", "cubic reno bbr")
	writeFakeSysctl(t, root, "net/ipv4/tcp_congestion_control", "cubic")
	writeFakeSysctl(t, root, "net/core/rmem_max", "212992")
	writeFakeSysctl(t, root, "net/core/wmem_max", "212992")
	writeFakeSysctl(t, root, "net/core/rmem_default", "212992") // 不应修改全局默认缓冲
	writeFakeSysctl(t, root, "net/core/wmem_default", "212992") // 不应修改全局默认缓冲
	writeFakeSysctl(t, root, "net/ipv4/tcp_rmem", "4096 131072 6291456")
	writeFakeSysctl(t, root, "net/ipv4/tcp_wmem", "4096 16384 16777216") // 已高于目标值，不应被降级
	writeFakeSysctl(t, root, "net/ipv4/tcp_mtu_probing", "0")
	writeFakeSysctl(t, root, "net/ipv4/tcp_slow_start_after_idle", "1")

	applied := tuneKernelNetwork(root)
	want := []string{
		"qdisc=cake",
		"cc=bbr",
		"rmem_max=8388608",
		"wmem_max=8388608",
		"tcp_rmem_max=8388608",
		"mtu_probing=1",
		"slow_start_after_idle=0",
	}
	if !slices.Equal(applied, want) {
		t.Fatalf("applied = %v, want %v", applied, want)
	}
	if got, _ := readSysctl(root, "net/core/rmem_default"); got != "212992" {
		t.Fatalf("rmem_default should remain untouched, got %q", got)
	}
	if got, _ := readSysctl(root, "net/core/wmem_default"); got != "212992" {
		t.Fatalf("wmem_default should remain untouched, got %q", got)
	}
	if got, _ := readSysctl(root, "net/ipv4/tcp_rmem"); got != "4096 131072 8388608" {
		t.Fatalf("tcp_rmem = %q, want %q", got, "4096 131072 8388608")
	}
	if got, _ := readSysctl(root, "net/ipv4/tcp_wmem"); got != "4096 16384 16777216" {
		t.Fatalf("tcp_wmem was unexpectedly lowered to %q", got)
	}

	// 二次执行应为幂等空操作，不重复写入。
	if second := tuneKernelNetwork(root); len(second) != 0 {
		t.Fatalf("expected idempotent second run, got %v", second)
	}
}

func TestTuneKernelNetworkPrefersBBR3AndPreservesCAKE(t *testing.T) {
	root := t.TempDir()
	writeFakeSysctl(t, root, "net/core/default_qdisc", "cake")
	writeFakeSysctl(t, root, "net/ipv4/tcp_available_congestion_control", "cubic bbr bbr3")
	writeFakeSysctl(t, root, "net/ipv4/tcp_congestion_control", "bbr")
	writeFakeSysctl(t, root, "net/ipv4/tcp_slow_start_after_idle", "1")

	applied := tuneKernelNetwork(root)
	want := []string{"cc=bbr3", "slow_start_after_idle=0"}
	if !slices.Equal(applied, want) {
		t.Fatalf("applied = %v, want %v", applied, want)
	}
}

func TestTuneKernelNetworkWithoutBBRKeepsSafeDefaults(t *testing.T) {
	// 无 BBR 时不应把 fq_codel 替换成缺少 AQM 的 fq，也不应关闭 tcp_slow_start_after_idle。
	if got := selectPreferredQdisc(t.TempDir(), preferredQdiscsWithoutBBR); got != "" {
		t.Fatalf("missing default_qdisc should return empty, got %q", got)
	}
	if slices.Contains(preferredQdiscsWithoutBBR, "fq") {
		t.Fatalf("preferredQdiscsWithoutBBR should not contain fq: %v", preferredQdiscsWithoutBBR)
	}
	root := t.TempDir()
	writeFakeSysctl(t, root, "net/ipv4/tcp_available_congestion_control", "cubic reno")
	writeFakeSysctl(t, root, "net/ipv4/tcp_congestion_control", "cubic")
	writeFakeSysctl(t, root, "net/ipv4/tcp_rmem", "malformed value")
	writeFakeSysctl(t, root, "net/ipv4/tcp_slow_start_after_idle", "1")

	if applied := tuneKernelNetwork(root); len(applied) != 0 {
		t.Fatalf("expected no changes when bbr unavailable, got %v", applied)
	}
	if got, _ := readSysctl(root, "net/ipv4/tcp_slow_start_after_idle"); got != "1" {
		t.Fatalf("tcp_slow_start_after_idle should remain 1 without BBR, got %q", got)
	}
}
