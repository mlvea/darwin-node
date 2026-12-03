package hostconfig

import "regexp"

var (
	uuidRe = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	pemRe  = regexp.MustCompile(`(?i)BEGIN [A-Z ]*PRIVATE KEY|BEGIN CERTIFICATE`)
	tokRe  = regexp.MustCompile(`(?i)(token|secret|password)`)
)

func redactString(s string) string {
	if s == "" {
		return s
	}
	if pemRe.MatchString(s) || tokRe.MatchString(s) {
		return "<redacted>"
	}
	if macRe.MatchString(s) && macRe.FindString(s) == s {
		return "<mac>"
	}
	if ipv4Re.MatchString(s) || ipv6Re.MatchString(s) {
		// A string that is only an address is per-host. A longer
		// sentence is left to the pf normaliser; plist strings that
		// contain an address are replaced wholesale.
		if ipv4Re.FindString(s) == s || ipv6Re.FindString(s) == s {
			return "<ip>"
		}
		if ipv4Re.MatchString(s) || ipv6Re.MatchString(s) {
			s = ipv4Re.ReplaceAllString(s, "<ip>")
			s = ipv6Re.ReplaceAllString(s, "<ip>")
		}
	}
	if uuidRe.MatchString(s) {
		s = uuidRe.ReplaceAllString(s, "<uuid>")
	}
	return s
}
