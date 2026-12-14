package worker

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/subscription"
)

const (
	workerTransientRetryBase = time.Minute
	workerTransientRetryMax  = time.Hour
	workerPermanentRetryBase = 15 * time.Minute
	workerPermanentRetryMax  = 6 * time.Hour
)

// Timer 描述 Worker 调度所需的最小定时器接口。
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

// TimerFactory 创建 Worker 调度定时器；测试可以用虚拟时钟替换系统时间。
type TimerFactory func(time.Duration) Timer

// Summary 是一次调度轮次的结果。
type Summary struct {
	Updated []string `json:"updated"`
	Failed  []string `json:"failed"`
	Nearest int64    `json:"nearest"`
}

type subscriptionRetry struct {
	attempt int
	epoch   int64
}

type workerFailureKind uint8

const (
	workerFailurePermanent workerFailureKind = iota
	workerFailureTransient
)

func subscriptionSchedule(ctx context.Context, root string, now int64, retries map[string]subscriptionRetry) (catalog.ScheduleResult, error) {
	schedule, err := catalog.Schedule(ctx, root, now)
	if err != nil {
		return schedule, err
	}
	for groupID := range retries {
		if _, enabled := schedule.NextByGroup[groupID]; !enabled {
			delete(retries, groupID)
		}
	}
	if len(retries) == 0 {
		return schedule, nil
	}
	schedule.Nearest, schedule.Due = 0, schedule.Due[:0]
	for _, groupID := range slices.Sorted(maps.Keys(schedule.NextByGroup)) {
		epoch := schedule.NextByGroup[groupID]
		if retry, exists := retries[groupID]; exists {
			epoch = retry.epoch
		}
		if schedule.Nearest == 0 || epoch < schedule.Nearest {
			schedule.Nearest = epoch
		}
		if epoch <= now {
			schedule.Due = append(schedule.Due, groupID)
		}
	}
	return schedule, nil
}

type systemTimer struct {
	timer *time.Timer
}

func (timer systemTimer) C() <-chan time.Time {
	return timer.timer.C
}

func (timer systemTimer) Stop() bool {
	return timer.timer.Stop()
}

func newTimer(options Options, duration time.Duration) Timer {
	if options.NewTimer != nil {
		return options.NewTimer(duration)
	}
	return systemTimer{timer: time.NewTimer(duration)}
}

func stopTimer(timer Timer) {
	if timer == nil || timer.Stop() {
		return
	}
	select {
	case <-timer.C():
	default:
	}
}

func runDue(ctx context.Context, options Options, now time.Time, logger *log.Logger, retries map[string]subscriptionRetry) (Summary, error) {
	schedule, err := subscriptionSchedule(ctx, options.Root, now.Unix(), retries)
	if err != nil {
		return Summary{}, err
	}
	summary := Summary{Updated: []string{}, Failed: []string{}, Nearest: schedule.Nearest}
	for _, groupID := range schedule.Due {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		if logger != nil {
			logWorker(logger, "INFO", "subscription.update", "started", "自动更新到期订阅: %s", groupID)
		}
		updated, updateErr := UpdateGroup(ctx, options, groupID, now, logger)
		if updateErr != nil {
			summary.Failed = append(summary.Failed, groupID)
			if retries != nil {
				attempt := retries[groupID].attempt + 1
				delay := workerRetryDelay(attempt, classifyWorkerError(updateErr))
				retries[groupID] = subscriptionRetry{attempt: attempt, epoch: options.Now().Add(delay).Unix()}
			}
			if logger != nil {
				logWorker(logger, "ERROR", "subscription.update", "failed", "订阅更新失败: %s: %v", groupID, updateErr)
			}
			continue
		}
		delete(retries, groupID)
		summary.Updated = append(summary.Updated, groupID)
		logWorker(logger, "INFO", "subscription.update", "success", "订阅更新完成: %s，节点 %d，运行时状态 %s", groupID, updated.NodeCount, updated.RuntimeSyncState)
	}
	return summary, nil
}

func workerRetryDelay(attempt int, kind workerFailureKind) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	base, maximum := workerTransientRetryBase, workerTransientRetryMax
	if kind == workerFailurePermanent {
		base, maximum = workerPermanentRetryBase, workerPermanentRetryMax
	}
	delay := base
	for index := 1; index < attempt && delay < maximum; index++ {
		if delay > maximum/2 {
			delay = maximum
			break
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
}

func classifyWorkerError(err error) workerFailureKind {
	if err == nil {
		return workerFailurePermanent
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return workerFailureTransient
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return workerFailureTransient
	}
	if subscriptionError, ok := errors.AsType[*subscription.Error](err); ok {
		switch subscriptionError.Code {
		case "subscription.runtime_sync_failed", "subscription.busy":
			return workerFailureTransient
		case "subscription.conflict":
			return workerFailurePermanent
		case "subscription.convert_failed":
			cause := strings.ToLower(subscriptionErrorCause(subscriptionError))
			if strings.Contains(cause, "request failed") || strings.Contains(cause, "timeout") ||
				strings.Contains(cause, "connection") || strings.Contains(cause, "dns") ||
				strings.Contains(cause, "http ") {
				return workerFailureTransient
			}
			return workerFailurePermanent
		default:
			return workerFailurePermanent
		}
	}
	return workerFailurePermanent
}

func subscriptionErrorCause(value *subscription.Error) string {
	if value == nil {
		return ""
	}
	data, ok := value.Data.(map[string]any)
	if !ok {
		return ""
	}
	cause, _ := data["cause"].(string)
	return cause
}

// NextUpdate 返回下一次自动更新时间；没有自动订阅时返回 0。
func NextUpdate(ctx context.Context, root string, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now()
	}
	return nextUpdate(ctx, root, now.Unix())
}

func nextUpdate(ctx context.Context, root string, now int64) (int64, error) {
	schedule, err := catalog.Schedule(ctx, root, now)
	if err != nil {
		return 0, err
	}
	return schedule.Nearest, nil
}
