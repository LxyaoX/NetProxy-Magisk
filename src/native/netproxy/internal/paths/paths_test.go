package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLayout(t *testing.T) {
	t.Setenv("NETPROXY_DEV_ROOT", "")
	layout := New(filepath.Join("module", "netproxy"))
	root := filepath.Join("module", "netproxy")
	expected := map[string]string{
		"root":           root,
		"catalog":        filepath.Join(root, "data", "catalog"),
		"android icons":  filepath.Join(root, "data", "cache", "android-icons"),
		"module config":  filepath.Join(root, "config", "module.json"),
		"inbound config": filepath.Join(root, "config", "inbound", "inbound.json"),
		"sing-box":       filepath.Join(root, "bin", "sing-box"),
		"executable":     filepath.Join(root, "bin", "netproxyctl"),
		"config.json":    filepath.Join(root, "config", "singbox", "config.json"),
		"local rules":    filepath.Join(root, "config", "singbox", "rules", "local"),
		"remote rules":   filepath.Join(root, "config", "singbox", "rules", "remote"),
		"runtime":        filepath.Join(root, "runtime"),
		"logs":           filepath.Join(root, "logs"),
		"service state":  filepath.Join("/dev", "netproxy", "service.json"),
		"worker pid":     filepath.Join("/dev", "netproxy", "worker.pid"),
		"progress":       filepath.Join("/dev", "netproxy", "subscriptions"),
		"wifi state":     filepath.Join("/dev", "netproxy", "wifi_state"),
	}
	actual := map[string]string{
		"root":           layout.Root(),
		"catalog":        layout.Catalog(),
		"android icons":  layout.AndroidIcons(),
		"module config":  layout.ModuleConfig(),
		"inbound config": layout.InboundConfig(),
		"sing-box":       layout.SingBox(),
		"executable":     layout.Executable(),
		"config.json":    SingBoxConfig(layout.SingBoxDir()),
		"local rules":    SingBoxLocalRulesDir(layout.SingBoxDir()),
		"remote rules":   SingBoxRemoteRulesDir(layout.SingBoxDir()),
		"runtime":        layout.Runtime(),
		"logs":           layout.Logs(),
		"service state":  layout.ServiceState(),
		"worker pid":     layout.WorkerPID(),
		"progress":       layout.ProgressDir(),
		"wifi state":     layout.WiFiState(),
	}
	for name, want := range expected {
		if got := actual[name]; got != want {
			t.Fatalf("%s 路径错误: got %q, want %q", name, got, want)
		}
	}
}

func TestLayoutCleansRoot(t *testing.T) {
	if got, want := New(filepath.Join("module", "netproxy", "..", "netproxy")).Root(), filepath.Join("module", "netproxy"); got != want {
		t.Fatalf("模块根目录未规范化: got %q, want %q", got, want)
	}
}

func TestLayoutIsolatesAllTransientState(t *testing.T) {
	root := t.TempDir()
	devRoot := filepath.Join(t.TempDir(), "state", "..", "dev")
	t.Setenv("NETPROXY_DEV_ROOT", devRoot)
	layout := New(root)
	wantRoot := filepath.Clean(devRoot)
	for _, path := range []struct {
		got  string
		name string
	}{
		{layout.DevRoot(), ""},
		{layout.ServiceState(), "service.json"},
		{layout.WorkerPID(), "worker.pid"},
		{layout.ProgressDir(), "subscriptions"},
		{layout.WiFiState(), "wifi_state"},
		{layout.TelemetryLock(), "telemetry.lock.flock"},
	} {
		if want := filepath.Join(wantRoot, path.name); path.got != want {
			t.Fatalf("瞬态路径未隔离: got %q, want %q", path.got, want)
		}
	}
	if layout.Root() != root || layout.ModuleConfig() != filepath.Join(root, "config", "module.json") {
		t.Fatal("状态目录覆盖改变了模块持久路径")
	}
}

func TestReadModuleVersion(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing.prop")
	if version, code := ReadModuleVersion(missing); version != "unknown" || code != "unknown" {
		t.Fatalf("missing prop = (%q, %q), want (unknown, unknown)", version, code)
	}
	prop := filepath.Join(root, "module.prop")
	if err := os.WriteFile(prop, []byte("\ufeffversion= v8.6.0 \nversionCode= 2026 \n"), 0o600); err != nil {
		t.Fatalf("write module.prop: %v", err)
	}
	if version, code := ReadModuleVersion(prop); version != "v8.6.0" || code != "2026" {
		t.Fatalf("parsed prop = (%q, %q), want (v8.6.0, 2026)", version, code)
	}
	if err := os.WriteFile(prop, []byte("version=\nversionCode=   \n"), 0o600); err != nil {
		t.Fatalf("write empty module.prop: %v", err)
	}
	if version, code := ReadModuleVersion(prop); version != "unknown" || code != "unknown" {
		t.Fatalf("empty values = (%q, %q), want (unknown, unknown)", version, code)
	}
}
