package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
)

// publicTransport only connects to public addresses. It must be used to fetch
// URLs that come from events or visitors, so they can't be used to reach things
// in our internal network. The check happens on the resolved address right
// before connecting, so names that point to internal addresses don't get through.
var publicTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // otherwise we would only see the address of the proxy
	t.DialContext = publicDialer().DialContext
	return t
}()

func publicDialer() *net.Dialer {
	return &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			addr, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if !isPublicAddr(addr.Addr()) {
				return fmt.Errorf("%s is not a public address", addr.Addr())
			}
			return nil
		},
	}
}

var publicHTTPClient = &http.Client{Transport: publicTransport}

// newRelayTransport is like publicTransport, but also connects to the given relays
// wherever they are, as our own configuration may have some in the internal network.
func newRelayTransport(configured []string) *http.Transport {
	allowed := make(map[string]struct{})
	for _, relay := range configured {
		u, err := url.Parse(nostr.NormalizeURL(relay))
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = "443"
			if u.Scheme == "ws" {
				port = "80"
			}
		}
		allowed[net.JoinHostPort(u.Hostname(), port)] = struct{}{}
	}

	public := publicDialer()
	internal := &net.Dialer{Timeout: public.Timeout, KeepAlive: public.KeepAlive}

	t := publicTransport.Clone()
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if _, ok := allowed[address]; ok {
			return internal.DialContext(ctx, network, address)
		}
		return public.DialContext(ctx, network, address)
	}
	return t
}

// ranges that netip doesn't tell apart from public ones
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT, used internally by some clouds
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fec0::/10"),
	// these embed an IPv4 address, which could be an internal one
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
