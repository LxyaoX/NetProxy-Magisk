package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Android 的纯 Go DNS 可能指向未监听的 loopback；直连 HTTP 请求共用备用解析。
var fallbackDNSServers = []string{
	"223.5.5.5:53",
	"119.29.29.29:53",
	"1.1.1.1:53",
	"8.8.8.8:53",
}

type ipResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

var (
	cachedHTTPResolversOnce sync.Once
	cachedHTTPResolvers     []ipResolver
)

// DialContext 为 HTTP 请求共用系统与备用 DNS 解析，保留调用方的取消和截止时间。
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	host, port, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) != nil {
		return dialer.DialContext(ctx, network, address)
	}

	addresses, err := lookupIPAddresses(ctx, host, httpResolvers())
	if err != nil {
		return nil, err
	}
	return dialHappyEyeballs(ctx, dialer, network, addresses, port)
}

func httpResolvers() []ipResolver {
	cachedHTTPResolversOnce.Do(func() {
		resolvers := make([]ipResolver, 0, 1+len(fallbackDNSServers))
		resolvers = append(resolvers, net.DefaultResolver)
		for _, server := range fallbackDNSServers {
			dnsServer := server
			resolvers = append(resolvers, &net.Resolver{
				PreferGo: true,
				Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, dnsServer)
				},
			})
		}
		cachedHTTPResolvers = resolvers
	})
	return cachedHTTPResolvers
}

func interleaveIPAddrs(addresses []net.IPAddr) []net.IPAddr {
	if len(addresses) <= 1 {
		return addresses
	}
	var primary, fallback []net.IPAddr
	firstIsV4 := addresses[0].IP.To4() != nil
	for _, addr := range addresses {
		if (addr.IP.To4() != nil) == firstIsV4 {
			primary = append(primary, addr)
		} else {
			fallback = append(fallback, addr)
		}
	}
	if len(fallback) == 0 {
		return addresses
	}
	ordered := make([]net.IPAddr, 0, len(addresses))
	for i := 0; i < len(primary) || i < len(fallback); i++ {
		if i < len(primary) {
			ordered = append(ordered, primary[i])
		}
		if i < len(fallback) {
			ordered = append(ordered, fallback[i])
		}
	}
	return ordered
}

func dialHappyEyeballs(ctx context.Context, dialer *net.Dialer, network string, addresses []net.IPAddr, port string) (net.Conn, error) {
	ordered := interleaveIPAddrs(addresses)
	if len(ordered) == 0 {
		return nil, errors.New("DNS returned no usable address")
	}
	if len(ordered) == 1 {
		return dialer.DialContext(ctx, network, net.JoinHostPort(ordered[0].String(), port))
	}

	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type dialResult struct {
		conn net.Conn
		err  error
	}
	results := make(chan dialResult)
	won := make(chan struct{})

	startDial := func(addr net.IPAddr) {
		go func() {
			conn, err := dialer.DialContext(dialCtx, network, net.JoinHostPort(addr.String(), port))
			select {
			case results <- dialResult{conn: conn, err: err}:
			case <-won:
				if conn != nil {
					_ = conn.Close()
				}
			}
		}()
	}

	const fallbackDelay = 300 * time.Millisecond
	next := 0
	inFlight := 0
	var lastError error

	startDial(ordered[next])
	next++
	inFlight++

	timer := time.NewTimer(fallbackDelay)
	defer timer.Stop()

	for inFlight > 0 {
		var timerCh <-chan time.Time
		if next < len(ordered) {
			timerCh = timer.C
		}
		select {
		case res := <-results:
			inFlight--
			if res.err == nil {
				close(won)
				cancel()
				return res.conn, nil
			}
			lastError = res.err
			if next < len(ordered) {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				startDial(ordered[next])
				next++
				inFlight++
				if next < len(ordered) {
					timer.Reset(fallbackDelay)
				}
			}
		case <-timerCh:
			startDial(ordered[next])
			next++
			inFlight++
			if next < len(ordered) {
				timer.Reset(fallbackDelay)
			}
		case <-ctx.Done():
			close(won)
			cancel()
			return nil, ctx.Err()
		}
	}
	close(won)
	if lastError == nil {
		lastError = errors.New("DNS returned no usable address")
	}
	return nil, lastError
}

func lookupIPAddresses(ctx context.Context, host string, resolvers []ipResolver) ([]net.IPAddr, error) {
	var lastError error
	for _, resolver := range resolvers {
		lookupContext, cancel := context.WithTimeout(ctx, 3*time.Second)
		addresses, err := resolver.LookupIPAddr(lookupContext, host)
		cancel()
		if err == nil && len(addresses) > 0 {
			return addresses, nil
		}
		if err != nil {
			lastError = err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if lastError == nil {
		lastError = errors.New("DNS returned no address")
	}
	return nil, fmt.Errorf("lookup %s: %w", host, lastError)
}
