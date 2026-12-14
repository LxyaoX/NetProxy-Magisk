package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

const maxSubscriptionSize = 20 << 20

// 订阅服务普遍按 User-Agent 白名单决定是否返回 Subscription-Userinfo、
// Profile-Title 等扩展响应头，自定义 UA 会被静默忽略（响应 200 但无这些头）。
// 本模块内核即 sing-box，故使用该标识：既如实描述客户端，也在白名单内。
// 不带内核版本号，避免内核升级后 UA 失真。
const defaultUserAgent = "sing-box"

type Request struct {
	URL           string
	UserAgent     string
	HWID          string
	Headers       map[string]string
	ETag          string
	LastModified  string
	ProxyURL      string
	AllowInsecure bool
	Timeout       time.Duration
}

// RedirectError 表示订阅重定向违反了下载安全策略。
type RedirectError struct {
	Reason string
}

func (e *RedirectError) Error() string {
	if e == nil || e.Reason == "" {
		return "subscription redirect rejected"
	}
	return "subscription redirect rejected: " + e.Reason
}

type Usage struct {
	Upload   *int64 `json:"upload,omitempty"`
	Download *int64 `json:"download,omitempty"`
	Total    *int64 `json:"total,omitempty"`
	Expire   *int64 `json:"expire,omitempty"`
}

type Metadata struct {
	StatusCode            int                   `json:"status_code"`
	NotModified           bool                  `json:"not_modified"`
	ETag                  string                `json:"etag,omitempty"`
	LastModified          string                `json:"last_modified,omitempty"`
	ContentDisposition    string                `json:"content_disposition,omitempty"`
	FileName              string                `json:"file_name,omitempty"`
	ProfileTitle          string                `json:"profile_title,omitempty"`
	ProfileWebPageURL     string                `json:"profile_web_page_url,omitempty"`
	UpdateIntervalSeconds *int64                `json:"update_interval_seconds,omitempty"`
	Usage                 *Usage                `json:"usage,omitempty"`
	Diagnostics           []provider.Diagnostic `json:"diagnostics,omitempty"`
}

type Response struct {
	Body     []byte
	Metadata Metadata
}

func Subscription(ctx context.Context, request Request) (Response, error) {
	rawURL := strings.TrimSpace(request.URL)
	if rawURL == "" {
		return Response{}, errors.New("subscription URL is required")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil || !isHTTPSubscriptionScheme(parsedURL.Scheme) || parsedURL.Hostname() == "" {
		return Response{}, errors.New("invalid subscription URL")
	}
	if request.Timeout <= 0 {
		request.Timeout = 60 * time.Second
	}
	if request.UserAgent == "" {
		request.UserAgent = defaultUserAgent
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: request.Timeout,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: request.AllowInsecure, // Explicit user option.
		},
	}
	defer transport.CloseIdleConnections()
	if rawProxy := strings.TrimSpace(request.ProxyURL); rawProxy != "" {
		proxyURL, err := url.Parse(rawProxy)
		if err != nil || !isAllowedProxyScheme(proxyURL.Scheme) || proxyURL.Hostname() == "" {
			return Response{}, errors.New("invalid proxy URL")
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       request.Timeout,
		CheckRedirect: checkSubscriptionRedirect,
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return Response{}, errors.New("invalid subscription URL")
	}
	httpRequest.Header.Set("User-Agent", request.UserAgent)
	httpRequest.Header.Set("Accept", "*/*")
	if request.HWID != "" {
		httpRequest.Header.Set("X-HWID", request.HWID)
	}
	for key, value := range request.Headers {
		if !allowedCustomHeader(key) {
			return Response{}, fmt.Errorf("custom header %q is managed by NetProxy", key)
		}
		httpRequest.Header.Set(key, value)
	}
	if request.ETag != "" {
		httpRequest.Header.Set("If-None-Match", request.ETag)
	}
	if request.LastModified != "" {
		httpRequest.Header.Set("If-Modified-Since", request.LastModified)
	}

	httpResponse, err := client.Do(httpRequest)
	if err != nil {
		if urlError, ok := errors.AsType[*url.Error](err); ok {
			return Response{}, fmt.Errorf("subscription request failed: %w", urlError.Err)
		}
		return Response{}, errors.New("subscription request failed")
	}
	defer httpResponse.Body.Close()
	metadata := parseMetadata(httpResponse)
	if httpResponse.StatusCode == http.StatusNotModified {
		metadata.NotModified = true
		return Response{Metadata: metadata}, nil
	}
	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		return Response{Metadata: metadata}, fmt.Errorf("subscription request failed: HTTP %d", httpResponse.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(httpResponse.Body, maxSubscriptionSize+1))
	if err != nil {
		return Response{Metadata: metadata}, err
	}
	if len(body) > maxSubscriptionSize {
		return Response{Metadata: metadata}, fmt.Errorf("subscription content exceeds %d bytes", maxSubscriptionSize)
	}
	return Response{Body: body, Metadata: metadata}, nil
}

func checkSubscriptionRedirect(request *http.Request, via []*http.Request) error {
	if request == nil || request.URL == nil {
		return &RedirectError{Reason: "重定向目标无效"}
	}
	if !isHTTPSubscriptionScheme(request.URL.Scheme) {
		return &RedirectError{Reason: "重定向目标协议不受支持"}
	}
	if len(via) >= 10 {
		return &RedirectError{Reason: "重定向次数超过限制"}
	}
	if len(via) == 0 {
		return nil
	}
	previous := via[len(via)-1]
	if previous == nil || previous.URL == nil {
		return &RedirectError{Reason: "重定向来源无效"}
	}
	if strings.EqualFold(previous.URL.Scheme, "https") && strings.EqualFold(request.URL.Scheme, "http") {
		return &RedirectError{Reason: "禁止 HTTPS 降级到 HTTP"}
	}
	// net/http 每一跳都可能从初始请求复制 Header，跨域后的同源跳转也必须清除。
	for _, source := range via {
		if source == nil || !sameSubscriptionOrigin(source.URL, request.URL) {
			stripRedirectHeaders(request)
			break
		}
	}
	return nil
}

func isHTTPSubscriptionScheme(scheme string) bool {
	return strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
}

func isAllowedProxyScheme(scheme string) bool {
	switch strings.ToLower(scheme) {
	case "http", "https", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func sameSubscriptionOrigin(first, second *url.URL) bool {
	if first == nil || second == nil {
		return false
	}
	return strings.EqualFold(first.Scheme, second.Scheme) &&
		strings.EqualFold(first.Hostname(), second.Hostname()) &&
		subscriptionPort(first) == subscriptionPort(second)
}

func subscriptionPort(value *url.URL) string {
	if port := value.Port(); port != "" {
		return port
	}
	switch strings.ToLower(value.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func stripRedirectHeaders(request *http.Request) {
	for key := range request.Header {
		switch strings.ToLower(key) {
		case "user-agent", "accept", "if-none-match", "if-modified-since":
			continue
		default:
			delete(request.Header, key)
		}
	}
}
