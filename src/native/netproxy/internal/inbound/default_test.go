package inbound

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 安装包模板与内置出厂配置必须逐字节一致，否则热更新后重建的配置会与安装默认值漂移。
func TestDefaultContentMatchesInstallerTemplate(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "module", "config", "inbound", "inbound.json"))
	if err != nil {
		t.Skip("安装包模板不在仓库布局中:", err)
	}
	if !bytes.Equal(template, defaultContent) {
		t.Fatal("internal/inbound/default.json 与 src/module/config/inbound/inbound.json 不一致")
	}
}

func TestEnsureInitializedRestoresClearedConfig(t *testing.T) {
	for _, cleared := range []string{"", " \n\t", "null"} {
		path := filepath.Join(t.TempDir(), "inbound", "inbound.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(cleared), 0o600); err != nil {
			t.Fatal(err)
		}
		config, err := Load(path)
		if err != nil {
			t.Fatalf("清空内容 %q 应恢复出厂配置: %v", cleared, err)
		}
		if config.Backend != "ebpf" {
			t.Fatalf("恢复后的后端应为 ebpf，实际 %q", config.Backend)
		}
		restored, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(restored, defaultContent) {
			t.Fatal("恢复内容应等于内置出厂配置")
		}
		matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".inbound-init-*"))
		if err != nil || len(matches) != 0 {
			t.Fatalf("临时文件应在改名后消失: %v %v", matches, err)
		}
	}
}

func TestEnsureInitializedCreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "inbound", "inbound.json")
	if err := EnsureInitialized(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("缺失的配置应被重建: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("重建的配置应可直接使用: %v", err)
	}
}

// 非空但无效的 JSON 保存着用户仍想手工修复的数据，不能被静默覆盖。
func TestEnsureInitializedKeepsInvalidContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbound.json")
	broken := []byte(`{"backend":"ebpf",`)
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInitialized(path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, broken) {
		t.Fatal("无效但非空的配置不应被覆盖")
	}
	if _, err := Load(path); err == nil {
		t.Fatal("无效配置仍应报错")
	}
}

func TestEnsureInitializedConcurrentSafe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbound", "inbound.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	const workers = 8
	var group sync.WaitGroup
	errors := make(chan error, workers)
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			cfg, err := Load(path)
			if err != nil {
				errors <- err
				return
			}
			if cfg.Backend != "ebpf" {
				errors <- os.ErrInvalid
			}
		}()
	}
	group.Wait()
	close(errors)
	for err := range errors {
		t.Fatalf("并发初始化入站配置失败: %v", err)
	}
}
