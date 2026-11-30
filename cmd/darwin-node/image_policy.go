package main

import (
	dnconfig "github.com/mlvea/darwin-node/pkg/config"

	"github.com/spf13/cobra"
)

// registerImagePolicyFlags adds --image-policy. buildCommand calls it
// after MergeEnv, so an omitted flag keeps DARWIN_NODE_IMAGE_POLICY.
func registerImagePolicyFlags(cmd *cobra.Command, cfg *dnconfig.Config) {
	cmd.Flags().StringVar(&cfg.ImagePolicyPath, "image-policy", cfg.ImagePolicyPath, "path to an image trust policy (YAML or JSON); empty allows every admitted image")
}
