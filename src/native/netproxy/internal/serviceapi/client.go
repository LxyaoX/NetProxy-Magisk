package serviceapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultAddress 与 DefaultSecret 是本地 sing-box Service API 的默认监听地址与凭据。
	DefaultAddress = "127.0.0.1:9090"
	DefaultSecret  = "singbox"

	methodGetVersion          = "/daemon.StartedService/GetVersion"
	methodGetStartedAt        = "/daemon.StartedService/GetStartedAt"
	methodSubscribeStatus     = "/daemon.StartedService/SubscribeStatus"
	methodGetClashModeStatus  = "/daemon.StartedService/GetClashModeStatus"
	methodSubscribeClashMode  = "/daemon.StartedService/SubscribeClashMode"
	methodSetClashMode        = "/daemon.StartedService/SetClashMode"
	methodSelectOutbound      = "/daemon.StartedService/SelectOutbound"
	methodURLTest             = "/daemon.StartedService/URLTest"
	methodSubscribeGroups     = "/daemon.StartedService/SubscribeGroups"
	methodSubscribeOutbounds  = "/daemon.StartedService/SubscribeOutbounds"
	methodCloseAllConnections = "/daemon.StartedService/CloseAllConnections"
	minimumAPIVersion         = 1
)

// Client 是 NetProxy 控制层使用的最小 Service API 客户端。
// 它只实现固定版本所需的 protobuf 消息，避免引入完整 daemon 运行时。
type Client struct {
	baseURL    string
	secret     string
	httpClient *http.Client
}

func New(address string, secret string) (*Client, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil, errors.New("Service API address is empty")
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	serverURL, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("parse Service API address: %w", err)
	}
	if serverURL.Scheme != "http" {
		return nil, fmt.Errorf("unsupported Service API scheme %q", serverURL.Scheme)
	}
	if serverURL.Host == "" {
		return nil, errors.New("Service API host is empty")
	}
	if serverURL.Path != "" && serverURL.Path != "/" {
		return nil, errors.New("Service API address must not contain a path")
	}
	// 本地 Service API 独立维护连接池，禁用环境代理与 HTTP 重定向。
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	transport.Proxy = nil
	transport.MaxIdleConnsPerHost = 8
	return &Client{
		baseURL: strings.TrimRight(serverURL.String(), "/"),
		secret:  secret,
		httpClient: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *Client) Close() error {
	c.httpClient.CloseIdleConnections()
	return nil
}

func (c *Client) invoke(ctx context.Context, method string, request any, response any) error {
	return c.invokeFrame(ctx, method, request, response, false)
}

func (c *Client) invokeFirstFrame(ctx context.Context, method string, request any, response any) error {
	return c.invokeFrame(ctx, method, request, response, true)
}

func (c *Client) invokeFrame(ctx context.Context, method string, request any, response any, firstDataFrameOnly bool) error {
	payload, err := (wireCodec{}).Marshal(request)
	if err != nil {
		return err
	}
	content, err := c.doRequest(ctx, method, payload, firstDataFrameOnly)
	if err != nil {
		return err
	}
	return (wireCodec{}).Unmarshal(content, response)
}

// Ready 检查 Service API 版本，并确认它已经绑定运行中的 sing-box 实例。
func (c *Client) Ready(ctx context.Context) (StartedAt, error) {
	version, err := c.Version(ctx)
	if err != nil {
		return StartedAt{}, fmt.Errorf("读取 Service API 版本失败: %w", err)
	}
	if version.APIVersion < minimumAPIVersion {
		return StartedAt{}, fmt.Errorf(
			"%w: 核心=%d, NetProxy 最低要求=%d",
			ErrIncompatibleVersion,
			version.APIVersion,
			minimumAPIVersion,
		)
	}
	startedAt, err := c.StartedAt(ctx)
	if err != nil {
		return StartedAt{}, err
	}
	if startedAt.UnixMilli <= 0 {
		return StartedAt{}, ErrNoActiveInstance
	}
	return startedAt, nil
}

func (c *Client) Version(ctx context.Context) (Version, error) {
	var response versionResponse
	if err := c.invoke(ctx, methodGetVersion, &emptyMessage{}, &response); err != nil {
		return Version{}, err
	}
	return Version(response), nil
}

func (c *Client) StartedAt(ctx context.Context) (StartedAt, error) {
	var response startedAtResponse
	if err := c.invoke(ctx, methodGetStartedAt, &emptyMessage{}, &response); err != nil {
		return StartedAt{}, err
	}
	return StartedAt(response), nil
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var response statusResponse
	if err := c.invokeFirstFrame(ctx, methodSubscribeStatus, &statusRequest{Interval: int64(time.Second)}, &response); err != nil {
		return Status{}, err
	}
	return Status(response), nil
}

// SubscribeStatus 同步消费每个完整快照；完整帧后 EOF 或成功 trailer 返回 nil，由调用方重连。
// consume 返回前不读取下一帧；取消会关闭响应体，但不能中断正在执行的 consume。
func (c *Client) SubscribeStatus(ctx context.Context, interval time.Duration, consume func(Status) error) error {
	if consume == nil {
		return errors.New("Service API status consumer is nil")
	}
	return c.subscribe(ctx, methodSubscribeStatus, &statusRequest{Interval: int64(interval)}, func(content []byte) error {
		var response statusResponse
		if err := (wireCodec{}).Unmarshal(content, &response); err != nil {
			return err
		}
		return consume(Status(response))
	})
}

func (c *Client) Mode(ctx context.Context) (Mode, error) {
	var response modeStatusResponse
	if err := c.invoke(ctx, methodGetClashModeStatus, &emptyMessage{}, &response); err != nil {
		return Mode{}, err
	}
	return Mode(response), nil
}

// SubscribeClashMode 消费原生模式变更流，与状态流共用取消、背压和帧校验。
func (c *Client) SubscribeClashMode(ctx context.Context, consume func(string) error) error {
	if consume == nil {
		return errors.New("Service API clash mode consumer is nil")
	}
	return c.subscribe(ctx, methodSubscribeClashMode, &emptyMessage{}, func(content []byte) error {
		var response clashModeResponse
		if err := (wireCodec{}).Unmarshal(content, &response); err != nil {
			return err
		}
		return consume(response.Mode)
	})
}

func (c *Client) SetMode(ctx context.Context, mode string) error {
	return c.invoke(ctx, methodSetClashMode, &modeRequest{Mode: mode}, &emptyMessage{})
}

func (c *Client) Select(ctx context.Context, group string, outbound string) error {
	return c.invoke(ctx, methodSelectOutbound, &selectOutboundRequest{Group: group, Outbound: outbound}, &emptyMessage{})
}

func (c *Client) URLTest(ctx context.Context, outbound string) error {
	return c.invoke(ctx, methodURLTest, &urlTestRequest{Outbound: outbound}, &emptyMessage{})
}

func (c *Client) CloseAllConnections(ctx context.Context) error {
	return c.invoke(ctx, methodCloseAllConnections, &emptyMessage{}, &emptyMessage{})
}

func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	var response groupsResponse
	if err := c.invokeFirstFrame(ctx, methodSubscribeGroups, &emptyMessage{}, &response); err != nil {
		return nil, err
	}
	return response.Groups, nil
}

// SubscribeGroups 同步消费独立的分组快照，结束、背压和取消语义与 SubscribeStatus 相同。
func (c *Client) SubscribeGroups(ctx context.Context, consume func([]Group) error) error {
	if consume == nil {
		return errors.New("Service API groups consumer is nil")
	}
	return c.subscribe(ctx, methodSubscribeGroups, &emptyMessage{}, func(content []byte) error {
		var response groupsResponse
		if err := (wireCodec{}).Unmarshal(content, &response); err != nil {
			return err
		}
		return consume(response.Groups)
	})
}

// Outbounds 返回当前 sing-box 实例注册的出站与端点快照。
func (c *Client) Outbounds(ctx context.Context) ([]GroupItem, error) {
	var response outboundsResponse
	if err := c.invokeFirstFrame(ctx, methodSubscribeOutbounds, &emptyMessage{}, &response); err != nil {
		return nil, err
	}
	return response.Outbounds, nil
}
