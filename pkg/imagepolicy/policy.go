package imagepolicy

import (
	"crypto"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/distribution/reference"
	"gopkg.in/yaml.v3"
)

const (
	maxPolicyBytes = 1 << 20
	maxRules       = 128
	maxKeysPerRule = 16
)

// Action is what a matching rule does. Allow and deny do not look at a
// signature. Verify requires a keyed cosign signature over the resolved
// manifest digest.
type Action string

const (
	ActionAllow  Action = "allow"
	ActionDeny   Action = "deny"
	ActionVerify Action = "verify"
)

// Decision is the rule that matched ref, or the policy default.
type Decision struct {
	Action        Action
	RequireDigest bool
	Keys          []crypto.PublicKey
	Prefix        string
}

type compiledRule struct {
	prefix        string
	action        Action
	requireDigest bool
	keys          []crypto.PublicKey
}

// Policy is an image trust policy. A nil Policy allows every reference,
// which is the behaviour when no policy file is configured.
type Policy struct {
	defaultAction Action
	rules         []compiledRule
	loadErr       string
}

type policyFile struct {
	DefaultAction string     `yaml:"defaultAction"`
	RequireDigest bool       `yaml:"requireDigest"`
	Rules         []ruleFile `yaml:"rules"`
}

type ruleFile struct {
	Prefix        string      `yaml:"prefix"`
	Registry      string      `yaml:"registry"`
	Repository    string      `yaml:"repository"`
	Action        string      `yaml:"action"`
	RequireDigest *bool       `yaml:"requireDigest"`
	Keys          []yaml.Node `yaml:"keys"`
}

// Load reads a YAML or JSON policy. The process should refuse to start
// when this returns an error. Relative key paths are resolved against
// the policy file's directory.
func Load(path string) (*Policy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("image policy: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("image policy: %w", err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("image policy: %s is a directory", path)
	}
	if st.Size() > maxPolicyBytes {
		return nil, fmt.Errorf("image policy: larger than %d bytes", maxPolicyBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPolicyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("image policy: %w", err)
	}
	if int64(len(raw)) > maxPolicyBytes {
		return nil, fmt.Errorf("image policy: larger than %d bytes", maxPolicyBytes)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, errors.New("image policy: empty file")
	}
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	var file policyFile
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("image policy: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("image policy: multiple documents")
		}
		return nil, fmt.Errorf("image policy: %w", err)
	}
	return compile(file, policyDir(path))
}

func policyDir(path string) string {
	return filepath.Dir(path)
}

func compile(file policyFile, dir string) (*Policy, error) {
	switch strings.TrimSpace(file.DefaultAction) {
	case string(ActionAllow), string(ActionDeny):
	default:
		return nil, errors.New("image policy: defaultAction must be allow or deny")
	}
	if len(file.Rules) > maxRules {
		return nil, fmt.Errorf("image policy: more than %d rules", maxRules)
	}
	p := &Policy{defaultAction: Action(strings.TrimSpace(file.DefaultAction))}
	for i, rule := range file.Rules {
		compiled, err := compileRule(rule, file.RequireDigest, dir)
		if err != nil {
			return nil, fmt.Errorf("image policy: rule %d: %w", i, err)
		}
		p.rules = append(p.rules, compiled)
	}
	return p, nil
}

func compileRule(rule ruleFile, policyRequire bool, dir string) (compiledRule, error) {
	prefix, err := rulePrefix(rule)
	if err != nil {
		return compiledRule{}, err
	}
	action := Action(strings.TrimSpace(rule.Action))
	keys, err := ruleKeys(rule.Keys, dir)
	if err != nil {
		return compiledRule{}, err
	}
	switch action {
	case "":
		if len(keys) == 0 {
			return compiledRule{}, errors.New("action is required when no keys are set")
		}
		action = ActionVerify
	case ActionAllow, ActionDeny:
		if len(keys) != 0 {
			return compiledRule{}, fmt.Errorf("action %s must not list keys", action)
		}
	case ActionVerify:
		if len(keys) == 0 {
			return compiledRule{}, errors.New("verify requires a public key")
		}
	default:
		return compiledRule{}, fmt.Errorf("action %q is not allow, deny, or verify", action)
	}
	if len(keys) > maxKeysPerRule {
		return compiledRule{}, fmt.Errorf("more than %d public keys", maxKeysPerRule)
	}
	require := policyRequire
	if rule.RequireDigest != nil {
		require = *rule.RequireDigest
	}
	return compiledRule{
		prefix:        prefix,
		action:        action,
		requireDigest: require,
		keys:          keys,
	}, nil
}

func rulePrefix(rule ruleFile) (string, error) {
	prefix := strings.TrimSpace(rule.Prefix)
	registry := strings.TrimSpace(rule.Registry)
	repository := strings.Trim(strings.TrimSpace(rule.Repository), "/")
	switch {
	case prefix != "" && (registry != "" || repository != ""):
		return "", errors.New("set prefix or registry and repository, not both")
	case prefix == "" && registry == "" && repository == "":
		return "", errors.New("prefix is empty")
	case prefix == "" && registry == "" && repository != "":
		return "", errors.New("repository requires registry")
	case prefix == "":
		prefix = registry
		if repository != "" {
			prefix += "/" + repository
		}
	}
	return normalizePrefix(prefix)
}

// normalizePrefix keeps a registry host as written (lowercased) and
// normalizes a repository path the same way image references are
// normalized. A host-only prefix is not parsed as a Docker reference:
// ParseNormalizedNamed would turn "ghcr.io" into docker.io/library/ghcr.io.
// "*" is not a glob.
func normalizePrefix(prefix string) (string, error) {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return "", errors.New("prefix is empty")
	}
	if strings.ContainsAny(prefix, "*? \t") {
		return "", fmt.Errorf("prefix %q must be a repository path", prefix)
	}
	if !strings.Contains(prefix, "/") {
		return strings.ToLower(prefix), nil
	}
	named, err := reference.ParseNormalizedNamed(prefix)
	if err != nil {
		return "", fmt.Errorf("prefix %q: %w", prefix, err)
	}
	if !reference.IsNameOnly(named) {
		return "", fmt.Errorf("prefix %q must not include a tag or digest", prefix)
	}
	return named.Name(), nil
}

func ruleKeys(nodes []yaml.Node, dir string) ([]crypto.PublicKey, error) {
	var out []crypto.PublicKey
	for i, node := range nodes {
		keys, err := keyNode(node, dir)
		if err != nil {
			return nil, fmt.Errorf("key %d: %w", i, err)
		}
		out = append(out, keys...)
	}
	return out, nil
}

func keyNode(node yaml.Node, dir string) ([]crypto.PublicKey, error) {
	switch node.Kind {
	case yaml.ScalarNode:
		var text string
		if err := node.Decode(&text); err != nil {
			return nil, err
		}
		return parseKeyMaterial(text, "", dir)
	case yaml.MappingNode:
		if len(node.Content)%2 != 0 {
			return nil, errors.New("key mapping is malformed")
		}
		var path, pemText string
		for i := 0; i < len(node.Content); i += 2 {
			k := node.Content[i].Value
			var v string
			if err := node.Content[i+1].Decode(&v); err != nil {
				return nil, fmt.Errorf("key field %q: %w", k, err)
			}
			switch k {
			case "path":
				path = v
			case "pem":
				pemText = v
			default:
				return nil, fmt.Errorf("unknown key field %q", k)
			}
		}
		return parseKeyMaterial(pemText, path, dir)
	default:
		return nil, errors.New("key must be a PEM string or a path/pem mapping")
	}
}

// DenyAll is a policy that rejects every reference. Engine startup uses
// it when the policy file cannot be read after the process has already
// been constructed, so a skipped validation cannot fall open.
func DenyAll(err error) *Policy {
	msg := "image policy failed to load"
	if err != nil && err.Error() != "" {
		msg = err.Error()
	}
	return &Policy{defaultAction: ActionDeny, loadErr: msg}
}

// Decide returns the longest matching rule. Equal lengths keep the
// earlier rule. A reference that matches nothing uses the default
// action and does not require a digest.
func (p *Policy) Decide(ref string) (Decision, error) {
	if p == nil {
		return Decision{Action: ActionAllow}, nil
	}
	if p.loadErr != "" {
		return Decision{}, Denied("%s", p.loadErr)
	}
	name, err := Repository(ref)
	if err != nil {
		return Decision{}, fmt.Errorf("parse image ref %q: %w", ref, err)
	}
	var best *compiledRule
	for i := range p.rules {
		rule := &p.rules[i]
		if !prefixMatch(name, rule.prefix) {
			continue
		}
		if best == nil || len(rule.prefix) > len(best.prefix) {
			best = rule
		}
	}
	if best == nil {
		return Decision{Action: p.defaultAction}, nil
	}
	return Decision{
		Action:        best.action,
		RequireDigest: best.requireDigest,
		Keys:          best.keys,
		Prefix:        best.prefix,
	}, nil
}

func prefixMatch(name, prefix string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+"/")
}

// Repository is the normalized image name without a tag or digest.
func Repository(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	named, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return "", err
	}
	return named.Name(), nil
}

// Digested reports whether ref already names a manifest digest.
func Digested(ref string) bool {
	parsed, err := reference.ParseAnyReference(strings.TrimSpace(ref))
	if err != nil {
		return false
	}
	_, ok := parsed.(reference.Digested)
	return ok
}
