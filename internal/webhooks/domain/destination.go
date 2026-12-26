package domain

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// Resolver resolves host names to IP addresses.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]netip.Addr, error)
}

// ResolvedTarget is a validated destination URL and the IP to connect to.
type ResolvedTarget struct {
	URL  *url.URL
	IP   netip.Addr
	Port string
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// ValidateDestination validates scheme, host and every resolved IP to protect
// against SSRF. Private ranges are only allowed when allowPrivate is enabled
// for explicit development allowlists.
func ValidateDestination(ctx context.Context, rawURL string, resolver Resolver, allowPrivate bool) (ResolvedTarget, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return ResolvedTarget{}, fmt.Errorf("invalid destination URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && (!allowPrivate || scheme != "http") {
		return ResolvedTarget{}, fmt.Errorf("destination scheme %q is not allowed", parsed.Scheme)
	}
	if parsed.User != nil {
		return ResolvedTarget{}, fmt.Errorf("destination URL must not contain credentials")
	}
	host := parsed.Hostname()
	var ips []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{literal}
	} else {
		if resolver == nil {
			return ResolvedTarget{}, fmt.Errorf("destination resolver is required")
		}
		ips, err = resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return ResolvedTarget{}, fmt.Errorf("resolve destination: %w", err)
		}
	}
	if len(ips) == 0 {
		return ResolvedTarget{}, fmt.Errorf("destination has no addresses")
	}
	var allowed netip.Addr
	for _, ip := range ips {
		if !allowPrivate && isBlocked(ip) {
			return ResolvedTarget{}, fmt.Errorf("destination address %s is not allowed", ip)
		}
		if !allowed.IsValid() {
			allowed = ip
		}
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return ResolvedTarget{URL: parsed, IP: allowed, Port: port}, nil
}

func isBlocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() ||
		cgnatPrefix.Contains(ip)
}
