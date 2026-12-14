package module

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/inbound"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/paths"
	"github.com/sagernet/sing-box/option"
)

var configSections = []string{
	"log", "dns", "ntp", "certificate", "certificate_providers",
	"http_clients", "network_namespaces", "endpoints", "inbounds", "outbounds",
	"providers", "route", "services", "experimental",
}

func configSection(target string) string {
	if section, found := strings.CutPrefix(target, "module/"); found && (section == "wifi" || section == "auto_start") {
		return section
	}
	if section, found := strings.CutPrefix(target, "inbound/"); found && (section == "backend" || section == "root_policy" || section == "app" || section == "ebpf") {
		return section
	}
	section, hasPrefix := strings.CutPrefix(target, "singbox/")
	if hasPrefix && slices.Contains(configSections, section) {
		return section
	}
	return ""
}

func prepareConfigEdit(current, replacement []byte, section, expectedRevision string) ([]byte, string, error) {
	var object map[string]jsontext.Value
	var err error
	if section != "" {
		object, err = configObject(current)
		if err != nil {
			return nil, "", err
		}
		if expectedRevision != "" {
			current, err = sectionContent(object, section)
			if err != nil {
				return nil, "", err
			}
		}
	}
	if expectedRevision != "" && configRevision(current) != expectedRevision {
		return nil, "", ErrConfigConflict
	}
	if section == "" {
		return replacement, configRevision(replacement), nil
	}
	fragment, err := configObject(replacement)
	if err != nil {
		return nil, "", err
	}
	for key := range fragment {
		if key != section {
			return nil, "", fmt.Errorf("当前编辑器只允许修改 %s，不能包含 %s", section, key)
		}
	}
	replacement, err = json.Marshal(fragment, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, "", err
	}
	if value, exists := fragment[section]; exists {
		object[section] = value
	} else {
		delete(object, section)
	}
	merged, err := json.Marshal(object, json.Deterministic(true), jsontext.WithIndent("  "))
	return merged, configRevision(replacement), err
}

func confirmedConfigBackend(ctx context.Context, options Options) (string, error) {
	state, err := ReadServiceState(options.StateFile)
	if err != nil {
		return "", err
	}
	if state.State != "ready" || state.PID <= 0 || state.CoreStartedAtMillis <= 0 ||
		state.ActiveBackend != "ebpf" ||
		configFindProcess(options.SingBoxPath, int(state.PID)) != int(state.PID) {
		return "", errors.New("无法确认旧 sing-box 实例，拒绝修复运行中的入站配置")
	}
	startedAt, err := configStartedAt(ctx, options)
	if err != nil {
		return "", fmt.Errorf("确认旧 sing-box 实例失败: %w", err)
	}
	if startedAt != state.CoreStartedAtMillis {
		return "", errors.New("sing-box 启动身份与记录不一致，拒绝修复运行中的入站配置")
	}
	return state.ActiveBackend, nil
}

func rollbackAfterCommitFailure(options Options, transaction *configApplyTransaction, commitErr error) error {
	return rollbackConfigApply(options, transaction, fmt.Errorf("提交配置事务失败: %w", commitErr))
}

func validateConfig(ctx context.Context, options Options, target, candidate string, content []byte) error {
	if !jsontext.Value(content).IsValid() {
		return errors.New("配置不是有效 JSON")
	}
	if target == "singbox/config.json" {
		if _, err := configObject(content); err != nil {
			return err
		}
		return validateSingBoxTree(ctx, options, candidate)
	}
	if strings.HasPrefix(target, "singbox/rules/local/") {
		var rules option.PlainRuleSetCompat
		if err := json.Unmarshal(content, &rules); err != nil {
			return fmt.Errorf("规则集格式无效: %w", err)
		}
		check, err := json.Marshal(map[string]any{
			"log": option.LogOptions{Disabled: true},
			"route": map[string]any{"rule_set": []map[string]string{
				{"type": "local", "tag": "netproxy-check", "format": "source", "path": candidate},
			}},
		}, json.Deterministic(true))
		if err != nil {
			return err
		}
		// 独立 check 只加载候选规则，不启动入站、不加载用户其他配置，也不下载远程规则。
		command := exec.CommandContext(ctx, options.SingBoxPath, "check", "--disable-color", "-c", "stdin")
		command.Stdin = bytes.NewReader(check)
		return runCoreCheck(ctx, command, "规则集检查失败")
	}
	return nil
}

func validateInboundTree(ctx context.Context, options Options, candidate string, content []byte, section string) error {
	if section == "backend" || section == "root_policy" || section == "app" {
		if _, err := inbound.Parse(content); err != nil {
			return err
		}
	} else if err := inbound.Validate(content, section); err != nil {
		return err
	}
	temporary, err := os.MkdirTemp("", "netproxy-inbound-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	checkOptions := options
	checkOptions.RuntimeDir = temporary
	checkOptions.InboundConfig = candidate
	return checkPreparedOptions(ctx, checkOptions)
}

func validateManagedConfig(options Options, config inbound.Config) error {
	content, err := os.ReadFile(paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return err
	}
	object, err := configObject(content)
	if err != nil {
		return err
	}
	if raw, exists := object["log"]; exists {
		var log option.LogOptions
		if err := json.Unmarshal(raw, &log); err != nil {
			return fmt.Errorf("日志配置无效: %w", err)
		}
		if log.Output != "" && log.Output != "stderr" {
			return errors.New(`log.output 必须为 "stderr"；核心日志由模块统一写入 logs/sing-box.log`)
		}
	}
	var configured []struct {
		Type string `json:"type"`
		Tag  string `json:"tag"`
	}
	if raw, exists := object["inbounds"]; exists {
		if err := json.Unmarshal(raw, &configured); err != nil {
			return err
		}
	}
	for _, entry := range configured {
		if entry.Type == "ebpf" || entry.Tag == inbound.Tag {
			return &inbound.ValidationError{Diagnostics: []inbound.Diagnostic{{Level: "error", Code: "inbound.static_conflict", Field: "inbounds", Message: "主配置不能重复定义受管 eBPF 入站或占用 netproxy-in 标签"}}}
		}
	}
	return nil
}

// validateSingBoxTree 在临时配置树中检查候选静态配置，避免直接覆盖用户正在使用的文件。
func validateSingBoxTree(ctx context.Context, options Options, candidate string) error {
	temporary, err := os.MkdirTemp("", "netproxy-config-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	if err := copyDirectory(paths.SingBoxRulesDir(options.SingBoxDir), paths.SingBoxRulesDir(temporary)); err != nil {
		return err
	}
	candidatePath := paths.SingBoxConfig(temporary)
	if err := copyFile(candidatePath, candidate, 0o600); err != nil {
		return err
	}
	checkOptions := options
	checkOptions.RuntimeDir = filepath.Join(temporary, "runtime")
	checkOptions.SingBoxDir = temporary
	return checkPreparedOptions(ctx, checkOptions)
}

func copyDirectory(source, destination string) error {
	info, err := os.Stat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("不是配置目录: %s", source)
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return copyFile(target, path, 0o600)
	})
}

func copyFile(destination, source string, mode fs.FileMode) error {
	content, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.WriteFile(destination, content, mode); err != nil {
		return err
	}
	return os.Chmod(destination, mode)
}
