package main

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	moduleapp "github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/module"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/service"
)

func (c *cli) node(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	action := args[0]
	flags := newFlagSet("node " + action)
	allowInsecure := flags.Bool("allow-insecure", false, "跳过节点 TLS 校验")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	positionals := flags.Args()
	options := c.options
	control := service.Options{
		CatalogRoot: options.CatalogRoot, ModuleConfig: options.ModuleConfig, StateFile: options.StateFile,
		ProgressDir: options.ProgressDir, WorkerPIDFile: options.WorkerPIDFile, SingBoxPath: options.SingBoxPath,
		ServiceAddress: options.ServiceAddress, ServiceSecret: options.ServiceSecret, RequestTimeout: options.RequestTimeout,
	}
	switch action {
	case "add", "import", "edit", "remove", "show":
		if len(positionals) == 0 {
			return usageError("node 操作缺少参数")
		}
	}
	switch action {
	case "list":
		if len(positionals) > 1 {
			return usageError("node list 最多接受 1 个分组参数")
		}
		groups, err := service.ReadNodes(ctx, control, first(positionals))
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.list", Message: "节点列表", Data: groups})
		return nil
	case "show":
		if len(positionals) != 1 {
			return usageError("node show 仅接受 1 个分组参数")
		}
		return c.catalogSnapshot(ctx, positionals[0], true)
	case "get", "export":
		if len(positionals) != 1 {
			return usageError("node " + action + " 仅接受 1 个节点引用参数")
		}
		group, tag, ok := splitReference(first(positionals))
		if !ok {
			return &resultError{Code: "node.ref_invalid", Message: "节点引用格式应为 <group-id>/<tag>", Status: 2}
		}
		if action == "export" {
			exported, err := catalog.ExportGroupNode(ctx, options.CatalogRoot, group, tag)
			if err != nil {
				return err
			}
			writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.exported", Message: "节点分享链接已生成", Data: exported})
			return nil
		}
		document, err := catalog.GroupNode(ctx, options.CatalogRoot, group, tag)
		if err != nil {
			return err
		}
		content, err := provider.Marshal(ctx, document)
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.loaded", Message: "节点配置已读取", Data: jsontext.Value(content)})
	case "add":
		if len(positionals) > 2 {
			return usageError("node add 最多接受内容与分组 2 个位置参数，选项须放在位置参数之前")
		}
		group := "default"
		if len(positionals) > 1 {
			if strings.HasPrefix(positionals[1], "-") {
				return usageError("选项 " + positionals[1] + " 须放在位置参数之前")
			}
			group = positionals[1]
		}
		data, err := moduleapp.NodeAppend(ctx, options, group, positionals[0], *allowInsecure)
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.added", Message: "节点已加入本地配置", Data: data})
	case "import":
		if len(positionals) != 1 {
			return usageError("用法: netproxyctl node import <文件>")
		}
		data, err := moduleapp.NodeImport(ctx, options, positionals[0], *allowInsecure)
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.imported", Message: "文件节点已加入本地配置", Data: data})
	case "edit":
		if len(positionals) < 2 {
			return errors.New("node edit 需要节点引用和节点内容")
		}
		if len(positionals) != 2 {
			return usageError("node edit 仅接受节点引用和节点内容 2 个参数，选项须放在位置参数之前")
		}
		data, err := moduleapp.NodeEdit(ctx, options, positionals[0], positionals[1], *allowInsecure)
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.edited", Message: "节点已更新", Data: data})
	case "remove":
		if len(positionals) != 1 {
			return usageError("node remove 仅接受 1 个节点引用参数")
		}
		data, err := moduleapp.NodeRemove(ctx, options, positionals[0])
		if err != nil {
			return err
		}
		writeJSON(os.Stdout, result{Schema: 1, OK: true, Code: "node.removed", Message: "节点已删除", Data: data})
	default:
		return usageError("用法: netproxyctl node list|show|get|export|add|import|edit|remove；切换和测速使用 policy")
	}
	return nil
}
