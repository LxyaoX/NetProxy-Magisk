package inbound

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common/json/badoption"
)

const Tag = "netproxy-in"

type Config struct {
	Backend    string         `json:"backend"`
	RootPolicy string         `json:"root_policy"`
	App        AppPolicy      `json:"app"`
	EBPF       jsontext.Value `json:"ebpf"`
}

type AppPolicy struct {
	Enabled    bool     `json:"enabled"`
	Mode       string   `json:"mode"`
	ProxyApps  []string `json:"proxy_apps"`
	BypassApps []string `json:"bypass_apps"`
}

type Diagnostic struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

type ValidationError struct {
	Diagnostics []Diagnostic
}

func (e *ValidationError) Error() string {
	if len(e.Diagnostics) == 0 {
		return "入站配置无效"
	}
	return e.Diagnostics[0].Message
}

func validationError(code, field, message string) error {
	return &ValidationError{Diagnostics: []Diagnostic{{Level: "error", Code: code, Field: field, Message: message}}}
}

func Load(path string) (Config, error) {
	// 清空或删除过配置的设备不应停在“inbound 必须是 JSON 对象”上：先恢复出厂内容。
	if err := EnsureInitialized(path); err != nil {
		return Config{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(content)
}

func Parse(content []byte) (Config, error) {
	config, err := parseOuter(content)
	if err != nil {
		return Config{}, err
	}
	if err := config.validateSection(config.Backend); err != nil {
		return Config{}, err
	}
	return config, nil
}

// Validate 校验指定分区；空 section 校验受管入站。
func Validate(content []byte, section string) error {
	config, err := parseOuter(content)
	if err != nil {
		return err
	}
	if section != "" && section != "ebpf" {
		return validationError("inbound.section_invalid", "", "入站校验分区只能是 ebpf")
	}
	return config.validateSection("ebpf")
}

func parseOuter(content []byte) (Config, error) {
	fields, err := objectFields(content, "inbound")
	if err != nil {
		return Config{}, err
	}
	for _, field := range []string{"backend", "root_policy", "app", "ebpf"} {
		if _, exists := fields[field]; !exists {
			return Config{}, validationError("inbound.field_required", field, "入站配置缺少必需字段: "+field)
		}
	}
	// 旧版本保存的 tun 分区已移除，读取时直接丢弃，升级后无需手工清理。
	delete(fields, "tun")
	app, err := objectFields(fields["app"], "app")
	if err != nil {
		return Config{}, err
	}
	for _, field := range []string{"enabled", "mode", "proxy_apps", "bypass_apps"} {
		value, exists := app[field]
		if !exists || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return Config{}, validationError("inbound.field_required", "app."+field, "应用策略缺少必需字段: "+field)
		}
	}
	object, err := json.Marshal(fields, json.Deterministic(true))
	if err != nil {
		return Config{}, validationError("inbound.config_invalid", "inbound", "入站 JSON 配置无效: "+err.Error())
	}
	var config Config
	if err := json.Unmarshal(object, &config, json.RejectUnknownMembers(true)); err != nil {
		return Config{}, validationError("inbound.config_invalid", "", "入站 JSON 配置无效: "+err.Error())
	}
	if err := config.validateOuter(); err != nil {
		return Config{}, err
	}
	return config, nil
}

func objectFields(content []byte, field string) (map[string]jsontext.Value, error) {
	if len(bytes.TrimSpace(content)) == 0 || bytes.TrimSpace(content)[0] != '{' {
		return nil, validationError("inbound.object_required", field, field+" 必须是 JSON 对象")
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(content, &fields); err != nil {
		return nil, validationError("inbound.config_invalid", field, "入站 JSON 配置无效: "+err.Error())
	}
	return fields, nil
}

func (c Config) validateOuter() error {
	if c.Backend != "ebpf" {
		return validationError("inbound.backend_invalid", "backend", "入站后端只能是 ebpf")
	}
	if c.RootPolicy != "default" && c.RootPolicy != "include" && c.RootPolicy != "exclude" {
		return validationError("inbound.root_policy_invalid", "root_policy", "Root 进程策略只能是 default、include 或 exclude")
	}
	fields, err := objectFields(c.EBPF, "ebpf")
	if err != nil {
		return err
	}
	var kind, tag string
	if err := json.Unmarshal(fields["type"], &kind); err != nil {
		return validationError("inbound.type_invalid", "ebpf.type", "入站 type 必须匹配分区: ebpf")
	}
	if err := json.Unmarshal(fields["tag"], &tag); err != nil {
		return validationError("inbound.tag_invalid", "ebpf.tag", "受管入站 tag 必须为 "+Tag)
	}
	if err := validateIdentity(kind, tag, "ebpf"); err != nil {
		return err
	}
	if c.App.Mode != "blacklist" && c.App.Mode != "whitelist" {
		return validationError("inbound.app_mode_invalid", "app.mode", "分应用代理模式只能是 blacklist 或 whitelist")
	}
	for _, values := range [][]string{c.App.ProxyApps, c.App.BypassApps} {
		for _, value := range values {
			if _, err := ParsePackageRef(value); err != nil {
				return err
			}
		}
	}
	return nil
}

type ebpfInbound struct {
	Type string `json:"type"`
	Tag  string `json:"tag"`
	option.EBPFInboundOptions
}

func (c Config) EBPFOptions() (option.EBPFInboundOptions, error) {
	fields, err := objectFields(c.EBPF, "ebpf")
	if err != nil {
		return option.EBPFInboundOptions{}, err
	}
	for _, field := range []string{"local", "shared"} {
		if raw, exists := fields[field]; exists {
			if _, err := objectFields(raw, "ebpf."+field); err != nil {
				return option.EBPFInboundOptions{}, err
			}
		}
	}
	var native ebpfInbound
	if err := unmarshalNative(c.EBPF, &native); err != nil {
		return option.EBPFInboundOptions{}, validationError("inbound.native_invalid", "ebpf", "eBPF 原生配置无效: "+err.Error())
	}
	if err := validateIdentity(native.Type, native.Tag, "ebpf"); err != nil {
		return option.EBPFInboundOptions{}, err
	}
	if err := validateEBPF(native.EBPFInboundOptions); err != nil {
		return option.EBPFInboundOptions{}, err
	}
	return native.EBPFInboundOptions, nil
}

func validateIdentity(kind, tag, section string) error {
	if kind != section {
		return validationError("inbound.type_invalid", section+".type", "入站 type 必须匹配分区: "+section)
	}
	if tag != Tag {
		return validationError("inbound.tag_invalid", section+".tag", "受管入站 tag 必须为 "+Tag)
	}
	return nil
}

func (c Config) validateSection(section string) error {
	if section != "" && section != "ebpf" {
		return validationError("inbound.section_invalid", "", "入站校验分区只能是 ebpf")
	}
	native, err := c.EBPFOptions()
	if err != nil {
		return err
	}
	local, _ := native.EffectiveEnablement()
	if !local {
		return nil
	}
	if err := c.validateRootUsers(native.Local.IncludeAndroidUser); err != nil {
		return err
	}
	if c.App.Enabled {
		return validateAppFilters(native.Local.IncludeAndroidUser, native.Local.IncludePackage, native.Local.ExcludePackage)
	}
	return nil
}

func (c Config) validateRootUsers(users []int) error {
	if c.RootPolicy == "include" && len(users) > 0 && !slices.Contains(users, 0) {
		return validationError("inbound.root_user_conflict", "root_policy", "接管 Root 进程需在原生 include_android_user 中包含 Android 用户 0")
	}
	return nil
}

func unmarshalNative(content []byte, value any) error {
	return json.Unmarshal(content, value, json.RejectUnknownMembers(true), json.WithUnmarshalers(nativeUnmarshalers))
}

func marshalNative(value any) ([]byte, error) {
	// 上游 omitempty 按 Go 零值省略自定义标量；v2 默认按编码后的 JSON 判断，会凭空输出零值 mark 等字段。
	return json.Marshal(value, json.Deterministic(true), json.OmitZeroStructFields(true), json.WithMarshalers(nativeMarshalers))
}

// Listable 的上下文方法不属于标准 JSON v2 接口；适配时仍由 v2 严格解码每个元素。
var nativeUnmarshalers *json.Unmarshalers

func init() {
	nativeUnmarshalers = json.JoinUnmarshalers(
		json.UnmarshalFunc(func(content []byte, value *option.NetworkList) error {
			var networks badoption.Listable[string]
			if err := unmarshalNative(content, &networks); err != nil {
				return err
			}
			for _, network := range networks {
				if network != "tcp" && network != "udp" {
					return validationError("ebpf.network_invalid", "ebpf.network", "代理协议只能是 tcp 或 udp")
				}
			}
			slices.Sort(networks)
			*value = option.NetworkList(strings.Join(slices.Compact(networks), "\n"))
			return nil
		}),
		listUnmarshaler[string](), listUnmarshaler[uint32](), listUnmarshaler[uint16](),
		listUnmarshaler[int](), listUnmarshaler[netip.Prefix](), listUnmarshaler[netip.Addr](),
	)
}

var nativeMarshalers = json.JoinMarshalers(
	json.MarshalFunc(func(value option.NetworkList) ([]byte, error) {
		return json.Marshal(value.Build(), json.Deterministic(true))
	}),
	listMarshaler[string](), listMarshaler[uint32](), listMarshaler[uint16](),
	listMarshaler[int](), listMarshaler[netip.Prefix](), listMarshaler[netip.Addr](),
)

func listUnmarshaler[T any]() *json.Unmarshalers {
	return json.UnmarshalFunc(func(content []byte, value *badoption.Listable[T]) error {
		if len(bytes.TrimSpace(content)) > 0 && bytes.TrimSpace(content)[0] == '[' {
			return json.Unmarshal(content, (*[]T)(value), json.RejectUnknownMembers(true), json.WithUnmarshalers(nativeUnmarshalers))
		}
		if bytes.Equal(bytes.TrimSpace(content), []byte("null")) {
			*value = nil
			return nil
		}
		var item T
		if err := json.Unmarshal(content, &item, json.RejectUnknownMembers(true), json.WithUnmarshalers(nativeUnmarshalers)); err != nil {
			return err
		}
		*value = []T{item}
		return nil
	})
}

func listMarshaler[T any]() *json.Marshalers {
	return json.MarshalFunc(func(value badoption.Listable[T]) ([]byte, error) {
		return json.Marshal([]T(value), json.Deterministic(true))
	})
}
