package module

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/inbound"
)

func inboundApplyFixture(t *testing.T, running bool) (Options, []byte, map[string]string, *bool) {
	t.Helper()
	options, destination, _, runtimeContent := configApplyOptions(t)
	isolateConfigApplyHooks(t, running)
	oldStop, oldStart := configStop, configStart
	t.Cleanup(func() { configStop, configStart = oldStop, oldStart })
	alive := running
	configProcessRunning = func(string) bool { return alive }
	configStop = func(context.Context, Options) error { t.Fatal("意外调用 configStop"); return nil }
	configStart = func(context.Context, Options) error { t.Fatal("意外调用 configStart"); return nil }
	configReload = func(context.Context, Options) error { t.Fatal("意外调用 configReload"); return nil }
	configRestoreReload = func(context.Context, Options, configApplyJournal) error {
		t.Fatal("意外调用 configRestoreReload")
		return nil
	}
	if err := os.WriteFile(destination, []byte(`{"route":{"auto_detect_interface":true},"inbounds":[{"type":"mixed","tag":"user-mixed","listen":"127.0.0.1","listen_port":1080}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	content := []byte(testInboundConfig)
	if err := os.WriteFile(options.InboundConfig, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return options, content, runtimeContent, &alive
}

func inboundDisk(t *testing.T, options Options) []byte {
	t.Helper()
	content, err := os.ReadFile(options.InboundConfig)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestAppUpdateRecoversInboundBeforeReadingLatestPolicy(t *testing.T) {
	fakeAndroidPackages(t)
	options, _, runtimeContent, _ := inboundApplyFixture(t, false)
	_, err := beginConfigApply(options, options.InboundConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(options.InboundConfig, []byte("interrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateApp(t.Context(), options, "add", "0:com.example.app"); err != nil {
		t.Fatal("恢复完成后名单仍不可写", err)
	}
	config, err := inbound.Load(options.InboundConfig)
	if err != nil || !slices.Equal(config.App.BypassApps, []string{"0:com.example.app"}) {
		t.Fatal("未在恢复的最新策略上修改", config, err)
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func inboundJSONEqual(left, right []byte) bool {
	a, b := jsontext.Value(slices.Clone(left)), jsontext.Value(slices.Clone(right))
	if a.Compact() != nil || b.Compact() != nil {
		return false
	}
	return bytes.Equal(a, b)
}

func inboundJournal(t *testing.T, options Options) configApplyJournal {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(configTransactionPath(options), "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal configApplyJournal
	if err := json.Unmarshal(content, &journal); err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range append(slices.Clone(journal.Static), journal.Runtime...) {
		if snapshot.Exists {
			if _, err := os.Stat(snapshot.Backup); err != nil {
				t.Fatalf("快照备份丢失: %s: %v", snapshot.Path, err)
			}
		}
	}
	return journal
}

func assertInboundJournalAbsent(t *testing.T, options Options) {
	t.Helper()
	if _, err := os.Stat(configTransactionPath(options)); !os.IsNotExist(err) {
		t.Fatalf("事务未清理: %v", err)
	}
}

func assertInboundRuntimeBackend(t *testing.T, options Options) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(options.RuntimeDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var runtime struct {
		Inbounds []struct {
			Type string `json:"type"`
			Tag  string `json:"tag"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(content, &runtime); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range runtime.Inbounds {
		if entry.Tag == inbound.Tag && entry.Type == "ebpf" {
			count++
		}
	}
	if count != 1 || len(runtime.Inbounds) != 2 || runtime.Inbounds[0].Tag != "user-mixed" {
		t.Fatalf("实际运行时入站不匹配或用户入站丢失: %s", content)
	}
}

func TestInboundConfigTargetsAndPartitionRevisions(t *testing.T) {
	options, original, runtimeContent, _ := inboundApplyFixture(t, false)
	documents, err := ListConfigs(options)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"inbound", "inbound/backend", "inbound/root_policy", "inbound/app", "inbound/ebpf", "runtime/config.json"} {
		index := slices.IndexFunc(documents, func(document ConfigDocument) bool { return document.ID == target })
		if index < 0 || documents[index].Editable == strings.HasPrefix(target, "runtime/") {
			t.Fatalf("配置目标缺失或权限错误: %s", target)
		}
		path, err := ResolveConfig(options, target)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(target, "runtime/") && path != options.InboundConfig {
			t.Fatal("分区没有共享事实源", path)
		}
	}
	for _, target := range []string{"ebpf", "inbound/tun", "inbound/unknown", "runtime/ebpf.json"} {
		if _, err := ResolveConfig(options, target); err == nil {
			t.Fatalf("接受旧目标或非法分区: %s", target)
		}
	}
	full, _ := ReadConfig(options, "inbound")
	ebpf, _ := ReadConfig(options, "inbound/ebpf")
	root, _ := ReadConfig(options, "inbound/root_policy")
	appBefore, _ := configObject(original)
	ebpfSource := writeSectionSource(t, `{"ebpf":{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"socket_assign","dns_mode":"off"},"shared":{"enabled":false}}}`)
	first, err := ApplyConfig(t.Context(), options, "inbound/ebpf", ebpfSource, false, ebpf["revision"])
	if err != nil {
		t.Fatal(err)
	}
	rootSource := writeSectionSource(t, `{"root_policy":"exclude"}`)
	second, err := ApplyConfig(t.Context(), options, "inbound/root_policy", rootSource, false, root["revision"])
	if err != nil {
		t.Fatalf("不同分区的旧 revision 不应冲突: %v", err)
	}
	saved := inboundDisk(t, options)
	object, _ := configObject(saved)
	if !bytes.Contains(object["ebpf"], []byte(`"socket_assign"`)) || !bytes.Contains(object["root_policy"], []byte(`"exclude"`)) || !inboundJSONEqual(object["app"], appBefore["app"]) {
		t.Fatalf("分区保存覆盖其他内容: %s", saved)
	}
	for _, test := range []struct{ target, revision string }{{"inbound/ebpf", first}, {"inbound/root_policy", second}} {
		read, err := ReadConfig(options, test.target)
		if err != nil || read["revision"] != test.revision {
			t.Fatal(read, err)
		}
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound/ebpf", ebpfSource, false, ebpf["revision"]); !errors.Is(err, ErrConfigConflict) {
		t.Fatal("同分区旧 revision 未拒绝", err)
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound", writeSectionSource(t, string(original)), false, full["revision"]); !errors.Is(err, ErrConfigConflict) {
		t.Fatal("整份旧 revision 未拒绝", err)
	}
	if _, err := ApplyConfig(t.Context(), options, "runtime/config.json", ebpfSource, false, ""); err == nil {
		t.Fatal("允许修改 runtime")
	}
	for _, fragment := range []string{`{}`, `{"ebpf":null}`, `{"ebpf":{},"root_policy":"default"}`} {
		if _, err := ApplyConfig(t.Context(), options, "inbound/ebpf", writeSectionSource(t, fragment), false, ""); err == nil {
			t.Fatal("允许删除或混写必需分区", fragment)
		}
	}
	if !bytes.Equal(saved, inboundDisk(t, options)) {
		t.Fatal("拒绝的操作仍修改了文件")
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func TestAppPartitionAppliesOnlyEffectiveChangesAndRollsBackFailures(t *testing.T) {
	options, _, _, _ := inboundApplyFixture(t, true)
	reloads := 0
	configReload = func(context.Context, Options) error { reloads++; return nil }
	snapshot, _ := ReadConfig(options, "inbound/app")
	source := writeSectionSource(t, `{"app":{"enabled":true,"mode":"whitelist","proxy_apps":[],"bypass_apps":[]}}`)
	revision, err := ApplyConfig(t.Context(), options, "inbound/app", source, false, snapshot["revision"])
	if err != nil || reloads != 1 {
		t.Fatal("有效应用策略没有自动 reload", reloads, err)
	}
	saved := inboundDisk(t, options)
	if _, err := ApplyConfig(t.Context(), options, "inbound/app", source, false, revision); err != nil || reloads != 1 {
		t.Fatal("相同策略仍 reload", reloads, err)
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound/app", source, false, snapshot["revision"]); !errors.Is(err, ErrConfigConflict) {
		t.Fatal("过期 app revision 没有拒绝", err)
	}
	failure := errors.New("模拟应用策略 reload 失败")
	configReload = func(context.Context, Options) error { return failure }
	configStop = func(context.Context, Options) error { return nil }
	configRestoreReload = func(context.Context, Options, configApplyJournal) error { return nil }
	if _, err := ApplyConfig(t.Context(), options, "inbound/app", writeSectionSource(t, `{"app":{"enabled":false,"mode":"blacklist","proxy_apps":[],"bypass_apps":[]}}`), false, revision); !errors.Is(err, failure) {
		t.Fatal("reload 错误丢失", err)
	}
	if !bytes.Equal(saved, inboundDisk(t, options)) {
		t.Fatal("reload 失败未回滚应用策略")
	}
	assertInboundJournalAbsent(t, options)
}

func TestRootPartitionUsesIndependentRevisionAndTransaction(t *testing.T) {
	options, original, _, _ := inboundApplyFixture(t, true)
	reloads := 0
	configReload = func(context.Context, Options) error { reloads++; return nil }
	snapshot, err := ReadConfig(options, "inbound/root_policy")
	if err != nil {
		t.Fatal(err)
	}
	app, _ := ReadConfig(options, "inbound/app")
	revision, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, `{"root_policy":"exclude"}`), false, snapshot["revision"])
	if err != nil || reloads != 1 {
		t.Fatal("Root 有效变化未应用", reloads, err)
	}
	after, _ := ReadConfig(options, "inbound/app")
	if !reflect.DeepEqual(app, after) {
		t.Fatal("Root 变化影响应用分区 revision")
	}
	before, _ := configObject(original)
	current, _ := configObject(inboundDisk(t, options))
	for _, field := range []string{"backend", "app", "ebpf"} {
		var beforeValue, afterValue any
		if err := json.Unmarshal(before[field], &beforeValue); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(current[field], &afterValue); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(beforeValue, afterValue) {
			t.Fatal("Root 保存修改其他分区", field)
		}
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, `{"root_policy":"exclude"}`), false, revision); err != nil || reloads != 1 {
		t.Fatal("相同 Root 策略仍 reload", err)
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, `{"root_policy":"include"}`), false, snapshot["revision"]); !errors.Is(err, ErrConfigConflict) {
		t.Fatal("未拒绝过期 Root revision", err)
	}
	for _, invalid := range []string{`{}`, `{"root_policy":null}`, `{"root_policy":"other"}`, `{"root_policy":"default","app":{}}`} {
		if _, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, invalid), false, revision); err == nil {
			t.Fatal("接受非法 Root 分区", invalid)
		}
	}
	saved := inboundDisk(t, options)
	failure := errors.New("模拟 Root 策略 reload 失败")
	configReload = func(context.Context, Options) error { return failure }
	configStop = func(context.Context, Options) error { return nil }
	configRestoreReload = func(context.Context, Options, configApplyJournal) error { return nil }
	if _, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, `{"root_policy":"default"}`), false, revision); !errors.Is(err, failure) {
		t.Fatal("Root 应用错误丢失", err)
	}
	if !bytes.Equal(saved, inboundDisk(t, options)) {
		t.Fatal("Root 应用失败未回滚")
	}
	assertInboundJournalAbsent(t, options)
}

func TestRootPartitionDoesNotReloadSharedOnlyPolicy(t *testing.T) {
	options, original, runtimeContent, _ := inboundApplyFixture(t, true)
	object, _ := configObject(original)
	object["ebpf"] = []byte(`{"type":"ebpf","tag":"netproxy-in","local":{"enabled":false},"shared":{"enabled":true,"interface":"ap0"}}`)
	content, _ := json.Marshal(object, json.Deterministic(true))
	if err := os.WriteFile(options.InboundConfig, content, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ReadConfig(options, "inbound/root_policy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyConfig(t.Context(), options, "inbound/root_policy", writeSectionSource(t, `{"root_policy":"exclude"}`), false, snapshot["revision"]); err != nil {
		t.Fatal(err)
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func TestInboundValidateOnlyDoesNotWriteOrReload(t *testing.T) {
	options, original, runtimeContent, alive := inboundApplyFixture(t, true)
	// 模板未写 data_plane 时投影为本机 cgroup；分区写入同一取值只落盘，运行内容不变。
	source := writeSectionSource(t, `{"ebpf":{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"cgroup"},"shared":{"enabled":false}}}`)
	if _, err := ApplyConfig(t.Context(), options, "inbound/ebpf", source, true, ""); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, inboundDisk(t, options)) || !*alive {
		t.Fatal("validateOnly 修改了持久模板或运行状态")
	}
	assertInboundJournalAbsent(t, options)
	if _, err := ApplyConfig(t.Context(), options, "inbound/ebpf", source, false, ""); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(original, inboundDisk(t, options)) || !*alive {
		t.Fatal("保存分区或扰动运行状态")
	}
	config, err := inbound.Load(options.InboundConfig)
	if err != nil || config.Backend != "ebpf" {
		t.Fatal(config, err)
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func TestInboundCandidateCheckFailureDoesNotWrite(t *testing.T) {
	options, original, runtimeContent, alive := inboundApplyFixture(t, true)
	withFakeSingBoxResult(t, true, func() {
		if _, err := ApplyConfig(t.Context(), options, "inbound/ebpf", writeSectionSource(t, `{"ebpf":{"type":"ebpf","tag":"netproxy-in","local":{"enabled":false},"shared":{"enabled":true,"interface":"wlan2"}}}`), false, ""); err == nil {
			t.Fatal("候选核心 check 失败仍继续保存")
		}
	})
	if !*alive || !bytes.Equal(original, inboundDisk(t, options)) {
		t.Fatal("预检查失败影响运行实例或模板")
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func TestInboundRejectsStaticManagedConflictsBeforeSideEffects(t *testing.T) {
	for _, entry := range []string{`{"type":"ebpf","tag":"user-ebpf"}`, `{"type":"mixed","tag":"netproxy-in"}`} {
		t.Run(entry, func(t *testing.T) {
			options, original, runtimeContent, _ := inboundApplyFixture(t, true)
			main := filepath.Join(options.SingBoxDir, "config.json")
			static := []byte(`{"route":{"auto_detect_interface":true},"inbounds":[` + entry + `]}`)
			if err := os.WriteFile(main, static, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ApplyConfig(t.Context(), options, "inbound/ebpf", writeSectionSource(t, `{"ebpf":{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true},"shared":{"enabled":false}}}`), false, "")
			var validation *inbound.ValidationError
			if !errors.As(err, &validation) || len(validation.Diagnostics) == 0 || validation.Diagnostics[0].Code != "inbound.static_conflict" {
				t.Fatal("未返回结构化重复入站诊断", err)
			}
			if !bytes.Equal(original, inboundDisk(t, options)) {
				t.Fatal("冲突修改持久文件")
			}
			after, _ := os.ReadFile(main)
			if !bytes.Equal(after, static) {
				t.Fatal("冲突移除了用户入站")
			}
			assertRuntimeContent(t, options, runtimeContent)
			assertInboundJournalAbsent(t, options)
		})
	}
}

func TestInboundConcurrentAppsPreserveNativeTemplate(t *testing.T) {
	fakeAndroidPackages(t)
	options, original, runtimeContent, _ := inboundApplyFixture(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const count = 12
	start := make(chan struct{})
	results := make(chan error, count)
	for index := range count {
		go func() {
			<-start
			_, err := UpdateApp(ctx, options, "add", fmt.Sprintf("%d:com.example.app%d", index%2*10, index))
			results <- err
		}()
	}
	close(start)
	for range count {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	config, err := inbound.Load(options.InboundConfig)
	if err != nil || config.Backend != "ebpf" || !config.App.Enabled || len(config.App.BypassApps) != count {
		t.Fatal(config, err)
	}
	before, _ := configObject(original)
	after, _ := configObject(inboundDisk(t, options))
	for _, field := range []string{"backend", "ebpf"} {
		if !inboundJSONEqual(before[field], after[field]) {
			t.Fatal("并发 app 写覆盖原生对象", field)
		}
	}
	for index := range count {
		if !slices.Contains(config.App.BypassApps, fmt.Sprintf("%d:com.example.app%d", index%2*10, index)) {
			t.Fatal("并发丢失应用", index)
		}
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}

func TestInboundAppWaitsForPartitionWriter(t *testing.T) {
	fakeAndroidPackages(t)
	options, _, runtimeContent, _ := inboundApplyFixture(t, false)
	initial := strings.Replace(testInboundConfig, `"local": {"enabled": true}, "shared": {"enabled": false}`, `"local": {"enabled": false}, "shared": {"enabled": true, "interface": "ap0"}`, 1)
	if err := os.WriteFile(options.InboundConfig, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	launched := false
	configJournalWrite = func(path string, content []byte, mode os.FileMode) error {
		if !launched && bytes.Contains(content, []byte(`"phase":"prepared"`)) {
			launched = true
			attempted := make(chan struct{})
			go func() {
				close(attempted)
				_, err := UpdateApp(ctx, options, "add", "10:com.example.concurrent")
				result <- err
			}()
			<-attempted
			select {
			case err := <-result:
				t.Fatalf("app 绕过配置锁提前完成: %v", err)
			case <-time.After(60 * time.Millisecond):
			}
		}
		return writeConfigAtomic(path, content, mode)
	}
	source := writeSectionSource(t, `{"ebpf":{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"socket_assign"},"shared":{"enabled":false}}}`)
	if _, err := ApplyConfig(ctx, options, "inbound/ebpf", source, false, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	config, err := inbound.Load(options.InboundConfig)
	if err != nil || config.Backend != "ebpf" || !config.App.Enabled || !reflect.DeepEqual(config.App.BypassApps, []string{"10:com.example.concurrent"}) {
		t.Fatal(config, err)
	}
	native, err := config.EBPFOptions()
	if err != nil || native.Local.DataPlane != "socket_assign" || native.Local.Enabled == nil || !*native.Local.Enabled {
		t.Fatal("app 写回旧分区", native, err)
	}
	assertRuntimeContent(t, options, runtimeContent)
	assertInboundJournalAbsent(t, options)
}
