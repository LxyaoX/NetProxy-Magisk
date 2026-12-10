package module

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveProcessToRootCgroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cgroup.procs")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := moveProcessToRootCgroup(1234, path); err != nil {
		t.Fatalf("移动进程到 root cgroup 失败: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "1234\n" {
		t.Fatalf("root cgroup 收到的 PID 不正确: %q", content)
	}
}

func TestMoveProcessToRootCgroupSkipsUnavailableCgroupV2(t *testing.T) {
	if err := moveProcessToRootCgroup(1234, filepath.Join(t.TempDir(), "missing", "cgroup.procs")); err != nil {
		t.Fatalf("不存在 cgroup v2 控制文件时不应阻止启动: %v", err)
	}
}

func TestWriteProcessOOMScoreAdj(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oom_score_adj")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := writeProcessOOMScoreAdj(1234, path, singBoxOOMScoreAdj); err != nil {
		t.Fatalf("写入 oom_score_adj 失败: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "-900\n" {
		t.Fatalf("oom_score_adj 写入值不正确: %q", content)
	}
}

func TestWriteProcessOOMScoreAdjSkipsUnavailablePath(t *testing.T) {
	if err := writeProcessOOMScoreAdj(1234, filepath.Join(t.TempDir(), "missing", "oom_score_adj"), singBoxOOMScoreAdj); err != nil {
		t.Fatalf("缺少 oom_score_adj 节点时不应报错: %v", err)
	}
	if err := writeProcessOOMScoreAdj(0, filepath.Join(t.TempDir(), "oom_score_adj"), singBoxOOMScoreAdj); err == nil {
		t.Fatal("无效 PID 应当返回错误")
	}
}
