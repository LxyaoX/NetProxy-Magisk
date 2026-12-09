package inbound

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testEBPF = `{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true},"shared":{"enabled":false}}`

func fixture(t *testing.T, ebpf string) Config {
	t.Helper()
	if ebpf == "" {
		ebpf = testEBPF
	}
	config, err := Parse([]byte(`{"backend":"ebpf","root_policy":"default","app":{"enabled":false,"mode":"blacklist","proxy_apps":[],"bypass_apps":[]},"ebpf":` + ebpf + `}`))
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func encodeConfig(t *testing.T, config Config) []byte {
	t.Helper()
	content, err := json.Marshal(config, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestLoadAndV2RoundTrip(t *testing.T) {
	config := fixture(t, "")
	content := encodeConfig(t, config)
	path := filepath.Join(t.TempDir(), "inbound.json")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, encodeConfig(t, loaded)) {
		t.Fatal("配置往返改变了模板")
	}
	if err := Validate(content, ""); err != nil {
		t.Fatal(err)
	}
	// 被删除的配置在读取时按出厂内容重建，不再向调用方暴露不存在的路径。
	missing := filepath.Join(t.TempDir(), "missing")
	restored, err := Load(missing)
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(missing)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Backend != "ebpf" || !bytes.Equal(written, defaultContent) {
		t.Fatal("缺失的配置应恢复为内置出厂配置")
	}
}

// TestLegacyTUNSectionIgnored 保证旧版本保存的 tun 分区不会让升级后的配置无法加载。
func TestLegacyTUNSectionIgnored(t *testing.T) {
	content := []byte(`{"backend":"ebpf","root_policy":"default","app":{"enabled":false,"mode":"blacklist","proxy_apps":[],"bypass_apps":[]},"ebpf":` + testEBPF + `,"tun":{"type":"tun","tag":"netproxy-in"}}`)
	config, err := Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encodeConfig(t, config), []byte(`"tun"`)) {
		t.Fatal("重新编码仍保留 tun 分区")
	}
	if _, err := Parse([]byte(strings.Replace(string(content), `"backend":"ebpf"`, `"backend":"tun"`, 1))); err == nil {
		t.Fatal("接受已移除的 tun 后端")
	}
}

func TestStrictOuterJSON(t *testing.T) {
	base := string(encodeConfig(t, fixture(t, "")))
	tests := []string{
		`null`, `[]`, ``, `EBPF_LOCAL_ENABLED=1`, base + ` {}`,
		strings.Replace(base, `"backend":"ebpf"`, `"backend":"ebpf","backend":"tun"`, 1),
		strings.Replace(base, `"backend":"ebpf"`, `"Backend":"ebpf"`, 1),
		strings.Replace(base, `"backend":"ebpf"`, `"backend":"legacy"`, 1),
		strings.Replace(base, `"backend":"ebpf"`, `"backend":null`, 1),
		strings.Replace(base, `"backend":"ebpf",`, ``, 1),
		strings.Replace(base, `"backend":"ebpf"`, `"backend":"ebpf","extra":1`, 1),
		strings.Replace(base, `"root_policy":"default"`, `"root_policy":"auto"`, 1),
		strings.Replace(base, `"root_policy":"default"`, `"root_policy":null`, 1),
		strings.Replace(base, `"root_policy":"default"`, `"root_policy":true`, 1),
		strings.Replace(base, `"app":{`, `"app":null,"removed":{`, 1),
		strings.Replace(base, `"enabled":false`, `"enabled":null`, 1),
		strings.Replace(base, `"enabled":false`, `"enabled":false,"enabled":true`, 1),
		strings.Replace(base, `"mode":"blacklist"`, `"mode":"other"`, 1),
		strings.Replace(base, `"proxy_apps":[]`, `"proxy_apps":null`, 1),
		strings.Replace(base, `"proxy_apps":[]`, `"proxy_apps":"0:com.example.app"`, 1),
		strings.Replace(base, `"proxy_apps":[]`, `"proxy_apps":["com.example.app"]`, 1),
		strings.Replace(base, `"proxy_apps":[]`, `"proxy_apps":[],"extra":1`, 1),
		strings.Replace(base, `"ebpf":`+testEBPF, `"ebpf":null`, 1),
	}
	for index, content := range tests {
		if _, err := Parse([]byte(content)); err == nil {
			t.Fatalf("第 %d 个非法配置被接受: %s", index, content)
		}
	}
	for _, field := range []string{"backend", "root_policy", "app", "ebpf"} {
		var fields map[string]jsontext.Value
		if err := json.Unmarshal([]byte(base), &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, field)
		content, _ := json.Marshal(fields, json.Deterministic(true))
		if _, err := Parse(content); err == nil {
			t.Fatalf("接受缺少 %s 的配置", field)
		}
	}
}

func TestSectionValidation(t *testing.T) {
	content := encodeConfig(t, fixture(t, ""))
	if err := Validate(content, "ebpf"); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"backend", "tun", "unknown"} {
		if err := Validate(content, section); err == nil {
			t.Fatalf("接受未知校验分区: %s", section)
		}
	}
	for _, invalid := range []string{`"unknown":true`, `"local":{"enabled":"bad"}`} {
		config := fixture(t, "")
		config.EBPF = jsontext.Value(`{"type":"ebpf","tag":"netproxy-in",` + invalid + `}`)
		broken := encodeConfig(t, config)
		if _, err := Parse(broken); err == nil {
			t.Fatal("接受非法 eBPF 分区")
		}
		if err := Validate(broken, "ebpf"); err == nil {
			t.Fatal("分区校验接受非法 eBPF")
		}
	}
}

func TestNativeStrictFieldsAndIdentity(t *testing.T) {
	config := fixture(t, "")
	for _, invalid := range []string{
		strings.Replace(testEBPF, `"type":"ebpf"`, `"type":"legacy"`, 1),
		strings.Replace(testEBPF, `"tag":"netproxy-in"`, `"tag":"ebpf-in"`, 1),
		strings.Replace(testEBPF, `"tag":"netproxy-in"`, `"tag":null`, 1),
		strings.Replace(testEBPF, `"tag":"netproxy-in",`, ``, 1),
		strings.Replace(testEBPF, `"type":"ebpf"`, `"type":"ebpf","extra":true`, 1),
		strings.Replace(testEBPF, `"type":"ebpf"`, `"Type":"ebpf"`, 1),
	} {
		config.EBPF = jsontext.Value(invalid)
		if _, err := Parse(encodeConfig(t, config)); err == nil {
			t.Fatalf("接受非法原生对象: %s", invalid)
		}
	}
	for _, invalid := range []string{
		`{"type":"ebpf","tag":"netproxy-in","local":null}`,
		`{"type":"ebpf","tag":"netproxy-in","shared":null}`,
		`{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"unknown":1}}`,
		`{"type":"ebpf","tag":"netproxy-in","shared":{"enabled":false,"unknown":1}}`,
	} {
		config := fixture(t, "")
		config.EBPF = jsontext.Value(invalid)
		if _, err := Parse(encodeConfig(t, config)); err == nil {
			t.Fatalf("接受非法 eBPF 对象: %s", invalid)
		}
	}
}

func TestNativeNetworkListAndListableRoundTrip(t *testing.T) {
	for _, network := range []string{`"tcp"`, `["tcp","udp"]`, `["udp","tcp","tcp"]`, `[]`} {
		config := fixture(t, `{"type":"ebpf","tag":"netproxy-in","network":`+network+`,"udp_timeout":"90s","udp_fragment":true,"tc_priority":7,"local":{"include_uid":123,"bypass_port":53,"bypass_exclude":"10.0.0.0/8","bypass_rule_set":"geoip/cn"}}`)
		native, err := config.EBPFOptions()
		if err != nil {
			t.Fatal(err)
		}
		if time.Duration(native.UDPTimeout) != 90*time.Second || native.TCPriority != 7 {
			t.Fatal(native)
		}
		built, err := config.BuildWithResolver(nil)
		if err != nil {
			t.Fatal(err)
		}
		encoded := built.Runtime.Inbounds[0]
		var output map[string]jsontext.Value
		if err := json.Unmarshal(encoded, &output); err != nil {
			t.Fatal(err)
		}
		if native.Network != "" && (len(output["network"]) == 0 || output["network"][0] != '[') {
			t.Fatalf("NetworkList 不是原生网络数组: %s", encoded)
		}
		var restored ebpfInbound
		if err := unmarshalNative(encoded, &restored); err != nil {
			t.Fatal(err)
		}
		normalized, _ := normalizeEBPF(native)
		want, _ := marshalNative(ebpfInbound{Type: "ebpf", Tag: Tag, EBPFInboundOptions: normalized})
		got, _ := marshalNative(restored)
		if !bytes.Equal(got, want) {
			t.Fatalf("原生选项往返改变: %s %s", got, want)
		}
		again, err := marshalNative(restored)
		if err != nil || !bytes.Equal(again, encoded) {
			t.Fatalf("非确定性输出: %s %s %v", encoded, again, err)
		}
	}
	for _, value := range []string{`"icmp"`, `["tcp","bad"]`, `"tcp\nudp"`, `[1]`} {
		config := fixture(t, "")
		config.EBPF = jsontext.Value(`{"type":"ebpf","tag":"netproxy-in","network":` + value + `}`)
		if _, err := config.EBPFOptions(); err == nil {
			t.Fatalf("接受非法 NetworkList: %s", value)
		}
	}
}

func TestNativeDurationScalarAndArrayRoundTrips(t *testing.T) {
	for _, duration := range []string{`90`, `"90s"`, `"1m30s"`, `"5000ms"`} {
		config := fixture(t, "")
		config.EBPF = jsontext.Value(`{"type":"ebpf","tag":"netproxy-in","udp_timeout":` + duration + `,"local":{"include_android_user":10,"include_package":"com.example.native"}}`)
		built, err := config.BuildWithResolver(nil)
		if err != nil {
			t.Fatal(err)
		}
		native, _ := config.EBPFOptions()
		var restored ebpfInbound
		if err := unmarshalNative(built.Runtime.Inbounds[0], &restored); err != nil {
			t.Fatal(err)
		}
		if restored.UDPTimeout != native.UDPTimeout || len(restored.Local.IncludeAndroidUser) != 1 || restored.Local.IncludeAndroidUser[0] != 10 {
			t.Fatal(restored)
		}
		first, _ := marshalNative(restored)
		second, _ := marshalNative(restored)
		if !bytes.Equal(first, second) || !bytes.Equal(first, built.Runtime.Inbounds[0]) {
			t.Fatal("自定义时长往返不稳定")
		}
	}
}

func TestNativeRuntimeDoesNotInjectOmittedDefaults(t *testing.T) {
	config := fixture(t, "")
	built, err := config.BuildWithResolver(nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(built.Runtime.Inbounds[0], &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"udp_timeout", "tc_priority", "auto_redirect_input_mark", "auto_redirect_output_mark", "auto_redirect_reset_mark", "auto_redirect_nfqueue", "iproute2_table_index", "iproute2_rule_index", "auto_redirect_iproute2_fallback_rule_index", "udp_mapping", "udp_filtering", "mtu", "stack"} {
		if _, exists := fields[field]; exists {
			t.Fatal("凭空输出原生默认字段", field)
		}
	}
}

func TestEBPFEnablementAndDisabledPathProjection(t *testing.T) {
	for _, raw := range []string{
		`{"type":"ebpf","tag":"netproxy-in"}`,
		`{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true},"shared":{"enabled":false,"interface":"wlan2","data_plane":"socket_assign","ipv6":true}}`,
		`{"type":"ebpf","tag":"netproxy-in","local":{"enabled":false,"data_plane":"cgroup","dns_mode":"off","include_uid":123},"shared":{"enabled":true,"interface":"wlan2"}}`,
		`{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true},"shared":{"enabled":true,"interface":"wlan2"}}`,
	} {
		config := fixture(t, raw)
		native, _ := config.EBPFOptions()
		local, shared := native.EffectiveEnablement()
		built, err := config.BuildWithResolver(nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(built.Runtime.Inbounds) != 1 || built.Backend != "ebpf" {
			t.Fatal(built)
		}
		var output map[string]jsontext.Value
		if err := json.Unmarshal(built.Runtime.Inbounds[0], &output); err != nil {
			t.Fatal(err)
		}
		for _, path := range []struct {
			name    string
			enabled bool
		}{{"local", local}, {"shared", shared}} {
			if !path.enabled && string(output[path.name]) != `{"enabled":false}` {
				t.Fatalf("禁用路径泄露字段: %s", output[path.name])
			}
		}
		if string(output["tag"]) != `"netproxy-in"` || string(output["type"]) != `"ebpf"` {
			t.Fatal(output)
		}
	}
	for _, invalid := range []string{
		`{"local":{"enabled":false},"shared":{"enabled":false}}`,
		`{"local":{"enabled":true,"data_plane":"legacy"}}`,
		`{"local":{"data_plane":"tc"}}`,
		`{"local":{"enabled":false,"data_plane":"tc"},"shared":{"enabled":true,"interface":"wlan2"}}`,
		`{"local":{"data_plane":"socket_assign","cgroup_path":"/sys/fs/cgroup"}}`,
		`{"local":{"data_plane":"tc","cgroup_path":"/sys/fs/cgroup"}}`,
		`{"local":{"cgroup_path":"relative"}}`,
		`{"local":{"dns_mode":"bad"}}`,
		`{"shared":{"enabled":true}}`,
		`{"shared":{"enabled":true,"interface":""}}`,
		`{"shared":{"enabled":true,"interface":"wlan2","data_plane":"tc"}}`,
		`{"shared":{"enabled":true,"interface":"wlan2","dns_mode":"bad"}}`,
		`{"shared":{"default_interface":"true"}}`,
		`{"shared":{"enabled":true,"interface":"wlan2","include_mac_address":"bad"}}`,
		`{"local":{"bypass_port":0}}`,
		`{"local":{"bypass_port":65536}}`,
		`{"shared":{"enabled":false,"bypass_port_range":"8000"}}`,
		`{"shared":{"enabled":false,"bypass_port_range":"9000:8000"}}`,
		`{"shared":{"enabled":false,"bypass_port_range":"0:8000"}}`,
		`{"local":{"include_uid_range":"1:4294967296"}}`,
		`{"shared":{"enabled":false,"data_plane":"legacy"}}`,
		`{"udp_timeout":"-1s"}`,
		`{"udp_timeout":"4s"}`,
		`{"fakeip_icmp":"legacy"}`,
		`{"tc_priority":65536}`,
	} {
		config := fixture(t, "")
		config.EBPF = jsontext.Value(`{"type":"ebpf","tag":"netproxy-in",` + strings.TrimPrefix(invalid, "{"))
		if _, err := config.EBPFOptions(); err == nil {
			t.Fatalf("接受非法 eBPF 配置: %s", invalid)
		}
	}
}

func TestEBPFDataPlanesMatchRuntimeAndPreflight(t *testing.T) {
	for _, localPlane := range []string{"", "socket_assign", "cgroup"} {
		for _, sharedPlane := range []string{"", "socket_assign", "packet_rewrite"} {
			t.Run(localPlane+"/"+sharedPlane, func(t *testing.T) {
				config := fixture(t, `{"type":"ebpf","tag":"netproxy-in","local":{"enabled":true,"data_plane":"`+localPlane+`"},"shared":{"enabled":true,"interface":"wlan2","data_plane":"`+sharedPlane+`","default_interface":true}}`)
				before := string(config.EBPF)
				native, err := config.EBPFOptions()
				if err != nil {
					t.Fatal(err)
				}
				probe, err := ResolveProbeOptions(native, "configured")
				if err != nil {
					t.Fatal(err)
				}
				built, err := config.BuildWithResolver(nil)
				if err != nil {
					t.Fatal(err)
				}
				var runtime ebpfInbound
				if err := unmarshalNative(built.Runtime.Inbounds[0], &runtime); err != nil {
					t.Fatal(err)
				}
				wantLocal, wantShared := localPlane, sharedPlane
				if wantLocal == "" {
					wantLocal = "cgroup"
				}
				if wantShared == "" {
					wantShared = "socket_assign"
				}
				if runtime.Local.DataPlane != wantLocal || runtime.Shared.DataPlane != wantShared ||
					probe.LocalDataPlane != wantLocal || probe.SharedDataPlane != wantShared || !runtime.Shared.DefaultInterface {
					t.Fatalf("运行时与预检不一致: runtime=%+v probe=%+v", runtime, probe)
				}
				if string(config.EBPF) != before {
					t.Fatal("运行时生成修改了保存的原生配置")
				}
			})
		}
	}
}
