package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/contract"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/module"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/worker"
)

func (s *Server) listConfigs(_ context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := module.ListConfigs(s.options)
	return contract.Success("config.list", "sing-box 配置列表", data), err
}

func (s *Server) configTarget(r *http.Request) (string, error) {
	query, err := resourceQuery(r, "target")
	if err != nil {
		return "", err
	}
	target := query.Get("target")
	if target == "" {
		return "", invalid("配置目标不能为空")
	}
	if _, err := module.ResolveConfig(s.options, target); err != nil {
		return "", invalid("配置目标无效")
	}
	return target, nil
}

func (s *Server) readConfig(_ context.Context, r *http.Request) (contract.Result, error) {
	target, err := s.configTarget(r)
	if err != nil {
		return contract.Result{}, err
	}
	data, err := module.ReadConfig(s.options, target)
	return contract.Success("config.read", "配置内容", data), err
}

func (s *Server) saveConfig(ctx context.Context, r *http.Request) (contract.Result, error) {
	return s.applyConfigContent(ctx, r, false)
}

func (s *Server) validateConfig(ctx context.Context, r *http.Request) (contract.Result, error) {
	return s.applyConfigContent(ctx, r, true)
}

func (s *Server) applyConfigContent(ctx context.Context, r *http.Request, validateOnly bool) (contract.Result, error) {
	target, err := s.configTarget(r)
	if err != nil {
		return contract.Result{}, err
	}
	var input struct {
		Revision string  `json:"revision"`
		Content  *string `json:"content"`
	}
	if err := decodeRequest(r, &input); err != nil {
		return contract.Result{}, err
	}
	if strings.TrimSpace(input.Revision) == "" || input.Content == nil {
		return contract.Result{}, invalid("必须提供读取时的 revision 与 content 字符串")
	}
	revision, err := module.ApplyConfigContent(ctx, s.options, target, []byte(*input.Content), validateOnly, input.Revision)
	action := "apply"
	if validateOnly {
		action = "validate"
	}
	return contract.Success("config."+action, "配置检查通过", map[string]string{"target": target, "revision": revision}), err
}

func (s *Server) listWiFi(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := worker.SavedWiFiNetworks(ctx)
	return contract.Success("network.wifi_list", "已保存 Wi-Fi", map[string]any{"ssids": data}), err
}

func (s *Server) readAppPolicy(_ context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := module.LoadAppPolicy(s.options.InboundConfig)
	return contract.Success("app.list", "分应用代理配置", data), err
}

func (s *Server) probeEBPF(ctx context.Context, r *http.Request) (contract.Result, error) {
	input := struct {
		Mode string `json:"mode"`
		Raw  bool   `json:"raw"`
	}{Mode: "configured"}
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	if r.Body != nil && r.Body != http.NoBody {
		if err := decodeRequest(r, &input); err != nil {
			return contract.Result{}, err
		}
	}
	if !slices.Contains([]string{"configured", "all", "local", "shared"}, input.Mode) {
		return contract.Result{}, invalid("eBPF 检查模式应为 configured、all、local 或 shared")
	}
	data, err := module.ProbeEBPF(ctx, s.options, input.Mode, input.Raw)
	return contract.Success("ebpf.status", "eBPF 能力检查完成", data), err
}

func (s *Server) readLogs(_ context.Context, r *http.Request) (contract.Result, error) {
	query, err := resourceQuery(r, "kind", "lines")
	if err != nil {
		return contract.Result{}, err
	}
	kind, err := resourceLogKind(query)
	if err != nil {
		return contract.Result{}, err
	}
	lines := 200
	if query.Has("lines") {
		lines, err = strconv.Atoi(query.Get("lines"))
		if err != nil || lines <= 0 || lines > resourceMaxLogLines {
			return contract.Result{}, invalid("日志行数必须在 1 到 2000 之间")
		}
	}
	data, err := module.ReadLog(s.options, kind, lines)
	return contract.Success("logs.show", "日志内容", data), err
}

func (s *Server) clearLogs(_ context.Context, r *http.Request) (contract.Result, error) {
	if err := resourceEmptyBody(r); err != nil {
		return contract.Result{}, err
	}
	query, err := resourceQuery(r, "kind")
	if err != nil {
		return contract.Result{}, err
	}
	kind, err := resourceLogKind(query)
	if err != nil {
		return contract.Result{}, err
	}
	err = module.ClearLog(s.options, kind)
	return contract.Success("logs.cleared", "日志已清空", map[string]string{"kind": kind}), err
}

func resourceLogKind(query url.Values) (string, error) {
	kind := "service"
	if query.Has("kind") {
		kind = query.Get("kind")
	}
	if kind != "service" && kind != "core" {
		return "", invalid("日志类型应为 service 或 core")
	}
	return kind, nil
}
