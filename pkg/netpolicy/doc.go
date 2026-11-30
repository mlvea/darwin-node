// Package netpolicy compiles a versioned NetPolicySnapshot for one pod.
//
// The snapshot is the control-plane half of darwin-node v1 egress-only
// networking. It is JSON, deterministic, and hashed so a later push over
// ctrl.sock can skip unchanged inputs. This package does not parse guest
// Ethernet frames and does not dial a supervisor.
package netpolicy
