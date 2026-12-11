// Package netx holds network helpers shared by the companion's outgoing
// connections (build sites, MQTT brokers, relay).
package netx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// Public DNS servers asked when the system resolver fails: some networks'
// resolvers time out or answer "no such host" for sites that exist.
var publicDNS = []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"}

var dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}

// resolverFor asks one DNS server only.
func resolverFor(server string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 2 * time.Second}
			return d.DialContext(ctx, network, server)
		},
	}
}

// lookupPublic resolves host with each public server in turn (a UDP
// "connection" always succeeds, so a dead server only shows as a timeout).
func lookupPublic(ctx context.Context, host string) ([]net.IPAddr, error) {
	var last error
	for _, server := range publicDNS {
		c, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		ips, err := resolverFor(server).LookupIPAddr(c, host)
		cancel()
		if err == nil && len(ips) > 0 {
			return ips, nil
		}
		last = err
	}
	return nil, last
}

// DialContext dials like net.Dialer, but when the host name cannot be
// resolved by the system it asks public DNS servers before giving up.
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := dialer.DialContext(ctx, network, addr)
	var dnsErr *net.DNSError
	if err == nil || !errors.As(err, &dnsErr) {
		return conn, err
	}
	host, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil || net.ParseIP(host) != nil {
		return nil, err
	}
	ips, lookupErr := lookupPublic(ctx, host)
	if lookupErr != nil || len(ips) == 0 {
		return nil, err
	}
	for _, ip := range ips {
		c, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return c, nil
		}
		err = dialErr
	}
	return nil, err
}

// Transport is an HTTP transport using DialContext.
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = DialContext
	return t
}
