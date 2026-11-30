package config

import (
	"os"
	"strings"

	"github.com/mlvea/darwin-node/pkg/imagepolicy"
)

// mergeImagePolicyEnv applies DARWIN_NODE_IMAGE_POLICY. An empty value
// leaves the current path, matching the other DARWIN_NODE_* variables.
func (c *Config) mergeImagePolicyEnv() {
	if v := strings.TrimSpace(os.Getenv("DARWIN_NODE_IMAGE_POLICY")); v != "" {
		c.ImagePolicyPath = v
	}
}

// validateImagePolicy fails startup when a policy path is set but the
// file is missing, malformed, or names a key that cannot be read.
func (c Config) validateImagePolicy() error {
	if strings.TrimSpace(c.ImagePolicyPath) == "" {
		return nil
	}
	_, err := imagepolicy.Load(c.ImagePolicyPath)
	return err
}
