package sidecar

import (
	"net"
	"strings"
)

// RoutableIP is an address a sidecar probe may dial.
// Loopback, unspecified, link-local, and multicast belong to the node
// (or to cloud metadata), not to a container on its bridge.
func RoutableIP(s string) (string, bool) {
	raw := strings.TrimSpace(s)
	raw = strings.Trim(raw, "[]")
	ip := net.ParseIP(raw)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return "", false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String(), true
	}
	return ip.String(), true
}
