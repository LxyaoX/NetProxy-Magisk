package httpapi

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/contract"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/module"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/subscription"
)

type resourceSubscriptionEdit struct {
	Name           *string            `json:"name"`
	URL            *string            `json:"url"`
	UserAgent      *string            `json:"user_agent"`
	HWID           *string            `json:"hwid"`
	CustomHeaders  *map[string]string `json:"custom_headers"`
	AutoUpdate     *bool              `json:"auto_update"`
	UpdateInterval *int64             `json:"update_interval"`
	UpdateViaProxy *string            `json:"update_via_proxy"`
	Include        *string            `json:"include"`
	Exclude        *string            `json:"exclude"`
	AllowInsecure  *bool              `json:"allow_insecure"`
	Timeout        *int64             `json:"download_timeout"`
}

func (s *Server) listSubscriptions(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	data, err := s.catalogSummaries(ctx)
	return contract.Success("subscription.list", "订阅列表", data), err
}

func (s *Server) addSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	input := resourceSubscriptionEdit{}
	if err := resourceDecode(r, &input); err != nil {
		return contract.Result{}, err
	}
	if input.URL == nil || strings.TrimSpace(*input.URL) == "" {
		return contract.Result{}, invalid("订阅 URL 不能为空")
	}
	options := module.SubscriptionOptions{
		Options: s.options, AutoUpdate: true, UpdateInterval: 86400, IntervalSource: "user", UpdateViaProxy: "auto", Timeout: 60,
	}
	if input.Name != nil {
		options.Name = *input.Name
	}
	options.URL = *input.URL
	if input.UserAgent != nil {
		options.UserAgent = *input.UserAgent
	}
	if input.HWID != nil {
		options.HWID = *input.HWID
	}
	if input.CustomHeaders != nil {
		options.Headers = *input.CustomHeaders
	}
	if input.AutoUpdate != nil {
		options.AutoUpdate = *input.AutoUpdate
	}
	if input.UpdateInterval != nil {
		options.UpdateInterval = *input.UpdateInterval
	}
	if input.UpdateViaProxy != nil {
		options.UpdateViaProxy = *input.UpdateViaProxy
	}
	if input.Include != nil {
		options.Include = *input.Include
	}
	if input.Exclude != nil {
		options.Exclude = *input.Exclude
	}
	if input.AllowInsecure != nil {
		options.AllowInsecure = *input.AllowInsecure
	}
	if input.Timeout != nil {
		options.Timeout = *input.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, resourceDownloadBudget(options.Timeout))
	defer cancel()
	data, err := module.AddSubscription(ctx, options)
	return contract.Success("subscription.added", "订阅已添加", data), err
}

func (s *Server) subscriptionMetadata(ctx context.Context, r *http.Request) (catalog.Metadata, error) {
	id := r.PathValue("id")
	if err := resourceGroupID(id, false); err != nil {
		return catalog.Metadata{}, err
	}
	data, err := catalog.PrivateMetadata(ctx, s.options.CatalogRoot, id)
	if err != nil {
		return catalog.Metadata{}, err
	}
	if data.Type != "subscription" {
		return catalog.Metadata{}, &subscription.Error{Code: "subscription.read_only", Message: "目标不是 URL 订阅"}
	}
	if data.ID != id {
		return catalog.Metadata{}, &subscription.Error{Code: "subscription.metadata_read_failed", Message: "订阅元数据 ID 与分组不一致"}
	}
	return data, nil
}

func (s *Server) showSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	query, err := resourceQuery(r, "private")
	if err != nil {
		return contract.Result{}, err
	}
	private := false
	if query.Has("private") {
		if query.Get("private") != "true" && query.Get("private") != "false" {
			return contract.Result{}, invalid("private 必须为 true 或 false")
		}
		private = query.Get("private") == "true"
	}
	if private {
		metadata, err := s.subscriptionMetadata(ctx, r)
		return contract.Success("subscription.show", "订阅详情", metadata), err
	}
	id := r.PathValue("id")
	if err := resourceGroupID(id, false); err != nil {
		return contract.Result{}, err
	}
	groups, err := catalog.Scan(ctx, catalog.ScanOptions{Root: s.options.CatalogRoot, GroupID: id, ProgressDir: s.options.ProgressDir, WithNodes: true})
	if err != nil {
		return contract.Result{}, err
	}
	if len(groups) == 0 {
		return contract.Result{}, &contract.Error{Code: "subscription.not_found", Message: "订阅不存在", HTTPStatus: http.StatusNotFound}
	}
	return contract.Success("subscription.show", "订阅详情", groups[0]), nil
}

func (s *Server) editSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	var input resourceSubscriptionEdit
	if err := resourceDecode(r, &input); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	timeout := metadata.Timeout
	if input.Timeout != nil {
		timeout = *input.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, resourceDownloadBudget(timeout))
	defer cancel()
	data, err := module.EditSubscription(ctx, s.options, metadata.ID, subscription.EditOptions{
		Name: input.Name, URL: input.URL, UserAgent: input.UserAgent, HWID: input.HWID, CustomHeaders: input.CustomHeaders,
		AutoUpdate: input.AutoUpdate, UpdateInterval: input.UpdateInterval, UpdateViaProxy: input.UpdateViaProxy,
		Include: input.Include, Exclude: input.Exclude, AllowInsecure: input.AllowInsecure, Timeout: input.Timeout,
	})
	return contract.Success("subscription.edited", "订阅设置已更新", data), err
}

func (s *Server) removeSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	if err := resourceEmptyBody(r); err != nil {
		return contract.Result{}, err
	}
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	err = module.RemoveSubscription(ctx, s.options, metadata.ID)
	return contract.Success("subscription.removed", "订阅已删除", map[string]string{"id": metadata.ID}), err
}

func (s *Server) updateSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	if err := resourceEmptyRequest(r); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, resourceDownloadBudget(metadata.Timeout))
	defer cancel()
	data, err := module.UpdateSubscription(ctx, s.options, metadata.ID)
	return contract.Success("subscription.updated", "订阅更新完成", data), err
}

func (s *Server) updateAllSubscriptions(ctx context.Context, r *http.Request) (contract.Result, error) {
	if err := resourceEmptyRequest(r); err != nil {
		return contract.Result{}, err
	}
	data, err := module.UpdateAllSubscriptions(ctx, s.options)
	return contract.Success("subscription.updated_all", "全部订阅更新完成", data), err
}

func (s *Server) subscriptionHistory(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	data, err := subscription.LoadHistory(filepath.Join(s.options.CatalogRoot, metadata.ID, "history.jsonl"))
	return contract.Success("subscription.history", "订阅更新历史", data), err
}

func (s *Server) subscriptionProgress(ctx context.Context, r *http.Request) (contract.Result, error) {
	if _, err := resourceQuery(r); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	summary, err := catalog.ReadGroupSummary(ctx, s.options.CatalogRoot, metadata.ID, s.options.ProgressDir)
	return contract.Success("subscription.progress", "订阅更新进度", map[string]any{"id": metadata.ID, "progress": summary.Progress}), err
}

func (s *Server) cancelSubscription(ctx context.Context, r *http.Request) (contract.Result, error) {
	if err := resourceEmptyRequest(r); err != nil {
		return contract.Result{}, err
	}
	metadata, err := s.subscriptionMetadata(ctx, r)
	if err != nil {
		return contract.Result{}, err
	}
	requested, err := subscription.RequestCancel(s.options.CatalogRoot, metadata.ID, s.options.ProgressDir)
	return contract.Success("subscription.cancelled", subscription.CancelMessage(requested), map[string]any{"id": metadata.ID, "requested": requested}), err
}

// 代理下载失败可再直连一次，随后仍需给校验与事务收尾保留预算。
func resourceDownloadBudget(seconds int64) time.Duration {
	if seconds <= 0 {
		seconds = 60
	}
	if seconds >= int64((resourceSubscriptionTimeout-resourceWriteTimeout)/(2*time.Second)) {
		return resourceSubscriptionTimeout
	}
	return 2*time.Duration(seconds)*time.Second + resourceWriteTimeout
}
