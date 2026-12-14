package serviceapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
)

type retryableError struct{ error }

func (e *retryableError) Unwrap() error { return e.error }

// HTTPError exposes the status without requiring callers to log the response body.
type HTTPError struct {
	Status int
	body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("Service API HTTP %d: %s", e.Status, e.body) }

var (
	ErrIncompatibleVersion = errors.New("Service API 版本过旧")
	ErrNoActiveInstance    = errors.New("Service API has no active sing-box instance")
)

// IsRetryable 只识别临时通信和服务错误，不重试鉴权、选择目标或协议错误。
func IsRetryable(err error) bool {
	_, apiError := errors.AsType[*retryableError](err)
	_, networkError := errors.AsType[*net.OpError](err)
	return !errors.Is(err, context.Canceled) && (apiError || networkError || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF))
}

type StartedAt struct {
	UnixMilli int64 `json:"unix_milli"`
}

type Version struct {
	Version    string `json:"version"`
	APIVersion int32  `json:"api_version"`
}

type Status struct {
	Memory           uint64 `json:"memory"`
	Goroutines       int32  `json:"goroutines"`
	ConnectionsIn    int32  `json:"connections_in"`
	ConnectionsOut   int32  `json:"connections_out"`
	TrafficAvailable bool   `json:"traffic_available"`
	Uplink           int64  `json:"uplink"`
	Downlink         int64  `json:"downlink"`
	UplinkTotal      int64  `json:"uplink_total"`
	DownlinkTotal    int64  `json:"downlink_total"`
}

type Mode struct {
	Available []string `json:"available"`
	Current   string   `json:"current"`
}

type GroupItem struct {
	Tag          string `json:"tag"`
	Type         string `json:"type"`
	DisplayName  string `json:"display_name,omitempty"`
	URLTestTime  int64  `json:"url_test_time,omitzero"`
	URLTestDelay int32  `json:"url_test_delay,omitzero"`
}

type Group struct {
	Tag                  string      `json:"tag"`
	Type                 string      `json:"type"`
	Selectable           bool        `json:"selectable"`
	Selected             string      `json:"selected,omitempty"`
	Expanded             bool        `json:"expanded"`
	Items                []GroupItem `json:"items"`
	ConfiguredDefault    string      `json:"configured_default,omitempty"`
	UnavailableProviders []string    `json:"unavailable_providers,omitempty"`
}

type emptyMessage struct{}
type versionResponse Version
type startedAtResponse struct{ UnixMilli int64 }
type statusRequest struct{ Interval int64 }
type statusResponse Status
type modeStatusResponse struct {
	Available []string
	Current   string
}
type clashModeResponse struct{ Mode string }
type modeRequest struct{ Mode string }
type selectOutboundRequest struct {
	Group    string
	Outbound string
}
type urlTestRequest struct{ Outbound string }
type groupsResponse struct{ Groups []Group }
type outboundsResponse struct{ Outbounds []GroupItem }
