package hostconfig

import (
	"fmt"
	"os"
	"regexp"
)

var (
	macRe   = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}:){5}[0-9a-f]{2}\b`)
	ipv4Re  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d{1,2})?\b`)
	ipv6Re  = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}\b`)
	ifaceRe = regexp.MustCompile(`\b(?:bridge|utun|pflog|pktap|feth|awdl|anpi|vlan|gif|stf|llw|en|lo|ap)\d+\b`)
)

// pfComponent hashes the anchor after interface names, addresses, and
// MAC addresses are replaced. An empty path is unconfigured ("").
// A missing file is "absent", not an error.
func pfComponent(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "absent", nil
		}
		return "", fmt.Errorf("pf anchor %s: %w", path, err)
	}
	return sha256Hex([]byte(normalizePF(string(body)))), nil
}

func normalizePF(s string) string {
	s = macRe.ReplaceAllString(s, "<mac>")
	s = ipv6Re.ReplaceAllString(s, "<ip>")
	s = ipv4Re.ReplaceAllString(s, "<ip>")
	s = ifaceRe.ReplaceAllString(s, "<if>")
	return s
}
