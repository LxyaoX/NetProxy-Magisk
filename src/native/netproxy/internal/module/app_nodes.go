package module

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
)

// NodeAppend 将节点加入本地分组并处理活动状态与运行时 reload。
func NodeAppend(ctx context.Context, options Options, groupID, input string, allowInsecure bool) (mutation catalog.MutationResult, err error) {
	return nodeAppend(ctx, options, groupID, "append", allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		mutationOptions.Input = input
		return catalog.AppendNode(ctx, mutationOptions)
	})
}

// NodeAppendContent 将原始内容加入本地分组，不读取客户端指定的文件路径。
func NodeAppendContent(ctx context.Context, options Options, groupID string, content []byte, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeAppend(ctx, options, groupID, "append", allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		return catalog.AppendNodeContent(ctx, mutationOptions, content)
	})
}

// NodeImport 将本地文件中的节点追加到 default 本地配置组。
func NodeImport(ctx context.Context, options Options, input string, allowInsecure bool) (mutation catalog.MutationResult, err error) {
	return nodeAppend(ctx, options, "default", "import", allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		mutationOptions.Input = input
		return catalog.AppendNode(ctx, mutationOptions)
	})
}

// NodeImportContent 将原始节点内容追加到 default 组，不读取客户端指定的文件路径。
func NodeImportContent(ctx context.Context, options Options, content []byte, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeAppend(ctx, options, "default", "import", allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		return catalog.AppendNodeContent(ctx, mutationOptions, content)
	})
}

type nodeMutationRequest struct {
	action        string
	message       string
	reference     string
	groupID       string
	ensureDefault bool
	allowInsecure bool
	groupType     string
}

func mutateNodeGroup(
	ctx context.Context,
	options Options,
	req nodeMutationRequest,
	mutate func(catalog.MutationOptions) (catalog.MutationResult, error),
) (mutation catalog.MutationResult, err error) {
	defer func() { logOperation(options, "node", "node."+req.action, req.message, mutation.Revision > 0, err) }()
	options, release, err := lockCatalogChange(ctx, options)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	defer release()

	groupID, tag := req.groupID, ""
	if req.reference != "" {
		groupID, tag, err = splitReference(req.reference)
		if err != nil {
			return catalog.MutationResult{}, err
		}
	}
	if req.ensureDefault {
		if err := ensureDefaultGroup(ctx, options); err != nil {
			return catalog.MutationResult{}, err
		}
		if groupID == "" {
			groupID = "default"
		}
	}
	groupID, err = catalog.ResolveGroup(ctx, options.CatalogRoot, groupID)
	if err != nil {
		return catalog.MutationResult{}, err
	}
	change := resourceChange{options: options, id: groupID}
	result, err := mutate(catalog.MutationOptions{
		GroupDir:      filepath.Join(options.CatalogRoot, groupID),
		GroupID:       groupID,
		Tag:           tag,
		Type:          req.groupType,
		AllowInsecure: req.allowInsecure,
		Validate:      change.validate,
	})
	return change.finish(ctx, "node", result, err)
}

func nodeAppend(ctx context.Context, options Options, groupID, action string, allowInsecure bool, appendNodes func(catalog.MutationOptions) (catalog.MutationResult, error)) (catalog.MutationResult, error) {
	message := "节点添加"
	if action == "import" {
		message = "节点导入"
	}
	return mutateNodeGroup(ctx, options, nodeMutationRequest{
		action:        action,
		message:       message,
		groupID:       groupID,
		ensureDefault: true,
		allowInsecure: allowInsecure,
		groupType:     "local",
	}, appendNodes)
}

// NodeEdit 原子替换指定分组的节点。
func NodeEdit(ctx context.Context, options Options, reference, input string, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeEdit(ctx, options, reference, allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		mutationOptions.Input = input
		return catalog.EditNode(ctx, mutationOptions)
	})
}

// NodeEditContent 使用原始内容替换指定节点，不解释设备文件路径。
func NodeEditContent(ctx context.Context, options Options, reference string, content []byte, allowInsecure bool) (catalog.MutationResult, error) {
	return nodeEdit(ctx, options, reference, allowInsecure, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		return catalog.EditNodeContent(ctx, mutationOptions, content)
	})
}

func nodeEdit(ctx context.Context, options Options, reference string, allowInsecure bool, editNode func(catalog.MutationOptions) (catalog.MutationResult, error)) (catalog.MutationResult, error) {
	return mutateNodeGroup(ctx, options, nodeMutationRequest{
		action:        "edit",
		message:       "节点编辑",
		reference:     reference,
		allowInsecure: allowInsecure,
	}, editNode)
}

// NodeRemove 删除指定资源节点。
func NodeRemove(ctx context.Context, options Options, reference string) (catalog.MutationResult, error) {
	return mutateNodeGroup(ctx, options, nodeMutationRequest{
		action:    "remove",
		message:   "节点删除",
		reference: reference,
	}, func(mutationOptions catalog.MutationOptions) (catalog.MutationResult, error) {
		return catalog.RemoveNode(ctx, mutationOptions)
	})
}

func ensureDefaultGroup(ctx context.Context, options Options) error {
	if err := os.MkdirAll(options.CatalogRoot, 0o700); err != nil {
		return err
	}
	config, err := readCatalogConfig(options)
	if err != nil {
		return err
	}
	names, err := nativeResourceTags(config)
	if err != nil {
		return err
	}
	return catalog.EnsureGroup(ctx, catalog.GroupOptions{Root: options.CatalogRoot, GroupID: "default", Name: "本地配置", Type: "local", ReservedNames: names})
}

func splitReference(reference string) (string, string, error) {
	group, tag, found := strings.Cut(reference, "/")
	if !found || group == "" || tag == "" {
		return "", "", errors.New("节点引用格式应为 <group-id>/<tag>")
	}
	return group, tag, nil
}
