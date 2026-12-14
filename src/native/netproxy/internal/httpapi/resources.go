package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/contract"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/module"
)

const (
	resourceReadTimeout         = 30 * time.Second
	resourceWriteTimeout        = 120 * time.Second
	resourceSubscriptionTimeout = 10 * time.Minute
	resourceMaxLogLines         = 2000
)

func (s *Server) registerResources() {
	s.route("GET /api/v1/service", resourceReadTimeout, false, s.readService)
	for _, action := range []string{"start", "stop", "restart", "reload", "check"} {
		s.route("POST /api/v1/service/"+action, resourceWriteTimeout, action != "stop", func(ctx context.Context, r *http.Request) (contract.Result, error) {
			if err := resourceEmptyRequest(r); err != nil {
				return contract.Result{}, err
			}
			data, err := module.ManageService(ctx, s.options, action)
			return contract.Success("service."+action, "服务操作完成", data), err
		})
	}
	s.route("GET /api/v1/catalog", resourceReadTimeout, false, s.readCatalog)
	s.route("GET /api/v1/policy-groups", resourceReadTimeout, false, s.readPolicyGroups)
	s.route("POST /api/v1/policy-groups/select", resourceWriteTimeout, false, s.selectPolicyGroup)
	s.route("POST /api/v1/policy-groups/delay", resourceWriteTimeout, true, s.requestPolicyDelay)
	s.route("GET /api/v1/nodes", resourceReadTimeout, false, s.readNodes)
	s.route("GET /api/v1/nodes/get", resourceReadTimeout, false, s.readNode)
	s.route("GET /api/v1/nodes/export", resourceReadTimeout, false, s.exportNode)
	s.route("POST /api/v1/nodes", resourceWriteTimeout, true, s.addNode)
	s.route("PUT /api/v1/nodes", resourceWriteTimeout, true, s.editNode)
	s.route("DELETE /api/v1/nodes", resourceWriteTimeout, true, s.removeNode)
	s.route("POST /api/v1/nodes/import", resourceWriteTimeout, true, s.importNodes)
	s.route("GET /api/v1/mode", resourceReadTimeout, false, s.readMode)
	s.route("PUT /api/v1/mode", resourceWriteTimeout, true, s.saveMode)
	s.route("GET /api/v1/subscriptions", resourceReadTimeout, false, s.listSubscriptions)
	s.route("POST /api/v1/subscriptions", resourceSubscriptionTimeout, true, s.addSubscription)
	s.route("GET /api/v1/subscriptions/{id}", resourceReadTimeout, false, s.showSubscription)
	s.route("PUT /api/v1/subscriptions/{id}", resourceSubscriptionTimeout, true, s.editSubscription)
	s.route("DELETE /api/v1/subscriptions/{id}", resourceWriteTimeout, true, s.removeSubscription)
	s.route("POST /api/v1/subscriptions/{id}/update", resourceSubscriptionTimeout, true, s.updateSubscription)
	s.route("POST /api/v1/subscriptions/update-all", resourceSubscriptionTimeout, true, s.updateAllSubscriptions)
	s.route("GET /api/v1/subscriptions/{id}/history", resourceReadTimeout, false, s.subscriptionHistory)
	s.route("GET /api/v1/subscriptions/{id}/progress", resourceReadTimeout, false, s.subscriptionProgress)
	s.route("POST /api/v1/subscriptions/{id}/cancel", resourceReadTimeout, false, s.cancelSubscription)
	s.route("GET /api/v1/configs", resourceReadTimeout, false, s.listConfigs)
	s.route("GET /api/v1/config", resourceReadTimeout, false, s.readConfig)
	s.route("PUT /api/v1/config", resourceWriteTimeout, true, s.saveConfig)
	s.route("POST /api/v1/config/validate", resourceWriteTimeout, true, s.validateConfig)
	s.route("GET /api/v1/network/wifi-list", resourceReadTimeout, false, s.listWiFi)
	s.route("GET /api/v1/app-policy", resourceReadTimeout, false, s.readAppPolicy)
	s.route("POST /api/v1/diagnostics/ebpf", resourceWriteTimeout, true, s.probeEBPF)
	s.route("GET /api/v1/logs", resourceReadTimeout, false, s.readLogs)
	s.route("DELETE /api/v1/logs", resourceReadTimeout, false, s.clearLogs)
}

func (s *Server) readService(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := module.ManageService(ctx, s.options, "status")
	return contract.Success("service.status", "服务状态", data.Status), err
}

func (s *Server) catalogSummaries(ctx context.Context) ([]catalog.GroupSummary, error) {
	groups, err := catalog.Scan(ctx, catalog.ScanOptions{
		Root: s.options.CatalogRoot, Type: "all", ProgressDir: s.options.ProgressDir,
	})
	if err != nil {
		return nil, err
	}
	data := make([]catalog.GroupSummary, 0, len(groups))
	for _, group := range groups {
		data = append(data, group.Group)
	}
	return data, nil
}

func (s *Server) readCatalog(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := s.catalogSummaries(ctx)
	return contract.Success("catalog.groups", "Catalog 分组快照", data), err
}

func (s *Server) readMode(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := module.ReadMode(ctx, s.options)
	return contract.Success("mode.current", "当前出站模式", data), err
}

func (s *Server) saveMode(ctx context.Context, r *http.Request) (contract.Result, error) {
	var input struct {
		Mode string `json:"mode"`
	}
	if err := resourceDecode(r, &input); err != nil {
		return contract.Result{}, err
	}
	if strings.TrimSpace(input.Mode) == "" {
		return contract.Result{}, invalid("出站模式不能为空")
	}
	data, err := module.ApplyMode(ctx, s.options, input.Mode)
	return contract.Success("mode.changed", "默认出站模式已保存", data), err
}
