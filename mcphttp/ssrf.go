package mcphttp

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

// AllowLocalTargetsEnv permits operator-configured MCP servers on loopback or
// link-local addresses. The default refuses these destinations at dial time.
const AllowLocalTargetsEnv = "ARTEX_MCP_ALLOW_LOCAL"

var (
	alibabaMetadataIP  = net.IPv4(100, 100, 100, 200)
	awsMetadataIPv6    = net.ParseIP("fd00:ec2::254")
	googleMetadataIPv6 = net.ParseIP("fd20:ce::254")
	_, nat64Prefix, _  = net.ParseCIDR("64:ff9b::/96")
)

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	ip = canonicalDialIP(ip)
	return ip.Equal(alibabaMetadataIP) || ip.Equal(awsMetadataIPv6) ||
		ip.Equal(googleMetadataIPv6) || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func canonicalDialIP(ip net.IP) net.IP {
	if v4 := ip.To4(); v4 != nil {
		return v4
	} else if len(ip) == net.IPv6len && nat64Prefix != nil && nat64Prefix.Contains(ip) {
		return net.IPv4(ip[12], ip[13], ip[14], ip[15])
	}
	return ip
}

// checkDialAddress sees the resolved address passed to net.Dialer.Control.
// It therefore checks each DNS result, including results after redirects.
// Managed loopback is restricted to the exact IP used by ARTEX's Penelope child.
func checkDialAddress(address string, managedLoopback bool) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("mcp: invalid resolved target address %q", host)
	}
	if managedLoopback {
		if !ip.Equal(net.IPv4(127, 0, 0, 1)) {
			return fmt.Errorf("mcp: managed endpoint must dial 127.0.0.1, got %s", ip)
		}
		return nil
	}
	ip = canonicalDialIP(ip)
	// No network connection can legitimately target these addresses. Keep them
	// rejected even when the operator explicitly allows local MCP endpoints.
	if ip.IsUnspecified() || ip.IsMulticast() {
		return fmt.Errorf("mcp: refusing to dial invalid address %s", ip)
	}
	if isBlockedDialIP(ip) && !allowLocalTargets() {
		return fmt.Errorf("mcp: refusing to dial loopback/link-local address %s (set %s=1 for a local MCP server)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// mcpTransport serves both JSON-RPC and SSE. A proxy would hide the resolved MCP
// destination from the dial guard, so MCP requests connect directly.
func mcpTransport(insecure, managedLoopback bool) *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	t := base.Clone()
	t.Proxy = nil
	// A custom TLS dialer on DefaultTransport would bypass DialContext.
	t.DialTLS = nil
	t.DialTLSContext = nil
	t.DialContext = (&net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			return checkDialAddress(address, managedLoopback)
		},
	}).DialContext
	if insecure {
		config := &tls.Config{}
		if t.TLSClientConfig != nil {
			config = t.TLSClientConfig.Clone()
		}
		config.InsecureSkipVerify = true // explicit opt-out for self-signed MCP servers
		t.TLSClientConfig = config
	}
	return t
}
