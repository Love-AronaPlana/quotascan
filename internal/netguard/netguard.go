// Package netguard keeps outbound requests away from the machine itself and
// from private networks.
//
// Every address the process dials on behalf of an operator-configured URL
// passes through here. Without the guard, a base URL such as
// http://169.254.169.254 or http://127.0.0.1:8080 turns the dashboard into a
// reader for internal services, and a host name that resolves to a private
// address does the same after the check.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// BlockedIP reports whether an address must never be dialled for an
// operator-supplied URL: the loopback interface, private and link-local
// ranges, the cloud metadata address, and other ranges that cannot hold a
// public service.
func BlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		switch {
		case ip[0] == 100 && ip[1]&0xc0 == 64: // 100.64.0.0/10 carrier-grade NAT
			return true
		case ip[0] == 192 && ip[1] == 0 && ip[2] == 0: // 192.0.0.0/24
			return true
		case ip[0] == 198 && (ip[1] == 18 || ip[1] == 19): // 198.18.0.0/15 benchmarking
			return true
		case ip[0] >= 240: // reserved and broadcast
			return true
		}
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast()
}

// CheckURL refuses a URL whose host is a literal blocked address. It never
// resolves a name, so validating an account does not need DNS; a name that
// resolves to a blocked address is caught by NewTransport when the request
// actually runs.
func CheckURL(raw string, allowPrivate bool) error {
	if allowPrivate {
		return nil
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("地址不能为空")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("地址无法解析：%w", err)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if BlockedIP(ip) {
		return fmt.Errorf("地址 %s 指向本机或内网，已拒绝；确实需要时设置 QUOTASCAN_ALLOW_PRIVATE_UPSTREAM=true", host)
	}
	return nil
}

// DialFunc opens a connection to a network address.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// NewDial returns a dial function that only connects to addresses which
// passed BlockedIP. The check happens after DNS, so a name cannot be rebound
// to an internal address between validation and use. The SMTP client uses it
// directly, because it does not go through an http.Transport.
func NewDial(allowPrivate bool) DialFunc {
	base := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if allowPrivate {
		return base.DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			// An IPv4-mapped address keeps its IPv6 form in netip, and
			// BlockedIP must see the IPv4 one.
			if a := ip.Unmap(); BlockedIP(net.IP(a.AsSlice())) {
				lastErr = fmt.Errorf("拒绝连接本机或内网地址 %s", ip)
				continue
			}
			conn, err := base.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = errors.New("地址没有可用的 IP")
		}
		return nil, lastErr
	}
}

// NewTransport builds a transport that only connects to addresses which
// passed BlockedIP. Proxies are deliberately not used: they would move the
// connection away from the address that was checked.
func NewTransport(allowPrivate bool) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           NewDial(allowPrivate),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// SameHostRedirect refuses redirects that leave the configured host or change
// the scheme. Without it, Go replays the request body and headers on a 307,
// which would hand an API key or a panel password to another host.
func SameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("重定向次数过多")
	}
	first := via[0].URL
	if !strings.EqualFold(req.URL.Host, first.Host) {
		return fmt.Errorf("拒绝跳转到其他主机 %s", req.URL.Host)
	}
	if req.URL.Scheme != first.Scheme {
		return fmt.Errorf("拒绝跳转到 %s 协议", req.URL.Scheme)
	}
	return nil
}

// NewClient returns a client that uses tr with the given overall timeout and
// the redirect policy above.
func NewClient(tr *http.Transport, timeout time.Duration) *http.Client {
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: SameHostRedirect}
}
