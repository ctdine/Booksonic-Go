package server

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies lists the addresses allowed to report a visitor's address in
// the X-Forwarded-For header.
type TrustedProxies []netip.Prefix

// ParseTrustedProxies reads a comma-separated list of IP addresses and CIDR
// ranges. An empty string means no proxy is trusted.
func ParseTrustedProxies(value string) (TrustedProxies, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var proxies TrustedProxies
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		var prefix netip.Prefix
		if strings.Contains(entry, "/") {
			parsed, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy range %q: %w", entry, err)
			}
			prefix = parsed.Masked()
		} else {
			address, err := netip.ParseAddr(entry)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy address %q: %w", entry, err)
			}
			if address.Zone() != "" {
				return nil, fmt.Errorf("trusted proxy address %q must not have a zone", entry)
			}
			address = address.Unmap()
			prefix = netip.PrefixFrom(address, address.BitLen())
		}
		if prefix.Bits() == 0 {
			return nil, errors.New("trusted proxies must not include every address")
		}
		if prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("write trusted proxy range %q as an IPv4 range", entry)
		}
		proxies = append(proxies, prefix)
	}
	return proxies, nil
}

func (p TrustedProxies) trusts(address netip.Addr) bool {
	for _, prefix := range p {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// Handler passes requests to next with RemoteAddr set to the visitor's address
// when the request came through trusted proxies.
func (p TrustedProxies) Handler(next http.Handler) http.Handler {
	if len(p) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if visitor, ok := p.visitor(r); ok {
			copied := *r
			copied.RemoteAddr = net.JoinHostPort(visitor.String(), "0")
			r = &copied
		}
		next.ServeHTTP(w, r)
	})
}

// visitor reports false when the direct connection is not from a trusted proxy.
func (p TrustedProxies) visitor(r *http.Request) (netip.Addr, bool) {
	current, ok := parseHop(r.RemoteAddr)
	if !ok || !p.trusts(current) {
		return netip.Addr{}, false
	}
	// Each proxy appends the address it saw, so only the entries to the right
	// of the first untrusted address can be believed.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseHop(strings.TrimSpace(hops[i]))
		if !ok {
			break
		}
		current = hop
		if !p.trusts(current) {
			break
		}
	}
	return current, true
}

// parseHop accepts an IP address with or without a port.
func parseHop(value string) (netip.Addr, bool) {
	address, err := netip.ParseAddr(value)
	if err != nil {
		withPort, portErr := netip.ParseAddrPort(value)
		if portErr != nil {
			return netip.Addr{}, false
		}
		address = withPort.Addr()
	}
	return address.Unmap().WithZone(""), true
}
