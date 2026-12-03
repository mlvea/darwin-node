package hostconfig

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// sensitiveFlags are ProgramArguments whose next value is per-host.
var sensitiveFlags = map[string]struct{}{
	"nodename": {}, "provider-id": {}, "bridge-interface": {},
	"cache-dir": {}, "kubeconfig": {}, "cert-dir": {},
	"bootstrap-kubeconfig": {}, "listen-address": {}, "metrics-address": {},
	"cert": {}, "key": {}, "client-ca": {},
	"ssh-private-key": {}, "ssh-known-hosts": {}, "ssh-host-key": {},
	"vz-trace-out": {}, "image-policy": {}, "allowed-host-paths": {},
	"otel-endpoint": {}, "supervisor-binary": {}, "pf-anchor": {},
	"launchd-plist": {},
}

var sensitiveEnvKey = regexp.MustCompile(`(?i)(TOKEN|SECRET|PASSWORD|PRIVATE|CERT|KEY|KUBECONFIG|NODE_NAME|NODENAME|LISTEN|BRIDGE|CACHE_DIR|PROVIDER|SERIAL|UUID|PLATFORM|SSH_)`)

var sensitivePlistKey = regexp.MustCompile(`(?i)(UserName|User|GroupName|HostName|ComputerName|Serial|UUID|MACAddress|IPAddress)`)

type pval struct {
	kind string
	s    string
	b    bool
	dict map[string]pval
	arr  []pval
}

// plistComponent hashes each configured plist after per-host fields are
// removed. The key is the base name, so a home-directory path does not
// change the fingerprint. A missing file is "absent".
func plistComponent(paths []string) (string, error) {
	doc := map[string]any{}
	seen := map[string]int{}
	for _, path := range paths {
		base := filepath.Base(path)
		if n := seen[base]; n > 0 {
			base = fmt.Sprintf("%s#%d", base, n+1)
		}
		seen[filepath.Base(path)]++
		body, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				doc[base] = "absent"
				continue
			}
			return "", fmt.Errorf("launchd plist %s: %w", path, err)
		}
		norm, err := normalizePlist(body)
		if err != nil {
			return "", fmt.Errorf("launchd plist %s: %w", path, err)
		}
		raw, err := canonicalJSON(norm)
		if err != nil {
			return "", err
		}
		doc[base] = sha256Hex(raw)
	}
	raw, err := canonicalJSON(doc)
	if err != nil {
		return "", err
	}
	return sha256Hex(raw), nil
}

func normalizePlist(body []byte) (any, error) {
	v, err := parsePlist(body)
	if err != nil {
		return nil, err
	}
	return pvalToAny(sanitizePlist(v)), nil
}

func sanitizePlist(v pval) pval {
	switch v.kind {
	case "dict":
		out := make(map[string]pval, len(v.dict))
		for k, child := range v.dict {
			switch {
			case k == "ProgramArguments" && child.kind == "array":
				out[k] = sanitizeArgs(child)
			case (k == "EnvironmentVariables" || k == "Environment") && child.kind == "dict":
				out[k] = sanitizeEnv(child)
			case sensitivePlistKey.MatchString(k):
				out[k] = pval{kind: "string", s: "<redacted>"}
			default:
				out[k] = sanitizePlist(child)
			}
		}
		return pval{kind: "dict", dict: out}
	case "array":
		arr := make([]pval, len(v.arr))
		for i, el := range v.arr {
			arr[i] = sanitizePlist(el)
		}
		return pval{kind: "array", arr: arr}
	case "string":
		return pval{kind: "string", s: redactString(v.s)}
	default:
		return v
	}
}

func sanitizeArgs(arr pval) pval {
	out := make([]pval, len(arr.arr))
	redactNext := false
	for i, el := range arr.arr {
		if el.kind != "string" {
			out[i] = sanitizePlist(el)
			continue
		}
		if redactNext {
			out[i] = pval{kind: "string", s: "<redacted>"}
			redactNext = false
			continue
		}
		flag, inline, ok := splitFlag(el.s)
		if ok && sensitiveFlag(flag) {
			if inline {
				out[i] = pval{kind: "string", s: "--" + flag + "=<redacted>"}
			} else {
				out[i] = pval{kind: "string", s: el.s}
				redactNext = true
			}
			continue
		}
		out[i] = pval{kind: "string", s: redactString(el.s)}
	}
	return pval{kind: "array", arr: out}
}

func sanitizeEnv(d pval) pval {
	out := make(map[string]pval, len(d.dict))
	for k, child := range d.dict {
		if sensitiveEnvKey.MatchString(k) {
			out[k] = pval{kind: "string", s: "<redacted>"}
			continue
		}
		out[k] = sanitizePlist(child)
	}
	return pval{kind: "dict", dict: out}
}

func sensitiveFlag(name string) bool {
	_, ok := sensitiveFlags[strings.ToLower(name)]
	return ok
}

func splitFlag(s string) (name string, inline bool, ok bool) {
	if !strings.HasPrefix(s, "-") {
		return "", false, false
	}
	s = strings.TrimLeft(s, "-")
	if s == "" {
		return "", false, false
	}
	if before, after, found := strings.Cut(s, "="); found {
		return before, true, after != "" || true
	}
	return s, false, true
}

func pvalToAny(v pval) any {
	switch v.kind {
	case "dict":
		m := make(map[string]any, len(v.dict))
		for k, c := range v.dict {
			m[k] = pvalToAny(c)
		}
		return m
	case "array":
		a := make([]any, len(v.arr))
		for i, c := range v.arr {
			a[i] = pvalToAny(c)
		}
		return a
	case "bool":
		return v.b
	case "integer":
		n, err := strconv.ParseInt(strings.TrimSpace(v.s), 10, 64)
		if err != nil {
			return v.s
		}
		return n
	default:
		return v.s
	}
}

func parsePlist(body []byte) (pval, error) {
	dec := xml.NewDecoder(bytesReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return pval{}, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local == "plist" {
			continue
		}
		return parsePlistValue(dec, se)
	}
}

func parsePlistValue(dec *xml.Decoder, start xml.StartElement) (pval, error) {
	switch start.Name.Local {
	case "true", "false":
		if err := skipToEnd(dec); err != nil {
			return pval{}, err
		}
		return pval{kind: "bool", b: start.Name.Local == "true"}, nil
	case "string", "integer", "real", "date", "data":
		text, err := readElementText(dec)
		if err != nil {
			return pval{}, err
		}
		if start.Name.Local == "data" {
			return pval{kind: "string", s: "<redacted>"}, nil
		}
		return pval{kind: start.Name.Local, s: strings.TrimSpace(text)}, nil
	case "dict":
		m := map[string]pval{}
		for {
			tok, err := nextContent(dec)
			if err != nil {
				return pval{}, err
			}
			if _, ok := tok.(xml.EndElement); ok {
				return pval{kind: "dict", dict: m}, nil
			}
			se, ok := tok.(xml.StartElement)
			if !ok || se.Name.Local != "key" {
				return pval{}, fmt.Errorf("plist dict: expected key")
			}
			key, err := readElementText(dec)
			if err != nil {
				return pval{}, err
			}
			valTok, err := nextContent(dec)
			if err != nil {
				return pval{}, err
			}
			vs, ok := valTok.(xml.StartElement)
			if !ok {
				return pval{}, fmt.Errorf("plist dict: expected value for %s", key)
			}
			val, err := parsePlistValue(dec, vs)
			if err != nil {
				return pval{}, err
			}
			m[strings.TrimSpace(key)] = val
		}
	case "array":
		var arr []pval
		for {
			tok, err := nextContent(dec)
			if err != nil {
				return pval{}, err
			}
			if _, ok := tok.(xml.EndElement); ok {
				return pval{kind: "array", arr: arr}, nil
			}
			se, ok := tok.(xml.StartElement)
			if !ok {
				return pval{}, fmt.Errorf("plist array")
			}
			val, err := parsePlistValue(dec, se)
			if err != nil {
				return pval{}, err
			}
			arr = append(arr, val)
		}
	default:
		return pval{}, fmt.Errorf("plist element %s", start.Name.Local)
	}
}

func nextContent(dec *xml.Decoder) (xml.Token, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch tok.(type) {
		case xml.CharData, xml.Comment, xml.Directive, xml.ProcInst:
			continue
		default:
			return tok, nil
		}
	}
}

func readElementText(dec *xml.Decoder) (string, error) {
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			return b.String(), nil
		case xml.Comment:
			continue
		default:
			return "", fmt.Errorf("plist text: unexpected %T", tok)
		}
	}
}

func skipToEnd(dec *xml.Decoder) error {
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if _, ok := tok.(xml.EndElement); ok {
			return nil
		}
	}
}

// bytesReader exists so plist.go does not need to name bytes in the
// parser helpers above. The import stays local to this function's file
// via the parameter built by the caller... actually parsePlist needs it.
func bytesReader(b []byte) io.Reader { return strings.NewReader(string(b)) }
