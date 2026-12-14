package subscription

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
)

const (
	RuntimeSyncApplied            = "applied"
	RuntimeSyncNotRunning         = "not_running"
	RuntimeSyncFailed             = "failed"
	RuntimeSyncFailureMessage     = "订阅已持久化，但运行时应用失败"
	PersistedEffectFailureMessage = "订阅已持久化，但本地状态副作用失败"
)

// MarkPersistedError 在结构化错误中补充“编辑设置已保存”状态。
func MarkPersistedError(err error) error {
	if err == nil {
		return nil
	}
	var structured *Error
	if !errors.As(err, &structured) {
		return err
	}
	data := map[string]any{"persisted": true}
	switch value := structured.Data.(type) {
	case map[string]any:
		maps.Copy(data, value)
	case nil:
		// 保留仅新增的 persisted 字段。
	default:
		data["cause"] = value
	}
	return &Error{Code: structured.Code, Message: structured.Message, Data: data}
}

// RecordRuntimeSyncFailure 记录运行时应用失败，并保留 HTTP 更新成功时间。
func RecordRuntimeSyncFailure(ctx context.Context, root, groupID string, cause error, now time.Time) error {
	message := RuntimeSyncFailureMessage
	if cause != nil {
		message += ": " + cause.Error()
	}
	return updateRuntimeMetadata(ctx, root, groupID, true, message, RuntimeSyncFailed, map[string]any{
		"at": formatTime(now), "ok": false, "code": "subscription.runtime_sync_failed",
		"message": RuntimeSyncFailureMessage, "cause": errorString(cause),
	}, now)
}

// RecordPersistedEffectFailure 记录本地状态副作用失败，并保留 HTTP 更新成功时间。
func RecordPersistedEffectFailure(ctx context.Context, root, groupID string, pending bool, cause error, now time.Time) error {
	message := PersistedEffectFailureMessage
	if cause != nil {
		message += ": " + cause.Error()
	}
	state := RuntimeSyncNotRunning
	if pending {
		state = RuntimeSyncFailed
	}
	return updateRuntimeMetadata(ctx, root, groupID, pending, message, state, map[string]any{
		"at": formatTime(now), "ok": false, "code": "subscription.persisted_effect_failed",
		"message": PersistedEffectFailureMessage, "cause": errorString(cause),
	}, now)
}

// RecordRuntimeSyncSuccess 清理运行时失败状态；仅在此前确有运行时失败时追加成功历史。
func RecordRuntimeSyncSuccess(ctx context.Context, root, groupID string, now time.Time) error {
	return updateRuntimeMetadata(ctx, root, groupID, false, "", RuntimeSyncApplied, nil, now)
}

// RecordRuntimeSyncNotRunning 记录服务未运行时已确认的持久化状态，并保留未完成的运行时同步错误。
func RecordRuntimeSyncNotRunning(ctx context.Context, root, groupID string, now time.Time) error {
	if strings.TrimSpace(root) == "" || !catalog.IsValidGroupID(groupID) {
		return errors.New("订阅目录或分组无效")
	}
	releaseGroup, err := catalog.Acquire(ctx, root, groupID)
	if err != nil {
		return err
	}
	defer releaseGroup()
	releaseRoot, err := catalog.AcquireRoot(ctx, root)
	if err != nil {
		return err
	}
	defer releaseRoot()
	if err := catalog.RecoverLocked(root); err != nil {
		return err
	}
	metaPath := filepath.Join(root, groupID, "meta.json")
	metadata, err := catalog.LoadMetadataLocked(metaPath, groupID)
	if err != nil {
		return err
	}
	if metadata.RuntimeSyncState == RuntimeSyncNotRunning {
		return nil
	}
	metadata.RuntimeSyncState = RuntimeSyncNotRunning
	if !now.IsZero() {
		metadata.UpdatedAt = formatTime(now)
	}
	return catalog.SaveMetadataAtomicLocked(metaPath, metadata)
}

func updateRuntimeMetadata(ctx context.Context, root, groupID string, pending bool, lastError, state string, history map[string]any, now time.Time) error {
	if strings.TrimSpace(root) == "" || !catalog.IsValidGroupID(groupID) {
		return errors.New("订阅目录或分组无效")
	}
	releaseGroup, err := catalog.Acquire(ctx, root, groupID)
	if err != nil {
		return err
	}
	defer releaseGroup()
	releaseRoot, err := catalog.AcquireRoot(ctx, root)
	if err != nil {
		return err
	}
	defer releaseRoot()
	if err := catalog.RecoverLocked(root); err != nil {
		return err
	}
	metaPath := filepath.Join(root, groupID, "meta.json")
	metadata, err := catalog.LoadMetadataLocked(metaPath, groupID)
	if err != nil {
		return err
	}
	previousMetadata := metadata
	previousPending := metadata.RuntimeSyncPending
	previousError := metadata.LastError
	appendSuccess := history == nil && previousPending && strings.HasPrefix(previousError, RuntimeSyncFailureMessage)
	if metadata.RuntimeSyncPending != pending || metadata.LastError != lastError || metadata.RuntimeSyncState != state {
		metadata.RuntimeSyncPending = pending
		metadata.LastError = lastError
		metadata.RuntimeSyncState = state
		if !now.IsZero() {
			metadata.UpdatedAt = formatTime(now)
		}
		if err := catalog.SaveMetadataAtomicLocked(metaPath, metadata); err != nil {
			return err
		}
	}
	if appendSuccess {
		history = map[string]any{
			"at": formatTime(now), "ok": true, "code": "subscription.runtime_sync_applied",
			"message": "订阅运行时应用成功",
		}
	}
	if history != nil {
		if err := appendHistoryChecked(filepath.Join(root, groupID), history); err != nil {
			if appendSuccess {
				if restoreErr := catalog.SaveMetadataAtomicLocked(metaPath, previousMetadata); restoreErr != nil {
					return errors.Join(err, restoreErr)
				}
			}
			return err
		}
	}
	return nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func isRuntimeSyncError(message string) bool {
	message = strings.TrimSpace(message)
	return strings.HasPrefix(message, RuntimeSyncFailureMessage) || strings.HasPrefix(message, PersistedEffectFailureMessage)
}
