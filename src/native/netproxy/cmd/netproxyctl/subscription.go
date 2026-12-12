package main

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleapp "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/module"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/subscription"
)

func (c *cli) subscription(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("缺少 sub 操作")
	}
	action := args[0]
	flags := newFlagSet("sub")
	name := flags.String("name", "", "订阅名称")
	urlValue := flags.String("url", "", "订阅 URL")
	userAgent := flags.String("user-agent", "", "订阅 User-Agent")
	hwid := flags.String("hwid", "", "订阅 HWID")
	headersFile := flags.String("headers-file", "", "请求头 JSON 文件")
	interval := flags.String("interval", "24h", "更新周期")
	autoUpdate := flags.Bool("auto-update", true, "自动更新")
	viaProxy := flags.String("via-proxy", "auto", "更新代理模式")
	include := flags.String("include", "", "节点包含表达式")
	exclude := flags.String("exclude", "", "节点排除表达式")
	allowInsecure := flags.Bool("allow-insecure", false, "跳过 TLS 校验")
	timeout := flags.Int64("download-timeout", 60, "下载超时秒数")
	private := flags.Bool("private", false, "返回订阅私有设置")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	options := c.options
	positionals := flags.Args()
	if action == "list" {
		if len(positionals) != 0 {
			return usageError("sub list 不接受额外参数")
		}
		groups, err := catalog.Scan(ctx, catalog.ScanOptions{Root: options.CatalogRoot, Type: "subscription", ProgressDir: options.ProgressDir, WithNodes: false})
		if err != nil {
			return err
		}
		data := make([]catalog.GroupSummary, 0, len(groups))
		for _, group := range groups {
			data = append(data, group.Group)
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.list", Message: "订阅列表", Data: data})
		return nil
	}
	if action == "add" {
		if len(positionals) > 2 || (*urlValue != "" && len(positionals) > 0) {
			return usageError("sub add 参数过多，选项须放在位置参数之前")
		}
		if len(positionals) > 0 && *urlValue == "" {
			*urlValue = positionals[len(positionals)-1]
			if len(positionals) > 1 && *name == "" {
				*name = positionals[0]
			}
		}
		if *urlValue == "" {
			return errors.New("sub add 需要 URL")
		}
		seconds, err := catalog.DurationToSeconds(*interval)
		if err != nil {
			return err
		}
		headers, err := readHeadersJSONFile(*headersFile)
		if err != nil {
			return err
		}
		updated, err := moduleapp.AddSubscription(ctx, moduleapp.SubscriptionOptions{Options: options, Name: *name, URL: *urlValue, UserAgent: *userAgent, HWID: *hwid, Headers: headers, AutoUpdate: *autoUpdate, UpdateInterval: seconds, IntervalSource: "user", UpdateViaProxy: *viaProxy, Include: *include, Exclude: *exclude, AllowInsecure: *allowInsecure, Timeout: *timeout})
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.added", Message: "订阅已添加", Data: updated})
		return nil
	}
	if action == "update" {
		if len(positionals) == 0 {
			return errors.New("sub update 需要订阅")
		}
		if len(positionals) != 1 {
			return usageError("sub update 仅接受 1 个订阅参数")
		}
		updated, err := moduleapp.UpdateSubscription(ctx, options, positionals[0])
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.updated", Message: "订阅更新完成", Data: updated})
		return nil
	}
	if action == "edit" {
		if len(positionals) == 0 {
			return errors.New("sub edit 需要订阅")
		}
		if len(positionals) != 1 {
			return usageError("sub edit 仅接受 1 个订阅参数，选项（如 --url/--name）须放在订阅 ID 之前")
		}
		var headers *map[string]string
		if *headersFile != "" {
			value, err := readHeadersJSONFile(*headersFile)
			if err != nil {
				return err
			}
			headers = &value
		}
		setFlags := visitedFlags(flags)
		var intervalSeconds *int64
		if setFlags["interval"] {
			value, err := catalog.DurationToSeconds(*interval)
			if err != nil {
				return err
			}
			intervalSeconds = &value
		}
		edit := subscription.EditOptions{Now: time.Now(), CustomHeaders: headers}
		if setFlags["name"] {
			edit.Name = name
		}
		if setFlags["url"] {
			edit.URL = urlValue
		}
		if setFlags["user-agent"] {
			edit.UserAgent = userAgent
		}
		if setFlags["hwid"] {
			edit.HWID = hwid
		}
		if setFlags["auto-update"] {
			edit.AutoUpdate = autoUpdate
		}
		if intervalSeconds != nil {
			edit.UpdateInterval = intervalSeconds
		}
		if setFlags["via-proxy"] {
			edit.UpdateViaProxy = viaProxy
		}
		if setFlags["include"] {
			edit.Include = include
		}
		if setFlags["exclude"] {
			edit.Exclude = exclude
		}
		if setFlags["allow-insecure"] {
			edit.AllowInsecure = allowInsecure
		}
		if setFlags["download-timeout"] {
			edit.Timeout = timeout
		}
		edited, err := moduleapp.EditSubscription(ctx, options, positionals[0], edit)
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.edited", Message: "订阅设置已更新", Data: edited})
		return nil
	}
	if action == "update-all" {
		if len(positionals) != 0 {
			return usageError("sub update-all 不接受额外参数")
		}
		summary, err := moduleapp.UpdateAllSubscriptions(ctx, options)
		if err != nil {
			return err
		}
		if len(summary.Failed) > 0 {
			return &resultError{Code: "subscription.update_partial_failed", Message: "部分订阅更新失败", Data: summary}
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.updated_all", Message: "全部订阅更新完成", Data: summary})
		return nil
	}
	if action == "remove" {
		if len(positionals) == 0 {
			return errors.New("sub remove 需要订阅")
		}
		if len(positionals) != 1 {
			return usageError("sub remove <资源 ID>")
		}
		if err := moduleapp.RemoveSubscription(ctx, options, positionals[0]); err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.removed", Message: "订阅已删除", Data: map[string]string{"id": positionals[0]}})
		return nil
	}
	if action == "cancel" {
		if len(positionals) == 0 {
			return errors.New("sub cancel 需要订阅")
		}
		if len(positionals) != 1 {
			return usageError("sub cancel 仅接受 1 个订阅参数")
		}
		id, err := catalog.ResolveGroup(ctx, options.CatalogRoot, positionals[0])
		if err != nil {
			return err
		}
		if _, err := subscription.RequestCancel(options.CatalogRoot, id, options.ProgressDir); err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.cancelled", Message: "已请求取消订阅更新", Data: map[string]string{"id": id}})
		return nil
	}
	if action == "show" || action == "history" {
		if len(positionals) == 0 {
			return errors.New("sub 操作需要订阅")
		}
		id, err := catalog.ResolveGroup(ctx, options.CatalogRoot, positionals[0])
		if err != nil {
			return err
		}
		if action == "history" {
			data, err := subscription.LoadHistory(filepath.Join(options.CatalogRoot, id, "history.jsonl"))
			if err != nil {
				return err
			}
			writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.history", Message: "订阅更新历史", Data: data})
			return nil
		}
		if *private || (len(positionals) > 1 && positionals[1] == "--private") {
			data, err := catalog.PrivateMetadata(ctx, options.CatalogRoot, id)
			if err != nil {
				return err
			}
			writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.show", Message: "订阅详情", Data: data})
			return nil
		}
		groups, err := catalog.Scan(ctx, catalog.ScanOptions{Root: options.CatalogRoot, GroupID: id, ProgressDir: options.ProgressDir, WithNodes: true})
		if err != nil || len(groups) == 0 {
			if err != nil {
				return err
			}
			return errors.New("订阅不存在")
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "subscription.show", Message: "订阅详情", Data: groups[0]})
		return nil
	}
	return usageError(fmt.Sprintf("未知 sub 操作 %q", action))
}

func readHeadersJSONFile(path string) (map[string]string, error) {
	headers := map[string]string{}
	if path == "" {
		return headers, nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(content, &headers); err != nil {
		return nil, err
	}
	return headers, nil
}

func visitedFlags(flags *flag.FlagSet) map[string]bool {
	visited := make(map[string]bool)
	flags.Visit(func(current *flag.Flag) {
		visited[current.Name] = true
	})
	return visited
}

func flagWasSet(flags *flag.FlagSet, name string) bool {
	found := false
	flags.Visit(func(value *flag.Flag) {
		if value.Name == name {
			found = true
		}
	})
	return found
}
