package httpclient

import (
	"context"
	"net"
	"net/netip"
)

// NetResolver resolves host names using the system resolver.
type NetResolver struct{}

// LookupIPAddr resolves a host to IP addresses.
func (NetResolver) LookupIPAddr(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}
